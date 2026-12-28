# Incremental build performance

How much work does a watch do when one input changes and the rest of the
project stays the same?

## After the watch fixes

The three-output chain completed 100 consecutive edits, one cycle per edit,
with a 50 ms pause (median 14.3 ms, p95 18.5 ms). Chains of 10 and 100
outputs also passed five edits each. Before the change the three-output
case hung on the second update.

For a separate comparison, run the independent fixture against each native
release binary with `--warm 1 --sizes 100 1000 --samples 40` and
`--warm 1 --sizes 10000 --samples 20`, both **without a pause**.
These are back-to-back edits; the baseline below differs from the paused
workload in the next section.

| Outputs | Median CPU ms before → after | Median wall ms before → after |
| ---: | ---: | ---: |
| 100 | 4.86 → 4.02 | 17.4 → 21.3 |
| 1,000 | 41.2 → 29.2 | 149 → 81.4 |
| 10,000 | 432 → 274 | 1,682 → 430 |

At 100 outputs the second edit dropped from 1,308 to 512 detection
`newfstatat` calls, including 804 → 8 checks of the project directory.
Service stayed at 318 calls. At 10,000 outputs median main-thread CPU
fell 37%. Machine load varied between runs, so the larger wall-time
change cannot be attributed to the patch alone. RSS still grew about
24,000 KiB over 20 edits at that size. Full-graph scans and aggregate
task work remain.

## Baseline findings

Native Kame 0.8.0, revision `bee077de2a32`, Blood 0.0.19 release build,
Linux x86-64, temporary projects on tmpfs. The machine was shared with
concurrent compilation and tests. Treat wall times as indicative; use CPU
and syscall counts to check scaling. These are JSON-mode measurements.

Exactly one independent file target executed per edit at every size.
Times in ms: one cold run, medians of three warm runs per operation and
20 watch edits with a 50 ms pause. Watch CPU spans idle to idle and can
include work during the pause. The wall clock starts after the pause.

| Outputs | Cold | Warm no-op | Warm edit | Watch detect | Watch service | Watch total p50 | Watch total p95 | Watch CPU p50 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 10 | 15.9 | 8.1 | 12.4 | 12.5 | 0.24 | 12.8 | 15.1 | 1.44 |
| 100 | 144.5 | 23.4 | 42.4 | 15.7 | 12.5 | 27.2 | 34.3 | 7.71 |
| 1,000 | 1,151 | 267 | 283 | 21.6 | 40.6 | 63.4 | 164 | 56.2 |
| 10,000 | 16,385 | 2,169 | 3,484 | 540 | 770 | 1,397 | 1,971 | 434 |

At 1,000 outputs, requesting the files directly took 37.8 ms median
end-to-end, with 12.2 ms service and 29.7 ms CPU. At 10,000 outputs it
took 826 ms end-to-end, 116 ms service and 290 ms CPU. This removes the wide
aggregate task but still requires monitoring all files. The syscall counts
below isolate that distinction more reliably than the wall times.

### Chain failure on the baseline

```sh
python3 src/sh/benchmark-incremental.py --shape chain --sizes 3 --samples 2 --warm 1 --pause 50
```

The first edit succeeded. In a traced reproduction cycle 3 started about
4 ms after cycle 2 finished, before the second scheduled edit. The trace
contained over 91,000 `newfstatat` calls on `./out1`. No third idle arrived
within 30 seconds. Shutdown also timed out after 10 seconds, requiring a
forced stop. The untraced run also timed out.

Two mechanisms interacted. The watch kept a separate source digest for
generated files. After an upstream edit that digest could be older than
the value the downstream rule had just consumed, triggering another
cycle. Each cycle cleared `trace.built`, but a producer retained in the
complete state would never send a new completion. A consumer could request
that producer again on every retry.

The fix records already-complete, non-suspect producers when resolving
a read and still registers the dependency. Generated reads are compared
with the digest observed by the reader, so an edit outside Kame can still
invalidate it. The chain regression in [watch-runtime.py](../tests/py/watch-runtime.py)
also changes a second input while the producer stays complete.

### Retained memory

