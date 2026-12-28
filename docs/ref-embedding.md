# Embedding Kame

Use Kame from another program to evaluate values, build targets, or consume watch
events without parsing human CLI output. Python has an asynchronous client that
starts the CLI. JavaScript has the formatter and parser as a module; to build or
evaluate from JavaScript, start `kame --json` or `node dist/kame.js --json`.

## JavaScript: formatter and parser

`kame ./dist/kame-language.wasm` builds the module. From the repository root:

```js
import { readFile } from 'node:fs/promises';
import { load } from './wasm/kame.mjs';

const kame = await load(await readFile('./dist/kame-language.wasm'));
console.log(kame.format('a   :\n', { language: 'km' }).text);
console.log(kame.parse('$ echo hi', { language: 'kash' }).tree);
```

`language` is `km`, `kash`, `expr` or `template`. A result with `ok: false` has
`diagnostics`. The module needs no host functions and works in a browser.

## Python: source checkout

Requires Python 3.11+ and a CLI executable (`make dist` supplies `dist/kame`).
Run from the repository root with `PYTHONPATH=src/py python3 example.py`.
`python3 -m pip install -e .` installs `kame-embed` (import `kame`), not the CLI.

```python
import asyncio
import tempfile
from pathlib import Path
from kame import Kame

async def main():
    executable = str(Path('dist/kame').resolve())
    with tempfile.TemporaryDirectory() as cwd:
        async with Kame(executable, cwd=cwd) as kame:
            print(await kame.evaluate('count[[1, 2, 3]]'))  # 3
            values = await kame.compile('answer = 42\n')
            print((await values.build('answer'))['results'][0]['value']['data'])  # 42
            program = await kame.compile(
                './hello.txt = "hello"\n', name='example.km')
            await program.build('./hello.txt', grants={'read': ['.'], 'write': ['.']})
            print(Path(cwd, 'hello.txt').read_text())  # hello

asyncio.run(main())
```

`Kame()` otherwise uses executable `kame` on PATH. Constructor `cwd`, `env`, and
`grants` apply to its requests; a call's `grants` replaces the constructor mapping.
`compile` infers Kame (`.km`, `.kame`, and `Kamefile`), Kash (`.kash`, `.ksh`),
or template (`.kmt`) from the name, which defaults to `embedded.km`. An explicit
`language` overrides inference. Program expression evaluation and watching require
Kame programs.
Each operation launches a CLI process; compiled sources live in temporary files.

## Results

- Pure evaluation returns Kame text such as `42`, `true`, `{value = 1}`,
  or a quoted string. Byte results can be raw UTF-8 text.
  Python returns captured stdout with trailing newlines removed, so `out!` output
  is mixed with the displayed result; stderr is not part of that value.
- `build` returns `{'results': …, 'events': …}` in target/event order; `targets`
  accepts one string or multiple names; `out` also finds the file `./out`. For `answer = 42`, `results` is
  `[{'target': 'answer', 'value': {'kind': 'int', 'data': 42}}]`, with `None`
  when no matching value event exists. Events are JSON records.

## Authority

- Python uses `{'read': ['./data'], 'run': True, 'env': ['HOME']}`. `True` emits an
  unrestricted grant; `False` or `[]` emits no option. Empty mappings do **not**
  disable CLI defaults. Standalone value evaluation denies capabilities by default.
  Kash and watches default to cwd read/write plus process execution. Explicit grant options replace
  those defaults. The wrapper has no separate deny-all-defaults option.
- Scoped run grants require explicit executable paths; legacy shell-text execution
  needs unrestricted run authority. Grants do not sandbox a child's internal I/O.

## Lifecycle

### Cancellation and disposal

- Cancel Python request tasks with `task.cancel()` and await them; cancellation
  terminates/reaps owned processes (process groups on POSIX). `await program.close()`
  also removes temporary source files; `async with Kame(...)` closes all owned work.
  Failures, also to start Kame, raise `KameError` with `returncode`/`stderr`.

### Watches

- Python watches require a Kame program and yield individual CLI JSON events
  from the CLI's filesystem watcher. `program.watch(targets,
  debounce_ms=200, cancel_on_change=True)` configures the quiet period and
  cancels active work on a detected change. There is no `invalidate` method.
  Always `await watch.close()` in `finally`; a loop break alone does not close it.

### Finalization

Kash `defer` actions run during invocation completion/finalization with the
original grants. Cancellation reaps user processes before cleanup; this is not
remote rollback or a guarantee under SIGKILL/crash. See the
[operational cookbook](kash-cookbook.md).
