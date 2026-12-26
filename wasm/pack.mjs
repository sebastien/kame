// Joins the runner's modules into one file: node wasm/pack.mjs dist/kame.js
// Each module becomes a function that returns what it exports.
import fs from "node:fs";

const here = new URL("./", import.meta.url);
const imports = new Set();
const parts = [];

function add(file, exported) {
  let text = fs.readFileSync(new URL(file, here), "utf8").replace(/^#!.*\n/, "");
  text = text.replace(/^import .* from "node:[^"]+";\n/gm, (line) => { imports.add(line); return ""; });
  text = text.replace(/^import \* as (\w+) from "\.\/(\w+)\.mjs";\n/gm, "const $1 = $2Module;\n");
  text = text.replace(/^import (\{[^}]*\}) from "\.\/(\w+)\.mjs";\n/gm, "const $1 = $2Module;\n");
  const names = [];
  text = text.replace(/^export ((?:async )?(?:function|class|const|let) (\w+))/gm, (_, head, name) => { names.push(name); return head; });
  const left = /^(?:import|export)\b.*/m.exec(text);
  if (left) throw new Error(`${file}: cannot join: ${left[0]}`);
  parts.push(exported ? `const ${exported}Module = (() => {\n${text}\nreturn { ${names.join(", ")} };\n})();\n` : text);
}

add("windows.mjs", "windows");
add("claims.mjs", "claims");
add("host.mjs", "host");
add("kame-cli.mjs");

const out = process.argv[2];
fs.writeFileSync(`${out}.new`, `#!/usr/bin/env node\n// Made from wasm/*.mjs by wasm/pack.mjs.\n${[...imports].sort().join("")}\n${parts.join("\n")}`, { mode: 0o755 });
fs.renameSync(`${out}.new`, out);
