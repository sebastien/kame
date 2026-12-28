---
revision: 2
---

# End-to-End Test Suite

> **Revision 3 conformance:** the cases in [055](055-unified-kame-kash-language.md),
> [004](004-language.md), [005](005-evaluation.md) and [022](022-target-arguments.md)
> govern. Fixtures accepting superseded syntax cannot demonstrate revision 3
> conformance. Retain host parity, failure-path, cleanup and isolation checks.

## Purpose

This specification defines the end-to-end conformance suite for the compiled
`kame` binary. Package tests exercise the engine, the language and builds
directly. The end-to-end suite adds compiled CLI/host
orchestration against real files, processes, streams, and signals, and
asserts the behavior promised by the language, host, runtime and CLI specifications.

The suite is strict: a test encodes specified behavior and must pass. When it
fails, it signals a conformance defect. There are no expected-failure markers
and no skipped assertions.

## Layers

| Layer | Command | Scope |
| --- | --- | --- |
| Package tests | `blood check`, `blood test --release` | reactive engine, language, builds |
| Node host tests | `node --test wasm/*.test.mjs` | lock claims, Windows paths and quoting |
| End-to-end | `tests/sh/harness.sh`, `make test-cli` | compiled binary and Node runner, real system calls |
| Tear model tests | `npm run test:tear` | model-based CLI and host checks |
| Curated Node runs | `make test-wasm` | the suites that compare both |

`make test-unit` runs the first two. End-to-end conformance uses `dist/kame`:
Blood 0.0.19 links release builds only, so there is no debug binary.

## Naming and layout

```text
tests/
  T<SSS>-<NN>-<category>-<topic>.sh
  T<SSS>-<NN>-<category>-<topic>.tear.ts
  sh/
    harness.sh                     runner
    lib-bootstrap.sh               shared test-script bootstrap
    lib-testing.sh                 primitives and reporting
    lib-cli.sh                     CLI binary, invocation, assertion helpers
    lib-release.sh                 release fixture helpers
  py/
    test_kame.py                   Python embedding API suite
    *.py                           kebab-case drivers for one T* entry
  ts/
    tear-kame-host.ts              shared model-test host
  CATALOG.tsv                      machine-readable test catalog
  PARALLEL.tsv                     reviewed parallel-safe shell tests
  data/cli/<fixture>/              build trees, inputs, scripts
  data/lang/                       shared language fixtures
  data/README.md                   fixture catalog and conventions
```

- `SSS` is the governing spec number and `NN` a two-digit sequence per spec.
- The `SSS-NN` identifier is unique across the catalog. A row's category must
  match the category segment of its filename.
- `category` is a thematic label, not a one-to-one spec mapping: `host`, `lang`,
  `eval`, `runtime`, `lib`, `cache`, `cli`, `wasm`, `diag`, `streams`, `meta`,
  `patterns`, `dist`, or `kash`. Later governing specs may reuse these labels.
- `tests/sh/lib-*.sh` files are support libraries and are never executed as tests.
- `tests/ts/` holds support code for tear model tests; root `.tear.ts` files are
  tests and use the same spec-mapped identifier scheme.
- Nothing under `tests/data/` is executed as a test.
- `tests/py/test_kame.py` holds the Python client's suite, which `T010-33` runs.
- Other `tests/py/*.py` are kebab-case drivers for exactly one `T*` entry, run
  as `python3 tests/py/<name>.py`. They are not catalog rows themselves.
- Every catalog test script, shell or tear, has one `CATALOG.tsv` row;
  `T013-01` enforces both directions plus the naming scheme.

## Harness contract

- `tests/sh/harness.sh [-q|-v] [-j JOBS] [FILE...]` runs every `tests/*.sh`
  except support scripts; nested harness directories are never discovered.
- Each test is a separate process started from the repository root.
- The harness executes a source snapshot so editing its file cannot corrupt an
  active loop. Suite invocations in one checkout hold an exclusive lock around
  shared artifacts and logs; test subprocesses do not inherit that lock descriptor.
- INT/TERM cancels the suite without reporting interrupted tests as failures or
  scheduling more tests. Lock waits and artifact prebuilds are cancellable too.
  The harness snapshots worker descendants before terminating parents, including
  watch processes in separate sessions, bounds shutdown with a forced kill,
  reaps workers, and exits 130/143. Helper signal
  handlers clean up and exit rather than returning into a deleted scratch tree.
