---
revision: 3
---

# Durable execution

A finite build can outlive the process that starts it. Kame records which
work finished, which work may have had effects and which work can safely
run again. A new invocation reconstructs the graph from the project and
continues the run. The caller decides when and where to launch Kame.

This contract extends [execution](006-runtime.md), [freshness and cached
tasks](008-cache.md), [the CLI](009-cli.md) and [rule metadata](055-unified-kame-kash-language.md#102-dependencies-bodies-and-foreign-shell-recipes).
Ordinary builds retain their existing behavior. Durable execution requires
neither a resident Kame process nor a particular service manager.

## 1. Invocation

```sh
kame --durable -j 8 --pool network=4 --pool model=2 ingest
kame do status --json RUN
kame do resume -j 4 --pool network=2 --pool model=1 RUN ingest
kame do retry --failed RUN ingest
```

`--durable` starts a new run. Print its opaque, workspace-local ID before
the first recipe starts. Use a `run-start` event in JSON mode. `RUN` above
stands for that ID. Never select the most recent run implicitly. The names
`resume`, `retry` and `status` remain available as ordinary targets.

* `do status` lists runs, newest first; with an ID it describes one run.
  The list shows a run without a readable journal as `unreadable` and goes on;
  asking for that run fails.
  Inspection reads committed state without loading project code, acquiring
  the writer lock, probing services or starting work.
* `do resume RUN TARGET...` continues unfinished work. It preserves exhausted
  failures, retry counts and pending deadlines. Resuming a successful run
  only reports its outcome. Start a new build to request another refresh.
* `do retry --failed RUN TARGET...` opens one new retry budget for each
  exhausted, replayable failure and reconsiders its blocked dependents.
  Independent successes remain subject to ordinary validation. Previously
  queued work can proceed. Reissuing the command while a budget remains
  open cannot replenish it.
* Both mutating commands accept build options before the ID. Supply the
  original project selection, targets and semantic overrides again. Omitted
  targets mean the project's default, as on initial invocation. Compare a
  fingerprint of the canonical workspace, source selections, language and
  runtime compatibility version, requested roots and semantic options before
  dispatch. A mismatch requires a new run. Presentation and concurrency may
  change. Omitted concurrency limits inherit the run's last committed limits.

Reject durable execution with watch mode, interactive input, ephemeral
command-line source, forced rebuilding or a service as a requested root.
Dry runs may inspect a plan but must never create or mutate a run. Unsupported
hosts report the missing capability before any recipe starts.

## 2. Work and replay

The unit of recovery is a **bound rule instance**. All outputs of one rule
share an attempt. Shared prerequisites execute once per scheduling decision.
Identify an instance by its declaration, canonical bound arguments or
captures and output ownership group. A process ID, queue position or
display string is insufficient.

```kame
./archive/{id}.json : ./requests/{id}.json ; {pool = "network", replay = "safe", retry = {attempts = 2, backoff-ms = 1000, max-backoff-ms = 30000, statuses = [75]}, timeout-ms = 60000}
	$ fetch-record $inputs[0] $outputs[0]

./claims/{id}.json : ./archive/{id}.json ; {pool = "model", replay = "safe", timeout-ms = 600000}
	$ extract-claims $inputs[0] $outputs[0]

ingest : ./claims/a.json ./claims/b.json ; {replay = "safe"}
	$ build-index $inputs
```

The example tools publish complete files by atomic replacement. Exit 75
means the fetcher encountered a transient failure. A provider with no
published record can produce a valid negative result with a recheck date.
The project supplies changed request inputs when that date arrives. Kame
does not infer expiry from application data.

`replay` defaults to `"manual"`. `"safe"` asserts that repeating the
entire recipe is acceptable even if the previous invocation completed its
external effects. Authors must account for duplicate requests, charges and
partial writes. Use stable application idempotency keys across attempts when
available. Kame cannot guarantee exactly-once external effects.

For manual work with an unknown outcome, show `needs-review` and block its
dependents. `kame do retry --allow-replay NODE RUN TARGET...` authorizes
one further attempt of that specific failed, uncertain or invalidated instance after
operator reconciliation. Use the attempt-specific node ID shown after
`--allow-replay` in status (`approval` in JSON). Bind approval
to the current attempt and fingerprint, consume it durably before dispatch
and reject stale approvals. `--failed` alone never grants this permission.
There is no command to manufacture a successful result.

## 3. Journal and crash boundary

Store versioned local state under `.kame/runs/RUN/`, outside disposable
task caches. Validate IDs as single generated components. Reject path
escapes, symlink substitution and incompatible formats. Restrict access
to the workspace owner. The host must provide durable writes, atomic
publication and exclusive writer ownership or reject the mode.

One writer owns the run throughout planning, execution and finalization.
A competing writer fails with `RUN_BUSY`. Separate runs retain the normal
output ownership and cache locking rules; a run lock alone provides no
cross-run protection for external systems.

The host must expose a read-only query for the current run lock owner,
returning a unique generation per acquisition or `unowned`. Observe the
owner before and after reading the committed journal prefix. If both reads
show the same owner, report `active`; if both show `unowned` and the run
has no terminal record, report `interrupted`. A terminal record supplies
the outcome independently of writer presence. Report `unknown` on a change
of owner or a failed query. Status describes a snapshot and never grants
permission to take over. File existence, PIDs and heartbeat age cannot
substitute for the ownership query.

The journal is an ordered sequence of framed, integrity-checked records.
Record the schema, run and invocation identities, increasing sequence,
graph revision, node identity and fingerprint, dependencies, state,
attempt and budget numbers, timestamps, retry deadline, failure class,
exit status when known and output validation references as applicable.
Never persist raw command arguments, environment values, credentials,
expanded recipes, input bodies or process streams. Journal entries are
data; recovery must never execute commands or grant authority from them.

1. Commit and sync the run header before reporting the ID. Commit a
   `running` attempt before allowing its first effect. A failed commit
   prevents dispatch.
2. On success, complete normal output and cache publication, including
   input stability checks, before committing `succeeded`. Release dependents
   only after this commit. Preserve the existing unstable-input warning and
   reuse restrictions. Multiple output paths do not become a filesystem
   transaction merely by sharing a journal record.
3. Commit failure classification, consumed budget and any retry deadline
   together. On journal I/O failure stop admission, cancel and reap owned
   work where possible and exit unsuccessfully. Treat uncommitted outcomes
   as uncertain.
4. A reader may disregard an incomplete final frame. Under the writer
   lock, remove that incomplete tail before appending. Reject checksum
   failures, sequence gaps and malformed complete records. Never silently
   start fresh after corruption. Compaction must preserve a recoverable
   committed prefix through atomic replacement and directory sync.

After loss of the writer, a `running` record means **outcome unknown**.
Establish that the previous attempt can no longer write before replay;
use host process containment or a host-enforced fencing mechanism. A stale
PID or elapsed heartbeat is insufficient. If exclusion cannot be established,
require review even for safe work. Never signal a process on PID alone.

## 4. Reconciliation

Re-evaluate current project sources under current grants. Reconstruct
dependencies, ordered groups, discovered inputs and output ownership using
the ordinary planner. An invalid graph fails before recipe dispatch.

* Keep a completed file or cached task only if its current fingerprint
  agrees, ordinary reuse checks pass and all recorded outputs still
  validate. Recheck inputs and output contents even if timestamps agree.
  A matching journal row alone cannot turn a cache miss into a hit.
* Reconsider changed instances and affected dependents using ordinary
  dependency semantics. Add newly reached instances, retire unreachable
  instances without deleting their files, and preserve prior history.
  A changed fingerprint starts a new budget. Uncertain prior effects on
  overlapping outputs must be reconciled before new work can start.
* Plain tasks and `always` rules keep their normal freshness semantics.
  For a previously executed manual recipe that must run again within this
  run, mark it `needs-review` and require explicit replay authorization. Recipe-free grouping nodes
  can always be reconstructed. Apply the same rule to manual file recipes
  whose completed outputs have become invalid.
* Reacquire [managed services](024-managed-services.md) when needed and
  wait for readiness. A prior ready event never establishes current
  liveness. Service restart budgets remain separate from recipe retries.

Treat interrupted safe attempts as consumed attempts. If no automatic
retry remains, expose the instance to `do retry --failed`. Explicit
cancellation stops admission and automatic retries, forwards cancellation
through the normal host boundary, reaps children and records unfinished
work. Only a new operator invocation can continue a cancelled run.

## 5. Scheduling and failure isolation

`-j` bounds concurrent nodes. Repeat `--pool NAME=N` for positive integer
limits on named subsets of that capacity. Each recipe may name one pool.
Validate configured pools before dispatch; reject duplicate definitions,
missing limits and invalid metadata with source locations. Limits apply
within one invocation. Acquire both slots together, after prerequisites
are ready. Release them after process cleanup, including on timeout.
Waiting for dependencies, service readiness or retry deadlines consumes
no recipe slot. Select the oldest eligible ready work, breaking ties by
stable graph order; a saturated pool must not stall other pools.

`retry` requires `replay = "safe"`. `attempts` counts **additional**
whole-recipe executions (default 0). `statuses` lists retryable nonzero
exit codes, default `[]`. A configured timeout is also retryable within
budget. Reject negative counts, nonpositive timeouts, invalid exit codes,
overflow and incompatible limits. Reject nonzero command-level `--retry`
in durable mode to avoid multiplying attempts. Recipe-internal retries
remain the author's responsibility.

`timeout-ms` bounds one running recipe using monotonic time, excluding
queueing and backoff. Expiry cancels the whole owned process group and
waits for cleanup before another attempt. Configuration errors, denied
effects, user cancellation and invalid graphs never trigger automatic
retries. A retry starts at the beginning of the recipe.

For retry number `n` starting at 1, delay by
`min(max-backoff-ms, backoff-ms * 2^(n-1))`, using saturating arithmetic.
Defaults are 30,000 ms maximum and 250 ms initial delay. Persist the UTC
deadline before releasing the attempt. On recovery clamp remaining delay
to `[0, original delay]` and use monotonic time thereafter.

An exhausted failure blocks its transitive dependents and later groups
behind failed barriers. Continue independent branches, including work in
other pools. Preserve each original diagnostic once; blocked nodes identify
the prerequisite responsible. A strict aggregate runs only when all its
prerequisites succeed. Projects that accept partial coverage must explicitly
model expected absences as data or publish a separate inspection report.

## 6. Observation and acceptance

Expose the same committed transitions in live JSON events and status,
keyed by run, sequence, node and attempt. Report counts for pending,
ready, running, backing off, succeeded, reused, failed, blocked and
needs-review nodes. Distinguish an inactive interrupted run from a live
writer. Include elapsed time, next retry, pool utilization and failure
class without exposing process output. A successful inspection exits zero
even for failed runs. A build exits successfully only when every requested
root succeeds or is reusable. Preserve normal cancellation exit semantics.

Conformance requires these scenarios:

1. Kill the writer before spawn, during execution, after output publication
   and after success commit. Reopen each run. Verify bounded safe replay,
   manual review and reuse of unaffected validated outputs.
2. Leave a child alive after its parent exits. Prove a second attempt
   cannot overlap it. Race two resume processes; exactly one owns the run.
3. Simulate a torn tail, corrupt interior frame, full disk and interrupted
   compaction. Verify the recovery boundary and absence of unrecorded starts.
4. Change a recipe, replace an input without changing its timestamp,
   remove one member of a multi-output group and change a discovered
   input set. Verify selective recomputation and ownership checks.
5. With a controlled clock, restart during backoff, exhaust two retries,
   resume twice and then explicitly retry failures. Verify deadlines,
   attempt counts and one-use manual authorization.
6. Saturate one pool while another progresses. Fail one provider and
   verify independent completion, blocked aggregation and nonzero exit.
   Recover the failed provider and publish the aggregate once.
7. Verify status during execution, after interruption and across a writer
   handoff without acquiring the lock or evaluating project code. Force a
   query failure and verify `unknown`. Inject a sentinel secret into argv, environment and output;
   it must be absent from durable state and inspection output.
8. Run the same finite graph under a terminal and a foreground container
   with persistent workspace storage. Restart with a fresh process and no
   daemon, inherited terminal, service manager or original process memory.
