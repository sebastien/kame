#!/usr/bin/env bash
# Spec: docs/spec/048-kash-practical-scripting.md — regular-file record iteration
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T048-08 Kash regular-file record loops"
cli_build
wasm_runner=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
CLI_BIN="$CLI_BIN" WASM_RUNNER="$wasm_runner" RECORD_WORK="$TMPDIR" node <<'JS'
const { spawnSync } = require('node:child_process');
const { writeFileSync, mkdirSync } = require('node:fs');
const { join } = require('node:path');
const assert = require('node:assert/strict');
const work = process.env.RECORD_WORK;
mkdirSync(join(work, 'sub'));
const files = {
  lines: 'a\r\n\nb\rdata\nlast', nul: Buffer.from('a\0\0b\n\r\0last'), empty: '',
  lf: '\n', final: 'a\n', cr: 'a\r', embedded: Buffer.from('a\0b\n'),
  invalid: Buffer.from([0xff, 10]), tail: Buffer.from([97, 10, 0xff]),
  max: 'x'.repeat(65536), maxlf: 'x'.repeat(65535) + '\n',
  excess: 'x'.repeat(65537), excesslf: 'x'.repeat(65536) + '\n',
  boundary: [255, 256, 257].map(n => 'x'.repeat(n)).join('\n'),
  many: 'a\n'.repeat(1000), 'sub/items': 'scoped\n',
  deadline: 'a\n'.repeat(1000000),
};
for (const [name, bytes] of Object.entries(files)) writeFileSync(join(work, name), bytes);
let checks = 0;
for (const runner of [[process.env.CLI_BIN], [process.execPath, process.env.WASM_RUNNER]]) {
  const run = (source, output, expected = 0, code, extra = []) => {
    const result = spawnSync(runner[0], [...runner.slice(1), 'do', 'run', '-C', work, ...extra, '-l', 'kash', '-c', source], { input: 'borrowed', encoding: 'utf8', timeout: 12000, maxBuffer: 4 * 1024 * 1024 });
    // A script may end before all of the input that it does not read is written.
    if (result.error?.code === 'EPIPE') delete result.error;
    assert.equal(result.error, undefined, source);
    assert.equal(result.status, expected, `${source}: ${result.stderr}`);
    assert.equal(result.stdout, output, source);
    if (code) assert.match(result.stderr, new RegExp(code), source);
    checks++;
  };
  run('for line from ./lines "lines"\n\t$ printf "[%s]" $line', '[a][][b\rdata][last]');
  run('for line from ./nul "nul"\n\t$ printf "[%s]" $line', '[a][][b\n\r][last]');
  run('for line from ./empty "lines"\n\t$ printf forbidden\n$ printf X', 'X');
  run('for line from ./lf "lines"\n\t$ printf "[%s]" $line', '[]');
  run('for line from ./final "lines"\n\t$ printf "[%s]" $line', '[a]');
  run('for line from ./cr "lines"\n\t$ printf "[%s]" $line', '[a\r]');
  run('for line from ./lines "lines"\n\tlocal := line\n\t$ printf "[%s]" $local\n\tcontinue\n\t$ printf forbidden', '[a][][b\rdata][last]');
  run('input-file[] =\n\tout!["S"]\n\treturn ./final\nfor line from input-file[] "lines"\n\t$ printf %s $line', 'Sa');
  run('source := "./final"\nfor line from source "lines"\n\t$ printf %s $line', 'a');
  run(`source := resource["file://${join(work, 'final')}"]\nfor line from source "lines"\n\t$ printf %s $line`, 'a');
  run('for line from ./tail "lines"\n\t$ printf %s $line\n\tbreak\n$ printf X', 'aX');
  run('for line from ./final "lines"\n\tfor inner from ./lf "lines"\n\t\t$ printf %s%s $line $inner\n\t\tbreak\n$ printf X', 'aX');
  run('for line from ./final "lines"\n\twith\n\t\tdefer $ printf D\n\t\t$ printf %s $line\n\t\tcontinue\n$ printf X', 'aDX');
  run('helper[] =\n\t$ cat\n\treturn 0\nfor line from ./final "lines"\n\thelper[]\n\t$ printf %s $line\n$ cat', 'aborrowed');
  run('helper[] =\n\t$ cat\n\treturn 0\ncall = helper\nfor line from ./final "lines"\n\tunused := call[]\n\t$ printf %s $line\n$ cat', 'aborrowed');
  run('for line from ./final "lines"\n\t$ cat < ./cr\n\t$ printf %s $line\n$ cat', 'a\raborrowed');
  run('with cwd=./sub\n\tfor line from ./sub/items "lines"\n\t\t$ test -f items\n\t\t$ printf %s $line', 'scoped');
  run('for line from ./final "lines"\n\twith\n\t\tdefer $ printf D\n\t\t$ sh -c "sleep 0.01; printf J" &\n\t\tbreak\n$ printf X', 'JDX');
  run('probe[] =\n\tfor line from ./final "lines"\n\t\twith\n\t\t\tdefer $ printf D\n\t\t\treturn 7\n\t$ printf forbidden\nresult := probe[]\n$ printf %sX $result', 'D7X');
  run('for line from ./final "lines"\n\twith\n\t\tdefer $ printf D\n\t\texit 23\n$ printf forbidden', 'D', 23);
  run('cleanup[] =\n\tfor line from ./final "lines"\n\t\t$ printf %s $line\n\t\tbreak\ndefer cleanup[]\n$ printf X', 'Xa');
  run('for line from ./embedded "lines"\n\t$ printf %s $line', '', 1, 'EXPR_INVALID');
  run('for line from ./invalid "lines"\n\t$ printf forbidden', '', 1, 'KASH_FRAME_ENCODING');
  run('for line from ./max "lines"\n\t$ printf %s $count[line]', '65536');
  run('for line from ./maxlf "lines"\n\t$ printf %s $count[line]', '65535');
  run('for line from ./boundary "lines"\n\t$ echo $count[line]', '255\n256\n257\n');
  run('for line from ./excess "lines"\n\t$ printf forbidden', '', 1, 'KASH_RECORD_LIMIT');
  run('for line from ./excesslf "lines"\n\t$ printf forbidden', '', 1, 'KASH_RECORD_LIMIT');
  run('for line from [] "lines"\n\t$ printf forbidden', '', 1, 'EXPR_INVALID');
  run('for line from "" "lines"\n\t$ printf forbidden', '', 1, 'EXPR_INVALID');
  run('for line from ./absent "lines"\n\t$ printf forbidden', '', 1, 'FS_ERR');
  run('for line from ./sub "lines"\n\t$ printf forbidden', '', 1, 'FS_ERR');
  run('for line from ./final "lines"\n\t$ printf forbidden', '', 1, 'CAP_DENIED', ['--no-default-grants', '--allow-run']);
  run('for line from ./absent "lines"\n\t$ printf forbidden\n\tdefer $ printf forbidden', '', 0, undefined, ['-n']);
  run('for line from ./many "lines"\n\twith\n\t\tdefer nop[nil]\n\t\tcontinue\n$ printf X', 'X');
  run('defer $ printf D\nfor line from ./deadline "lines"\n\tcontinue', 'D', 1, 'RECIPE_TIMEOUT', ['--timeout', '500']);
  run('probe[] =\n\tfor line from ./invalid "lines"\n\t\t$ printf forbidden\nresult := $?(probe[])\nif result.state != "failed"\n\tfail!["expected a failed record reader"]\nfor line from ./final "lines"\n\t$ printf %s $line', 'a');
  writeFileSync(join(work, 'replace'), 'old1\nold2\n'); writeFileSync(join(work, 'replacement'), 'new\n');
  run('for line from ./replace "lines"\n\tif line == "old1"\n\t\t$ mv ./replacement ./replace\n\t$ printf "%s;" $line', 'old1;old2;');
  writeFileSync(join(work, 'mutating'), 'first\nold!!\n');
  run(`for line from ./mutating "lines"\n\tif line == "first"\n\t\t$ sh -c 'printf "first\\nnew!!\\n" > mutating'\n\t$ echo $line`, 'first\nnew!!\n');
  const formatted = spawnSync(runner[0], [...runner.slice(1), 'do', 'fmt', '-l', 'kash', '-c', 'for line from ./final "lines"\n\t$ printf %s $line'], { encoding: 'utf8', timeout: 6000 });
  assert.equal(formatted.status, 0, formatted.stderr); run(formatted.stdout, 'a');
  const ast = spawnSync(runner[0], [...runner.slice(1), 'do', 'parse', '--json', '-l', 'kash', '-c', formatted.stdout], { encoding: 'utf8', timeout: 6000 });
  assert.equal(ast.status, 0, ast.stderr);
  const records = JSON.parse(ast.stdout).ast.items[0].expression;
  assert.equal(records.kind, 'kash-records'); assert.equal(records.frame, '"lines"'); checks++;
}
console.log(`${checks} native/Node regular-file record checks passed`);
JS
test-ok "native/Node framing, limits, lexical scope, source identity and lifecycle"
test-end
