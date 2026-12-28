# The implementation

The Blood executable described here uses the revision 2 source language.
[Language revision 3](spec/055-unified-kame-kash-language.md) defines the
next grammar and evaluation contract. Its examples and conformance cases
require changes to the parser, evaluator and scheduler before they can run
as specified. Use the [current language guide](skills/kame/ref/language.md)
for executable examples.

Kame is written in [Blood](https://blood-lang.org/): the reactive build runner,
the Kash scripting language and its interactive shell in one 4.9 MB executable.
It replaces an implementation in Go, whose last revision is commit `80552207`;
"Go" below means that one. For setup and checks see
[Contributing](ref-contributing.md).

`--version` names the revision that `build.sh` was started from. A plain
`blood build` says `unknown`. Started as `kash`, the executable runs scripts, or
a shell on a terminal; started as `kame`, it builds. `tools/width.py` writes
`kame/width.blood`, the widths of characters.

## Layout

| Path | Content |
|---|---|
| `reactive/` | The engine, a package of its own with no knowledge of Kame |
| `kame/parse`, `kash`, `resolve`, `code` | Source to a flat node arena; names become slots |
| `kame/vm`, `heap`, `lib`, `ops`, `pattern`, `template` | Evaluation, values, library |
| `kame/cmd`, `graph`, `args` | Commands, pipelines, channels, `parse-args` |
| `kame/build`, `decl`, `watch`, `services`, `locks` | Rules, freshness, watching, services, locks between processes |
| `kame/inspect`, `consumers`, `list`, `ledger` | `do plan`, `inputs`, `outputs`, `list` and `clean` |
| `kame/events`, `screen`, `progress` | JSON events and the live display |
| `kame/shell`, `editor`, `history`, `terminal` | The interactive shell: jobs, line editing, history |
| `kame/complete`, `specs`, `usage`, `help` | Completion, also for other shells, and usage specifications |
| `kame/foreign`, `relay` | Bash sessions kept by `source bash FILE as NAME`; nonblocking standard streams |
| `kame/run`, `main`, `caps`, `os`, `platform` | Command line, permissions, system calls |
| `kame/syntax*`, `format` | The full syntax tree, for `do fmt` and `do parse` |
| `wasm/` | The runner on Node (`build.sh`, `host.mjs`, `claims.mjs`, `kame-cli.mjs`, joined by `pack.mjs`; `windows.mjs`, `kame.cmd` and `bundle.sh` for Windows), and formatting and parsing for JavaScript (`kame.mjs`) |

### The engine

`reactive.Engine<V, S>` runs a graph of keyed nodes for any value type `V` and
source type `S`. A `Driver` opens, polls and closes sources and builds lists;
the engine does everything else:

- demand: nodes run only while something requests or subscribes to them
- materialization: chunks and nested collections become immutable values with revisions
- dynamic and order-only dependencies, with cycle detection
- invalidation that reaches each dependent once, and rejection of stale results
- host work with completion, cancellation and suspension
- subscriptions with bounded, coalescing queues

`kame/build.blood` is one driver. `reactive/engine_tests.blood` has a smaller one
that shows the interface on its own.

### Why Kash is small and fast

- Values are 16-byte handles into typed pools, collected between statements.
- Names are resolved to slots before a script runs.
- Common utilities (`printf`, `test`, …) run in process when `PATH` selects the
  system version and their arguments are in the portable subset.
- External commands use `posix_spawn`. Only stages that run Kash code fork.
- A recipe that only runs external commands, or a script for another shell, is
  started by the build itself when its arguments are plain. Others run in a fork
  of it, which costs more in a large graph.

## Environment variables that cause a rebuild

A program sees the whole environment, but only some variables make its recipe run
again when they change:

- those the rule sets, those given with `--env` or `env/NAME=`, and those that
  Kame code or the text of a shell recipe names (`env.NAME`, `$NAME`): always
- of the others, a default set: `PATH`, `HOME`, the locale, `TZ`, the loader
  (`LD_*`), and what common compilers and languages read (`CC`, `CFLAGS`,
  `GOFLAGS`, `PYTHON*`, …). `MONITORED` in `kame/ambient.blood` is the full list.

`ENV_INPUTS` in a Kamefile changes the set. The last entry that matches decides,
and `*` stands for any text:

```
ENV_INPUTS = ["APP_*", "-HOME"]   # also APP_*, but not HOME
ENV_INPUTS = ["-*", "PATH"]       # PATH only
ENV_INPUTS = ["*", "-_"]          # everything but _
```

`KAME_ENV_INPUTS="APP_* -HOME"` does it for every project, and goes before what a
Kamefile says. When only a program looks at some other variable, Kame cannot know: name the
variable in `ENV_INPUTS`, or its recipe does not run again. This includes the
text that a Kash recipe passes to `sh -c`.

## Measurements

Linux x86-64, against the Go release build of Kame 0.7.6. Medians of three
runs or more, except the Go builds of 5000 targets, which are single runs.

| Kash workload | CPU ms, Blood | CPU ms, Go | Peak MiB, Blood | Peak MiB, Go |
|---|--:|--:|--:|--:|
| startup | 0.88 | 2.95 | 4.5 | 5.3 |
| 4000 straight lines | 12.3 | 88.0 | 6.0 | 21.5 |
| 1000 loops of builtins | 2.91 | 96.1 | 6.0 | 12.1 |
| 300 processes | 167 | 280 | 6.0 | 11.3 |
| 100 pipelines | 137 | 292 | 6.0 | 11.5 |
| 256 MiB to stdout | 60.7 | 64.3 | 5.4 | 6.3 |
| JSON, 100k values | 11.9 | 40.1 | 13.3 | 13.9 |
| map and filter, 100k | 41.0 | 696 | 16.0 | 17.1 |

These come from `src/sh/benchmark-kash.py`. Its other five workloads are
also faster and smaller. Most time in the process and stdout rows is spent in
the programs being run, so the gain there is smaller.

At startup about 0.2 MiB of the peak is private memory. The rest is pages of the
executable and of libc, which the system shares between processes.

In the shell, a key appears after 47 µs in the median (Bash: 30 µs), a paste of
512 characters after 0.19 ms (Bash: 0.87 ms).

At a prompt with a configuration of some 450 lines, Kash holds 2.2 MiB of its
own (Go: 7.2 MiB) in 8.3 MiB resident (17.9 MiB), and starts to answer a key
after 0.4 ms (0.8 ms).

| Build, `-j 8`, one `cp` per target | Blood | Go |
|---|--:|--:|
| 1000 targets, cold | 543 ms, 15 MiB | 1976 ms, 112 MiB |
| 1000 targets, nothing to do | 38 ms, 14 MiB | 435 ms, 47 MiB |
| 1000 targets, one change | 41 ms, 13 MiB | 469 ms, 52 MiB |
| 5000 targets, cold | 2.7 s, 55 MiB | 15.8 s, 480 MiB |
| 5000 targets, nothing to do | 190 ms, 48 MiB | 3.0 s, 191 MiB |
| 5000 targets, one change | 208 ms, 48 MiB | 3.1 s, 225 MiB |

A recipe that only runs programs, with or without redirections, or a script for
another shell (`SHELL = "/bin/sh"`) costs about the same in a graph of any size:
0.5 ms for each program such as `cp` with four jobs, and 1 ms with a shell. This
needs arguments that are values, or text operations such as `join` on them.
Other recipes, such as those with a pipe, a condition or a `printf`, fork the
interpreter, and the cost of a fork follows its memory: 0.5 ms for a redirected `printf` in a graph of 250 targets,
1.9 ms in one of 10000. Only Linux starts recipes directly.

## Compatibility

Compared with the Go implementation (0.7.6), on the same machine:

- Its Go tests that start the executable: 245 of 248 pass. Two of the others fail
  for the Go build as well, and one wants the version text to name Go as the
  runtime.
- 61 runs over its `examples/`: 58 match. Two differ in the order of independent
  recipes, one because the two implementations do not share a build cache.
- `do fmt` and `do parse` give the same bytes for 9248 sources.
- On copies of 14 other projects, 234 of 240 formatting, parsing and inspection
  runs give the same output. The other 6 report where one definition ends: Go
  counts the comments after an indented definition as part of it.

### Different on purpose

- While services run, a watching build tries a changed program in a process of
  its own before it gives up the running one. So sources are evaluated once more,
  and commands in definitions that are evaluated at load run twice.
- While a build runs on a terminal, the row of each worker has the last line that
  it printed below it, which the next one replaces, and its age once the worker
  is quiet for five seconds. The row names the whole command. Lines still go to the log
  above when they end. A progress bar that redraws its line only moves there, and
  colours do not end the live rows, as they do with Go.
- `PAT_LIMIT` counts the steps of another matcher. In nine patterns tried it
  stopped at the same input length as Go, or one character away.
- File digests are cached by size, times and inode. A file changed without
  changing any of them is taken as unchanged.
- `do clean` on the command line keeps the order in which the outputs were
  recorded.
- When a program of a group inside `<(…)` fails, the message points at the group
  and not at the program, and what the group had written may still be shown.

### The test suite

The shell suite in `tests/` now exercises [revision 3](spec/055-unified-kame-kash-language.md).
`T055-03` covers SDK examples, typed target identity and generated declarations.
The suite originated with the Go version. What tested only Go was removed:
the interface of its WebAssembly module, its JavaScript library and its
packaging. Tests that relied on its internal files, or on any environment
variable causing a rebuild, were changed. Checks in
`T007-11`, `T048-04` and `T048-05` that contradicted the specifications, and failed
with the Go version too, were corrected.

### Platforms

- Linux on x86-64 is what everything here was tested on, unless noted.
- macOS on arm64 compiles and links into an executable, but against a stub of the
  system library, and it has never been run. `kame/platform.blood` holds what
  differs. An earlier version of its paths without Linux calls was tested on
  Linux by forcing them on: 121 of 157 files passed, against 124. Pipes there
  cannot keep writes apart, so JSON events may join two of them. Watching polls.
- macOS on x86-64 cannot be built with Blood 0.0.19: the compiler emits
  relocations that the object format does not have, for the program of `blood new`
  too. `--lto` and `--opt` do not help.
- Windows runs the WebAssembly build on Node, as the Go release did:
  `wasm/bundle.sh` makes `dist/kame-windows-x64.zip` with `kame.cmd`. It was tested
  with Node 22 for Windows under Wine 10, never on Windows itself: builds, the
  second build, `do clean`, `--watch`, time limits, `-j 6`, pipelines, captures,
  redirections, programs from `PATH`, and quoting for programs and `.cmd` files.
  There is no native Windows program.
- Linux on arm64 runs, tested under QEMU and not on real hardware: 57 of 57
  scripts and 81 of 81 commands give what Go gives, and 184 of 199 files of the
  shell suite passed in one run, against 189 on x86-64. Of the files that passed
  only there, `T006-06` needs more time, and `T010-23` also fails at times with
  the Go build. `T017-02`, `T017-05` and `T047-01` expect errors from
  `posix_spawn`, which QEMU loses: a C program shows the same. Nothing was
  measured. The current build was compared again with 155 commands: it answers
  as the x86-64 build does in each. Blood needs a linker for arm64, which `BLOOD_CC` can name; here its
  objects were linked with `gcc -static` in a Debian container.
- WebAssembly runs builds and scripts on Node, tested on Linux and under Wine.
  It should also serve Macs with x86-64, but nobody has tried. See below.

### WebAssembly

The runner needs `wasm-ld` (LLVM) and `wasm-opt` (binaryen) to build:

```sh
export KAME_WASM_LD=/path/to/wasm-ld KAME_WASM_OPT=/path/to/wasm-opt
kame dist-wasm            # dist/kame.wasm and dist/kame.js
node dist/kame.js -j 8 all
```

`wasm/host.mjs` gives the module processes, pipes, signals and files. Each
process is an instance with its own memory, and all of them share one thread.

- It is for places without a native build. 1000 targets that copy a file take
  14 to 15 s cold and 0.4 s with nothing to do. The WebAssembly build of Go takes
  30 s and 34 s. Memory reaches about 470 MiB, against 540 MiB.
- The [test suite](#the-test-suite) runs most checks on this build too.
- A recipe cannot take over the terminal there: `{tty = true}` is refused.
- `source bash FILE as NAME` is refused there.
- Calls nest 250 deep, against 1000. Watching polls on Windows.
- Node has no `flock`. Runners keep each other out with entries in `FILE.held`
  next to a lock file (`wasm/claims.mjs`), and drop those of processes that are
  gone. On Linux they also heed the locks of others, and the native build heeds
  these entries, so both can work in one directory. The Go Kame does not know
  the entries: it waits for nobody there, though runners wait for it.
- On Windows, drives are `/c/...` inside Kame, and an argument that begins so is
  given to programs as `C:/...`. Stopping a recipe ends its programs at once,
  without a chance to clean up. Pipes are kept in memory: a program gets what is
  there even when it does not read it. `KAME_WASM_PORTABLE=1` does the same on
  Linux, for tests; `/dev/fd/N` does not work for its programs.
- Node cannot seek. On Linux a file on stdin is still left where the script
  stopped; elsewhere a program that reads on after Kame may find it further along.
- Node waits for its compiler before it exits: seconds, and now and then for
  ever. Where it can, the runner ends as `sh -c "exit N"` in its place instead.

The formatter and parser are a smaller module, used by `wasm/kame.mjs`. They give
the same results as `do fmt` and `do parse` for 9248 sources:

```sh
KAME_WASM_LD=/path/to/wasm-ld kame ./dist/kame-language.wasm
```

### Known differences

- When a requested target fails, what only it needs is stopped, as with Go. Go
  counts the targets that were complete by then as not complete. With `--watch`,
  the independent targets are still built here.
- Source commands require `$ `. A capture such as `$(command)` returns
  text. `$ $(command)` explicitly uses that text as a single command head.
- JSON events give other reasons for a rebuild in some cases, and `attempt` is
  not always the same number.
- A second diagnostic for the same mistake is sometimes missing, and some
  positions cover one word more or less.
- When a stage of a pipeline fails, what the others already wrote is kept. Go
  sometimes loses it.
- Merging records with plain bytes is refused, except when every input is a
  channel: `$ (&r, &s) |(merge) cat` runs here, whatever the two carry.
- Patterns that start with `../` match, as `../{name}.o :`. Go lists such a
  rule but finds no rule for `../a.o`.
- Go runs recipes again after any change of the environment, also of `_` or
  `SHLVL`. `ENV_INPUTS = ["*"]` does that here.
- Evaluation may nest deeper: Go stops at 256 expressions, natively and as
  WebAssembly. Here 1000 calls and operations may be open, and 250 on Node, so a
  definition that recurses more than about 120 times may work here and not there.
- After a failure, Go counts no target as complete and names only those that
  failed. Here the ones that did complete are named and counted.
- Outputs built by Go are not `do clean`'s to remove, nor the other way around:
  the two keep separate records.
- A watching build on a terminal shows no idle frame: the line that says it is
  waiting stands below the result, which the frame of Go repeats.
- At the Kash prompt, output that does not end in a newline stays visible, where
  Go draws the next prompt over it. Keys that Kash has no use for do nothing. In
  Go some of them edit the line.
- Vi counts and `,` follow vi. A tab inside an entry reaches the next multiple
  of eight columns.
- History search lists matches with the time on the right, and Ctrl-R again
  goes to an older one.