- On Bash 5.1+, execution defaults to four workers; older Bash remains sequential.
  `-j JOBS` or `KAME_TEST_JOBS` sets the pool size (`1` makes the run sequential).
  The bounded worker pool immediately refills a freed slot. Only tests
  explicitly reviewed in `tests/PARALLEL.tsv` join that pool; each row contains a
  repository-relative script path and a safety reason. All other tests, including
  new or unclassified scripts, run exclusively after the entire pool drains, in
  their original selection order, even if a parallel test failed. No test is skipped.
- Parallel-safe review includes the script's helpers: writes must be fixture-local,
  shared artifacts must remain unchanged after prebuild, and assertions must not
  rely on timing thresholds. Watch, backpressure, cancellation, terminal-timing and
  shared-artifact build checks remain exclusive unless specifically reviewed.
  A missing parallel list makes every test exclusive; in parallel mode, malformed
  entries fail before execution. Verbose output remains sequential and preserves
  selection order.
  Parallel runs prebuild native and WASM artifacts before starting workers and
  schedule only the safe pool longest-first using cached durations.
- `test-start` creates a scratch directory under `build/tests/`, exports it as
  `TMPDIR`, and changes into it; `test-end` reports and removes it.
- Results are recorded in an append-only file inside the scratch directory, so
  assertions made in subshells or background jobs still reach the report.
- Test scripts source `tests/sh/lib-bootstrap.sh` (which loads `lib-testing.sh`
  and `lib-cli.sh`), call `test-start`, run steps and assertions, and finish
  with `test-end`.

The curated `test-wasm` gate prebuilds both the native CLI and the packaged
WASM pair, then supplies `KAME_TEST_PREBUILT` to every script. Nested Make calls
reuse these artifacts rather than waiting for the outer gate's project lock.

### Human output levels

`KAME_TEST_VERBOSITY` selects the human output level, inherited by nested test
processes; `harness.sh -q` and `-v` are equivalents. The level changes only
human stdout/stderr, never the append-only result log or exit codes.

| Level | Direct suite output |
| --- | --- |
| `quiet` | Same per-step tallies as `compact`; intended for harness invocation |
| `compact` (default) | One line per step with a pass tally (`N✓`), plus every failure with full detail |
| `verbose` | One line per passing assertion (historical behavior) |

- Passing assertions are never dropped from the result log; compact and quiet
  fold them into a per-step tally. A failing assertion always reveals its step
  and prints its message, diff, or diagnostic regardless of level.
- In both `compact` and `quiet`, `harness.sh` runs each test with output captured
  under `build/tests/logs/`
  and prints one line per file (`EOK`/`EFAIL`, elapsed, path). On failure it
  replays the captured log, so a red test remains fully debuggable while a
  passing suite stays small. In `verbose`, it streams suite output instead.
- The harness persists each test's last whole-second runtime under
  `build/tests/runtime-cache/`, outside the cleared log directory. It estimates
  the initial and remaining time from cached durations, using their mean for
  tests without samples; the estimate is marked unknown until a sample exists.
  Durations measure each worker's own execution, not time spent waiting for other
  tests. Parallel output labels the sum as work remaining, not wall-clock ETA.
- With interactive stderr and a non-dumb terminal, the harness emits OSC 9;4
  progress at startup and after each test. Percentages use the initial ETA
  duration weights (the cached mean for unknown tests), or completed/total when
  no timing history exists. Failures switch to error progress; completion and
  cancellation clear the indicator. Redirected logs contain no progress codes.
- Incidental helper traces (`test_log_message`, expected-failure command echo,
  CLI build output) are verbose-only; the CLI build log is retained and shown
  if the build fails.

## Binary contract (`tests/sh/lib-cli.sh`)

- `KAME` points at `dist/kame`.
- Outside prebuilt runs, `cli_build` runs `build.sh` when a source is newer than
  the binary. `build.sh` holds a lock, so concurrent runs build once.
- Every invocation runs with a controlled environment (`LC_ALL=C`, `TZ=UTC`,
  `HOME=$TEST_PATH`, no leaked `TMPDIR`) and a `timeout` safety bound.
- `CDPATH` is unset so `cd` cannot pollute captured output.
- Background and signal helpers (`cli_spawn`, `wait_for_status`,
  `wait_for_pid_gone`) set globals instead of echoing, because command
  substitution would move the child into a subshell where `wait` cannot reap it.