With no pause, one warm pair and 100 edits of 100 outputs, RSS in KiB
at start, midpoint and end was 7,708 / 8,740 / 9,536 for independent
outputs and 7,240 / 12,360 / 17,136 for fan-out. The latter executed
100 file targets each cycle. With 10 independent outputs and 1,000
edits the readings were 7,008 / 8,384 / 9,272. For the 10,000-output
measurements above, RSS grew by 24,056 KiB with `default` and 216 KiB
with direct goals over 20 edits. Inspect allocations associated with
the aggregate task and its dependency list first. Track live allocations
before attributing the growth to a leak; RSS includes allocator retention.

## Method

Run [benchmark-incremental.py](../src/sh/benchmark-incremental.py) from
the checkout with a native release executable:

```sh
python3 src/sh/benchmark-incremental.py --sizes 10 100 1000 10000 --pause 50
python3 src/sh/benchmark-incremental.py --sizes 1000 10000 --direct --pause 50
python3 src/sh/benchmark-incremental.py --sizes 100 --shape fanout --samples 100 --warm 1
python3 src/sh/benchmark-incremental.py --sizes 100 --samples 100 --warm 1
python3 src/sh/benchmark-incremental.py --sizes 10 --samples 1000 --warm 1
```

Each independent output copies a distinct small input using a Kame expression.
One aggregate `default` task requests all outputs. `--direct` keeps the
Kamefile but requests the files directly. `--shape fanout` makes all outputs
read the same input. `--shape chain` feeds each output to the next.

The benchmark checks file execution decisions against the expected set and
reads the first and last output after each build. A cold build starts with
an empty project cache and no outputs; the OS page cache is left alone.
Warm samples alternate a no-op invocation and an invocation after replacing
the first input. Each starts a new process. A separate `--watch=0` process
opens the warm project. Its initial cycle is checked and excluded.

Watch times are measured in the client reading JSON events. Detection spans
atomic input replacement to `watch-cycle-started`; service ends at
`watch-idle`. Total is measured per edit. Percentiles use nearest rank.
JSON serialization and pipe traffic are included. On Linux, main-thread
CPU is measured between consecutive idle events, including work performed
after idle, and RSS is sampled at the start, midpoint and end.

## Metadata traffic

For a syscall breakdown on Linux x86-64, run this once with `default` and
once with `--direct`, using distinct fresh trace filenames:

```sh
python3 src/sh/benchmark-incremental.py --sizes 100 --samples 3 --warm 1 --pause 50 --trace watch.trace
```

`strace` distorts timing. Use only counts from traced runs. Each row spans
two successive `watch-cycle-finished` writes (which include `watch-idle`).
The split is the `watch-cycle-started` write. Directory calls are a subset
of detection. An edit during watch placement may be seen by the first scan;
an edit after that scan can require another pass.

On both `bee077de2a32` and the prebuilt `a4a99f94fcc9`, the second edit gave:

| Outputs | Goals | Detection `newfstatat` | Of which project directory | Service `newfstatat` |
| ---: | --- | ---: | ---: | ---: |
| 10 | default | 138 | 84 | 48 |
| 100 | default | 1,308 | 804 | 318 |
| 100 | direct | 1,308 | 804 | 119 |

Removing the aggregate task saved 199 service calls at 100 outputs and
left detection unchanged. Directory checks are now deduplicated within
each pass over program sources and each pass over build instances. The
next pass rechecks directory identity so replacements can be detected.
Symlink traversal still checks each file.

## Where work scales

* [`Build.watch`](../kame/watch.blood#L746) emits idle before placing watches.
  It places them again during scans. A notification can trigger a scan after
  10 ms even with zero debounce; the reconciliation interval is 10 s with
  notifications and 200 ms in polling mode. Immediate edits can overlap
  post-idle work.
* [`Build.place`](../kame/watch.blood#L678) visits all instances. Both a
  source and a recorded read can lead to the same path. `Watch.place` checks
  directory existence and inode before consulting its registration map.
  [`Build.changed_nodes`](../kame/watch.blood#L692) then walks the instances
  again and measures source metadata even on digest hits.
* The aggregate task has one prerequisite per output.
  [`Build.fresh`](../kame/build.blood#L1499) walks its prerequisites and
  constructs input maps. A single file execution therefore need not imply
  constant service time.
* [`Build.verify_all`](../kame/build.blood#L1804) traverses instances after
  effects to detect inputs changed by later recipes. Any optimization must
  preserve that check, including changes from outside Kame.
