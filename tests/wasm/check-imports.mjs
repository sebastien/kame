#!/usr/bin/env node
// Check the Go WASI import boundary and public C declaration coverage.
import { readFile } from 'node:fs/promises';
import process, { argv, stderr, stdout } from 'node:process';

const wasmPath = argv[2] ?? 'build/wasm/kame.wasm';

let bytes;
try {
  bytes = await readFile(wasmPath);
} catch (error) {
  stderr.write(`wasm-imports: cannot read ${wasmPath}: ${error.message}\n`);
  process.exit(1);
}

let module;
try {
  module = await WebAssembly.compile(bytes);
} catch (error) {
  stderr.write(`wasm-imports: ${wasmPath} is not a valid module: ${error.message}\n`);
  process.exit(1);
}

const imports = WebAssembly.Module.imports(module);
const runtimeImports = new Set(['sched_yield', 'proc_exit', 'args_get', 'args_sizes_get', 'clock_time_get', 'environ_get', 'environ_sizes_get', 'fd_write', 'random_get', 'poll_oneoff', 'fd_close', 'fd_read', 'fd_fdstat_get', 'fd_fdstat_set_flags', 'fd_prestat_get', 'fd_prestat_dir_name']);
if (imports.some(entry => entry.module !== 'wasi_snapshot_preview1' || entry.kind !== 'function' || !runtimeImports.has(entry.name))) {
  const rendered = imports.map((entry) => `${entry.module}.${entry.name} (${entry.kind})`).join(', ');
  stderr.write(`wasm-imports: module has unexpected host imports: ${rendered}\n`);
  process.exit(1);
}

const exports = WebAssembly.Module.exports(module);
const header = await readFile(new URL('../../src/c/wasm/kame_wasm.h', import.meta.url), 'utf8');
const declarations = new Set([...header.matchAll(/\b(?:u?int(?:32|64)_t|void)\s+(kame_wasm_\w+)\s*\(/g)].map(match => match[1]));
const functions = new Set(exports.filter(entry => entry.kind === 'function' && entry.name.startsWith('kame_wasm_')).map(entry => entry.name));
const missing = [...functions].filter(name => !declarations.has(name));
const extra = [...declarations].filter(name => !functions.has(name));
if (missing.length || extra.length) {
  stderr.write(`wasm-header: missing declarations: ${missing.join(', ') || 'none'}; declarations without exports: ${extra.join(', ') || 'none'}\n`);
  process.exit(1);
}
stdout.write(`wasm-imports: ${wasmPath} has only Go runtime WASI imports and exports ${exports.length} symbols\n`);