Helper surface: `cli_require_tools`, `cli_build`, `cli_run`, `cli_spawn`,
`cli_wait`, `wait_for_file`, `wait_for_status`, `wait_for_pid_gone`,
`cli_expect_status`, `cli_expect_status_nonzero`, `cli_expect_stdout`,
`cli_expect_stdout_file`, `cli_expect_stdout_empty`, `cli_expect_stderr`,
`cli_expect_stderr_empty`, `cli_expect_stderr_contains`,
`cli_expect_stdout_contains`, `cli_expect_printable`, `cli_expect_file`,
`cli_expect_file_bytes`, `cli_expect_no_file`, `cli_expect_dir`,
`cli_expect_jsonl`, `cli_json_types`, `cli_expect_json_query`,
`cli_expect_event`, `cli_expect_diagnostic`, `fixture_copy`, `fixture_path`,
`lang_fixture`, `tests_data_path`, `set_mtime`, `run_count`, `kill_tree`,
`test_set_verbosity`.

## Fixture contract

Fixtures are inputs, never outputs: tests copy them with `fixture_copy` before
use. Fixture scripts are hermetic POSIX `sh`; recipes are indented with one tab
and files use LF/UTF-8. Volatile data never appears in goldens. `tests/data/README.md`
is the fixture catalog.

## Determinism rules

- Execution counts use marker files appended by recipes, not sleeps.
- Freshness edges use `touch -d` with fixed epochs.
- JSON comparisons drop `node`, `request`, `generation`, and `attempt` fields.
- Concurrency tests assert invariants (completion sets, shared-node run counts)
  rather than interleavings.
- Signal tests use bounded polling and reap their process groups.
- Every test passes alone and in any grouping.

## Conformance coverage

`tests/CATALOG.tsv` is the authoritative suite inventory, not a substitute for
clause-by-clause acceptance criteria. Native and WASM must agree on portable
language/runtime behavior; host-specific tests require execution on that host.
Stream tests must cover atom/batch/nested-source lifting, callback replacement,
coalescing, fairness, ownership and retained interest through reactive rebinding.

### Unified-run requirements

Native/WASM conformance covers:

- Canonical `eq?`/`ne?`/`lt?`/`gt?`/`lte?`/`gte?` and `in?`, symbolic comparisons,
  and compatibility aliases have the same results and callable contracts. Naming
  checks enforce the explicit predicate inventory and logical/conversion exceptions.
- Ordering adjacent integers beyond 2^53 and at int64 bounds is exact. Mixed
  integer/float comparisons cover fractions, signed zero, infinities, and NaN
  rejection without out-of-range casts on either host.
- `apply` always spreads the argument list, including zero/unary/rest callables
  and registry aliases. `first` agrees with `nth 0` for lists and Unicode strings.
- Kind predicates accept opaque values without comparison or invocation; `empty?`
  distinguishes empty containers from absence, zero, false, and whitespace.
- `has-key?` distinguishes absent and nil-valued fields; lazy `if` computes only
  the selected default. `get` remains eager. `success?` tests accepted status
  Results, validates required fields, and never swallows unaccepted failures.
- Leading interpolated path atoms parse consistently in Kash definitions, returns,
  and value headers, while standalone template openers remain rejected.

- Nil/false-only truth across boolean operations, expression conditions and
  filtering, including zero and empty text/bytes/lists/records. Explicit count
  checks distinguish emptiness from absence and preserve nil-valued members.
- Lossless capture of whitespace, embedded line endings, CRLF, newline-only and
  empty stdout; typed reuse adds no splitting/reparse. Consumer conversion tests
  distinguish broad `strip` from `line TEXT`, which removes exactly one terminal
  LF and preserves a preceding CR and all other whitespace.
- List spread with empty and multiple operands, nested and nil members, invalid
  operand kinds, lazy selection, and suspension. Parse/format/clone/AST inspection
  preserves spread syntax, and resumed operands neither replay effects nor append
  duplicate elements. Spreads into lists, records and application arguments
  keep their kinds; a record spread into a list or argument position, and a
  list spread into a record, remain invalid.
- Indented `def` functions with fixed/rest arguments, lexical capture, forward
  references, fresh call-local definitions, nested calls, and unused bodies.
  `return VALUE` unwinds only its own call through branches and loops; returned
  values (default `nil`), `$?(f x)` outcome records, derived function statuses
  in pipelines, `exit` ending the enclosing process-like unit, and call-local
  deferred cleanup agree on both hosts. Invalid headers, empty bodies, duplicate bindings, and misplaced
  returns fail before effects. Suspension never replays completed body statements
  or return operands, and cleanup failures retain the primary failure.

