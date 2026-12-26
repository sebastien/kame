---
revision: 2
---

# WebAssembly Host

> **Language revision 3:** use [055](055-unified-kame-kash-language.md)
> for embedded source and parser conformance, superseding older examples.
> Typed target identity and invalidation must agree with native execution.
> Host grants and request/completion boundaries remain binding.

## Purpose

`dist/kame.js` with `dist/kame.wasm` is the counterpart of the native CLI in
`009-cli.md` for places without a native build: Windows, macOS and any system
with Node 18 or later. It is a command, not a library; for JavaScript there is
the smaller formatter and parser described below.

```text
node dist/kame.js [OPTIONS] [TARGET...]
node dist/kame.js do COMMAND [OPTIONS] [ARG...]
```

## Artifacts

- `dist/kame.wasm` is `kame.main` built for `wasm32-unknown-unknown` and passed
  through `wasm-opt --asyncify`, which lets it wait and `fork`.
- `dist/kame.js` is one ESM file without dependencies, joined from `wasm/*.mjs`
  by `wasm/pack.mjs`. It loads the `kame.wasm` next to it, under whatever name it
  has itself; `KAME_WASM` names another module.

The module imports the C functions that the program would call on Unix, and
nothing else. There is no separate protocol, and no stable ABI is promised.

## Host

`wasm/host.mjs` provides processes, `fork`, pipes, files, signals, clocks and
locks. Each process is an instance with its own memory; all share one thread.

- Permissions are checked by the module, as natively.
- Node has no `flock`. Runners exclude each other with entries in `FILE.held`
  beside a lock file, drop entries of processes that are gone, and heed the locks
  of native runners on Linux; the native build heeds these entries.
- A path `C:\...` of Windows is `/c/...` inside Kame, and an argument that begins
  so reaches programs as `C:/...`.
- Stopping a recipe on Windows ends its programs at once.
- `do clean` (`040`) is descriptor-relative on Linux, through `/proc/self/fd`. On
  Windows and macOS it checks a folder and then uses its path, so a replacement in
  between is not excluded there as `040` requires.

## CLI contract

The runner follows `009-cli.md`: options, commands, separation of streams, exit
statuses, JSON events, inspection, caching, watching and `do clean`. `--version`
prints the identity built into the module, with runtime `Blood`.

What the host cannot do fails with a diagnostic rather than being skipped:
`source bash FILE as NAME` is refused. Calls nest 250 deep instead of 1000.

## Formatter and parser

`dist/kame-language.wasm` has no imports. `wasm/kame.mjs` gives it to JavaScript
as `load(bytes)`, whose result has `format(source, options)` and
`parse(source, options)`. Both return what `do fmt` and `do parse` print, byte
for byte.

## Acceptance

- Evaluation, formatting, parsing, inspection and builds give the same output
  and exit status as the native CLI (`T010-*`, and the suites that `make
  test-wasm` runs).
- SIGINT and SIGTERM reach active recipes, and the runner exits 128 plus the
  signal.
- A native and a Node runner in one project exclude each other.
- A renamed `kame.js` finds its module, also in a CommonJS project.
