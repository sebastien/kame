---
revision: 2
---

# Embedding APIs

> **Language boundary:** [055](055-unified-kame-kash-language.md) supersedes
> all earlier source examples and parse/format expectations. Embedded source
> uses explicit process syntax. Preserve host API and authority boundaries.

## Scope

For setup and runnable examples, see the [embedding reference](../ref-embedding.md).
This specification defines the required API and ownership contracts.

Interfaces for other languages expose Kame without changing the CLI grammar. They
copy all values and events that cross the boundary.

JavaScript has the formatter and parser (`wasm/kame.mjs`). There is no
JavaScript library that evaluates or builds: programs start the CLI, native or
`dist/kame.js`.

Other specifications speak of embedding hosts, host requests and callbacks. These
describe the boundary between evaluation and its host; no public library exposes
it now.
The Python API is an asynchronous client for the installed `kame` executable.
It uses the public CLI protocol, exposes copied parse/evaluation results,
builds and watch events, and owns and reaps every subprocess it starts.

## JavaScript contract

```js
import { readFile } from 'node:fs/promises';
import { load } from './wasm/kame.mjs';

const kame = await load(await readFile('./dist/kame-language.wasm'));
kame.format('task a\n', { language: 'km' });      // { ok, text } or { ok: false, diagnostics }
kame.parse('echo hi', { language: 'kash' });      // { ok, tree } or { ok: false, diagnostics }
```

`language` is `km`, `kash`, `expr` or `template`. Results equal those of `do fmt`
and `do parse`. The module needs no host and works in a browser.

## Python contract

The `src/py/kame.py` module exports an async context-managed `Kame` client. It
accepts an executable path, a working directory and explicit capability
grants. `compile`, `evaluate`, and `build` return copied Python strings,
records, and event objects. `watch` is an async iterator. Each request starts a
managed CLI process; cancellation terminates and reaps its process group, and
`close()` awaits all active requests before returning. No third-party Python
dependency is required.

Python compilation follows Kame source suffixes and accepts an explicit language.
The Python client uses Kame's configured CLI host services. It forwards explicit
grants and follows the CLI's documented default grant policy. Its watch API
currently accepts Kame programs (`.km`, `.kame`) that declare rules and yields the CLI's copied JSON events.

## Lifecycle and ownership

- Grants are forwarded, and the CLI's documented defaults apply without them.
- Cancellation and disposal reap every process that was started, and are safe to
  repeat.
- Repeated use retains no watches, child processes or temporary source files.

## Acceptance

- `do fmt`/`do parse` and the JavaScript module agree byte for byte.
- Python tests cover parse/evaluate/build/watch, grant forwarding, cancellation,
  repeated calls, copied results, and context-manager cleanup (`T010-33`).
- At least 100 repeated lifecycle cycles leave no child process, temporary file or
  watch.