- Direct `.km`, `.kame`, `.kash`, and `.ksh` execution versus `do run` equivalence.
- Inline/stdin language selection and unknown-suffix validation without effects.
- Repeated/interleaved files and `-c` fragments: compile the whole sequence before
  execution, then share definitions and run work in input order. Include a rule
  build followed by a value expression reading its definition, and a Kash file
  followed by a default-Kame inline fragment.
- Syntax errors, missing later files, duplicate top-level names, and invalid
  static entries prevent earlier effects; runtime failure stops later fragments
  without replay or rollback. Verify distinct inline source spans and forward
  references across file/inline boundaries.
- Named value entries, forward lazy definitions, top-level expression sequencing,
  definitions-only defaults, empty programs, explicit script output, optional
  `--print-result`, and retained expr/selected-entry display. Verify exact
  machine-readable stdout and JSON Lines with and without result display.
- Explicit source sequencing, discovered-build append behavior, and literal
  target escapes/`--entry` selection for program-like suffixes.
- Literal `NAME=VALUE` classification before source suffixes, including after
  rule fragments and when VALUE contains interpolation/process-looking data.
- Source resolution before `-C`, with no implicit change to the source directory.
- Program arguments after `--`, including empty frames and whitespace-bearing values.
- Language-specific defaults and rejection of inappropriate options before effects.
- First-fragment capability defaults, inherited policy in later languages, shared
  cwd/args/timeout budgets, and whole-session dry-run suppression.
- Kash stdin isolation, recovery, cancellation, async handles across fragments,
  and owned async joining at whole-session completion rather than file boundaries.
- `do kash` follows the unified runner with Kash as its initial language.
  `do expr` reports `CMD_UNKNOWN` and names `do run --lang expr -c TEXT`.

Fixtures and advertised examples must remain runnable; regression coverage
continues to apply when test infrastructure changes.

### Configuration and composition requirements

Native/WASM conformance covers the contracts in 004, 009, 011 and 018:

- Authored defaults, `KAME_NAME` strings, ordered `--define`/`--set` options and
  final-precedence bare assignments; ordinary `=` values remain configurable.
- False versus the string `"false"`, empty lists, and list elements containing
  spaces. Overrides replace complete contributed aggregates without demanding
  their original operands; authored contributions preserve order and duplicates.
- A valid literal with an invalid setting shape is accepted by the CLI but fails
  when its authored checked path is demanded. Include element constraints,
  setting-specific `USER_ERROR` without rejected-value disclosure, unused checks,
  and pure checks used during source selection and computed output registration.
- Consumer settings before includes, contributions afterward, and repeated and
  nested includes. Conflicts locate both definitions and include sites; skipped
  defaults and valid repeated contributions are not diagnosed as conflicts.
  Formatting preserves this declaration order.
- Literal `--mtime=@0` in direct Kash, quoted or unquoted, retains argv bytes
  and formats idempotently, while `${…}` in a command word reports the
  action-context boundary.

### Kame finalization requirements

Conformance for [043-kame-finalization.md](043-kame-finalization.md) covers:

- Both callable signatures; optional timeout options, defaults, limits and
  pre-callback validation; aliases, `apply`, lazy definitions and nil/false results.
- Every body/cleanup outcome combination, secondary locations, sticky capability
  denial/cancellation, body timeouts and separate cleanup deadlines.
- Inside-out unwinding with a shared outer deadline; shorter inner limits,
  no extension by longer inner limits, skipped finalizers and repeated signals.
- Body and cleanup async ownership, join/cancel/reap ordering, shared-dependency
  isolation, suspension without replay, invalidation and retry teardown ordering.
- Accepted and unaccepted effect ordering, visible cleanup effects after body
  failure, rejection of rendering/deferred-only contexts and effect-free dry-run.
- Native/WASM graceful cancellation and disposal, unavailable host support,
  backpressure and repeated lifecycle checks with harmless fixture work.

## Suite acceptance criteria

- `tests/sh/harness.sh` exits 0 on a clean checkout after `make test-cli`.
- Every catalog test file has a row and every row resolves to a file.
- No test writes under `tests/data`.
- Normalized event streams and artifacts are identical across fresh copies.
- Fixing a defect never weakens a test: assertions cite their governing spec in
  a header comment.

## Lifecycle verification

Live-output tests require human and JSON chunks before recipe completion and
watch output before session termination. Artifact-reuse checks establish a successful Kame record before asserting an
unchanged build skips; outputs built by another system are not reuse evidence.
The revision stays stable during build-mode gates because the generated build ID
follows Git HEAD.
