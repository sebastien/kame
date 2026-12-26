// Formats and parses Kame and Kash sources with `kame-language.wasm`.
//
//   import { load } from "./kame.mjs";
//   const kame = await load(bytes);          // a buffer or a WebAssembly.Module
//   kame.format("task a\n", { language: "km" });  // { ok, text } or { ok: false, diagnostics }
//   kame.parse("echo hi", { language: "kash" });  // { ok, tree } or { ok: false, diagnostics }

const LANGUAGES = ["km", "kash", "expr", "template"];

export async function load(source) {
  const module = source instanceof WebAssembly.Module ? source : await WebAssembly.compile(source);
  const wasm = (await WebAssembly.instantiate(module, {})).exports;
  wasm.__wasm_call_ctors?.();

  function take(size) {
    const at = wasm.blood_alloc(Math.max(size, 1), 16) >>> 0;
    if (at === 0) throw new RangeError("out of memory");
    return at;
  }

  function call(op, source, { language = "km", name = "<command:1>", file = false } = {}) {
    const lang = LANGUAGES.indexOf(language);
    if (lang < 0) throw new TypeError(`unknown language: ${language}`);
    const label = new TextEncoder().encode(name);
    const text = typeof source === "string" ? new TextEncoder().encode(source) : source;
    let room = text.length * 4 + 4096;
    for (;;) {
      const held = [];
      try {
        const a = take(label.length); held.push([a, label.length]);
        const b = take(text.length); held.push([b, text.length]);
        const c = take(room); held.push([c, room]);
        // Views are made late: memory may have grown.
        new Uint8Array(wasm.memory.buffer).set(label, a);
        new Uint8Array(wasm.memory.buffer).set(text, b);
        const size = Number(wasm.kame_language(op, lang, file ? 1 : 0, a, label.length, b, text.length, c, room));
        if (size > room) { room = size; continue; }
        const out = new Uint8Array(wasm.memory.buffer).slice(c, c + size);
        return { ok: out[0] === 1, text: new TextDecoder("utf-8", { ignoreBOM: true }).decode(out.subarray(1)) };
      } finally {
        for (const [at, size] of held) wasm.blood_free(at, Math.max(size, 1));
      }
    }
  }

  const failure = (text) => ({ ok: false, diagnostics: text.trimEnd().split("\n").map((line) => JSON.parse(line).diagnostic) });

  return {
    format(source, options) {
      const r = call(0, source, options);
      return r.ok ? r : failure(r.text);
    },
    parse(source, options) {
      const r = call(1, source, options);
      return r.ok ? { ok: true, tree: JSON.parse(r.text) } : failure(r.text);
    },
  };
}
