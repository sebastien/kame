# Contributing

Kame is written in [Blood](https://blood-lang.org/). Use this guide for setup and
local checks; [the implementation](implementation.md) describes the sources, and
the [architecture](spec/001-architecture.md) and [test contract](spec/013-tests.md)
define the boundaries and acceptance requirements.

## Prerequisites and first build

From the repository root, provide:

- Use Blood 0.0.19, the version pinned in [CI](../.github/workflows/ci.yml).
  Check `blood --version` before building. Blood 0.0.25 rejects mutations
  of pattern bindings in `build.blood`, `usage.blood` and `vm.blood`.
  `blood guide` explains the language, `blood guide std` its library.
- For CLI tests: Bash, GNU Make, Python 3, `jq`, `rg` (ripgrep), `timeout`,
  `flock`, `sha256sum`, `ps`, `touch`, `mktemp`, `diff`, `realpath`, and
  `readlink`; some platforms need GNU utilities on PATH.
- For the runner on Node: Node.js 18+, `wasm-ld` (LLVM) and `wasm-opt`
  (binaryen). `KAME_WASM_LD` and `KAME_WASM_OPT` name them when they are not on
  PATH. The CLI tests compare both builds, so they need these too.
- `shfmt` when using `make fmt`.

```sh
make build                # dist/kame and dist/kash, without needing Kame
dist/kame dist-wasm       # dist/kame.js and dist/kame.wasm, some minutes
```

`make GOAL` first builds a Kame from the checkout into
`.kame/bootstrap/source/`, which then runs the Kamefile. That one builds from
`build/stamped`, a copy of the sources that names the version and the revision.
So the first build compiles twice; later ones are incremental. Use `--release` with `blood`:
development builds do not link with Blood 0.0.19.

## Repository map

| Location | Responsibility |
| --- | --- |
| `reactive` | The engine, a package of its own. |
| `kame` | Language, evaluation, builds, Kash and its shell, command line. |
| `wasm` | The Node host, packaging for Node and Windows, the JavaScript formatter. |
| `src/py` | Async Python client of the CLI. |
| `src/kash`, `src/sh` | Release helpers and benchmarks. |
| `tools` | Generator of `kame/width.blood`. |
| `tests` | Black-box CLI catalog, fixtures and helpers. |
| `examples` | Runnable consumer lessons. |
| `docs/spec`, `docs/skills/kame` | Normative contracts and practical agent/user references. |
| `.github/workflows` | CI. |

## Choose checks by scope

| Command | Coverage |
| --- | --- |
| `blood check && blood test --release` | Engine, language and build tests; run after every edit. |
| `make test-unit` | The same, and the tests of the Node host. |
| `tests/sh/harness.sh -q tests/T013-04-meta-layer-examples.sh` | One CLI suite. |
| `make test-cli` | All CLI suites, on the native build and on Node. |
| `make test-wasm` | The curated suites that compare the two. |
| `make test` | `test-unit` and `test-cli`. |

The harness runs four workers by default on Bash 5.1+; `KAME_TEST_JOBS=1`
serializes it. Concurrency only applies to reviewed entries in
`tests/PARALLEL.tsv`, with a reason for each entry. All unlisted tests run alone
after the pool drains; new tests are exclusive by default. Review helper scripts
too before adding a parallel-safe row. Some suites split their value checks from
lifecycle work: `T004-16`/`T004-20`, `T006-06`/`T006-10`, `T007-14`/`T007-15`,
`T017-07`, `T017-17`, `T017-19`/`T017-25`, `T017-22`/`T017-24`,
`T036-01`/`T036-03` and `T038-01`/`T038-06`. How the suite
differs from the one of the Go version is under
[the test suite](implementation.md#the-test-suite).

`make bench` runs `src/sh/benchmark-kash.py` (Kash workloads), `make bench-watch`
times edits in watching builds on Linux, and `src/sh/benchmark-cli.py` measures
startup. Compare several runs on the same machine.

A cross-compiled binary or a `--version` that runs is not evidence that the suite
passes on that system. The [test catalog](../tests/CATALOG.tsv) is an inventory,
not a pass report.

## Documentation changes

- Keep specs normative: define intended behavior, not completion dates or test
  histories. Put unfinished implementation work in `TODO.md`.
- When a refining spec changes a contract, update the base spec, practical
  reference, glossary, and affected examples together; link to the refinement.
- Keep one preferred vocabulary: definitions bind names, symbols use `:name`,
  and targets may identify files, phony tasks, cached tasks, or services.
- Smoke-test changed snippets with native and WASM backends where applicable,
  check relative links, and run the examples regression above for lesson changes.
- `make fmt` formats tracked shell sources and the root `Kamefile`.
  Review the diff for unrelated changes.

For installation/trust setup, see [installation](ref-installation.md); for
use from Python and JavaScript, see [embedding APIs](ref-embedding.md).
