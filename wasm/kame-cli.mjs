#!/usr/bin/env node
// `kame` on Node: node kame-cli.mjs [ARGUMENT...]
import fs from "node:fs";
import path from "node:path";
import v8 from "node:v8";
import { run } from "./host.mjs";

// Deep expressions need more than the usual megabyte; threads that start a
// program have eight on Linux and macOS.
v8.setFlagsFromString("--stack-size=6000");
// The module comes with the program: check each function when it first runs.
v8.setFlagsFromString("--wasm-lazy-validation");
// Node cannot exit while V8 optimizes a function, and the largest take seconds:
// only those that keep running are worth it.
v8.setFlagsFromString("--wasm-tiering-budget=400000000");
// Node sometimes never exits: it waits for the thread that compiles JavaScript,
// which waits for Node to collect garbage. Without that thread it cannot happen.
v8.setFlagsFromString("--no-concurrent-sparkplug");

// `dist/kame.js` has the module next to it, this file in `dist`.
const near = new URL("./kame.wasm", import.meta.url);
const bytes = fs.readFileSync(process.env.KAME_WASM || (fs.existsSync(near) ? near : new URL("../dist/kame.wasm", import.meta.url)));
const module = new WebAssembly.Module(bytes);
const name = path.basename(process.argv[1]).startsWith("kash") ? "kash" : "kame";
setImmediate(() => run(module, [name, ...process.argv.slice(2)]));
