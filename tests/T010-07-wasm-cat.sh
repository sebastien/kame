#!/usr/bin/env bash
# Spec: docs/spec/010-wasm.md — JavaScript CLI wrapper
# Spec: docs/spec/009-cli.md — Cat and primary invocation
# Spec: docs/spec/013-tests.md — T010-07-wasm-cat
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T010-07 wasm cat and primary materialization"
cd "$CLI_ROOT"

if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
cli_build

project="$TMPDIR/wasm-cat"
mkdir -p "$project/out"
cat >"$project/Makefile.km" <<'EOF'
GREETING = "hello"
SHELLVAL = {status=0, stdout="hi", stderr="", signal=0, effectiveStatus=0, effectiveSignal=0}
FORBIDDEN = sh!["touch side-effect"]
./out/greeting.txt :
	$ printf hello > $outputs[0]
run :
	$ true
EOF
printf 'plain bytes' >"$project/plain.txt"

wasm() {
	set +e
	(cd "$project" && node "$wasm_wrapper" "$@") >"$project/out.txt" 2>"$project/err.txt"
	status=$?
	set -e
}

test-step "do cat prints definition values and file artifacts"
wasm do cat GREETING
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = 'hello' ] && [ ! -s "$project/err.txt" ]; then
	test-ok "cat definition value"
else
	test-fail "cat GREETING: status=$status out=$(cat "$project/out.txt")"
fi
rm -f "$project/out/greeting.txt"
wasm do cat ./out/greeting.txt
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = "hello" ] && [ "$(cat "$project/out/greeting.txt")" = "hello" ]; then
	test-ok "cat materializes and prints exact file bytes"
else
	test-fail "cat file: status=$status out=$(cat "$project/out.txt")"
fi
wasm do cat ./plain.txt
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = "plain bytes" ]; then
	test-ok "cat prints an existing file with no rule"
else
	test-fail "cat plain file: status=$status out=$(cat "$project/out.txt")"
fi
wasm do cat run
if [ "$status" = 1 ] && grep -q 'NO_ARTIFACT' "$project/err.txt"; then
	test-ok "cat reports NO_ARTIFACT for a task"
else
	test-fail "cat task: status=$status err=$(cat "$project/err.txt")"
fi
wasm do cat A B
if [ "$status" = 2 ] && grep -q 'OPT_VALUE_INVALID' "$project/err.txt"; then
	test-ok "cat rejects more than one target with status 2"
else
	test-fail "cat arity: status=$status"
fi

test-step "cat rejects reactive effects and prints a result record as JSON"
wasm do cat FORBIDDEN
if [ "$status" = 1 ] && grep -q PHASE_INVALID "$project/err.txt" && [ ! -e "$project/side-effect" ]; then
	test-ok "cat refuses reactive shell execution"
else
	test-fail "cat allowed a reactive shell effect"
fi
(cd "$project" && "$CLI_BIN" do cat SHELLVAL) >"$project/native.shell" 2>/dev/null
wasm do cat SHELLVAL
if [ "$status" = 0 ] && cmp -s "$project/out.txt" "$project/native.shell"; then
	test-ok "cat shell definition matches native status record"
else
	test-fail "cat shell: wasm=$(cat "$project/out.txt") native=$(cat "$project/native.shell")"
fi
if [ "$status" = 0 ] && python3 -c 'import json,sys; assert json.load(open(sys.argv[1])) == {"status":0,"stdout":"hi","stderr":"","signal":0,"effectiveStatus":0,"effectiveSignal":0}' "$project/out.txt"; then
	test-ok "cat shell definition is JSON"
else
	test-fail "cat shell JSON: $(cat "$project/out.txt")"
fi

test-step "primary invocation prints definition values and builds files quietly"
wasm GREETING
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = '"hello"' ]; then
	test-ok "primary invocation prints a definition value"
else
	test-fail "primary GREETING: status=$status out=$(cat "$project/out.txt")"
fi
rm -f "$project/out/greeting.txt"
wasm ./out/greeting.txt
if [ "$status" = 0 ] && [ ! -s "$project/out.txt" ] && [ "$(cat "$project/out/greeting.txt")" = "hello" ]; then
	test-ok "primary invocation builds a file without printing it"
else
	test-fail "primary file: status=$status out=$(cat "$project/out.txt")"
fi

test-step "source discovery honors -C and -c"
wasm do cat -C "$project" GREETING
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = 'hello' ]; then
	test-ok "cat resolves the source and target under -C"
else
	test-fail "cat -C: status=$status out=$(cat "$project/out.txt")"
fi
wasm do cat -c 'value = 7' value
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = '7' ]; then
	test-ok "cat uses an inline source"
else
	test-fail "cat -c: status=$status out=$(cat "$project/out.txt")"
fi
wasm do cat -c 'value = ["alpha", "beta"]' value
if [ "$status" = 0 ] && [ "$(cat "$project/out.txt")" = '["alpha","beta"]' ]; then
	test-ok "cat prints lists as JSON"
else
	test-fail "cat list: status=$status out=$(cat "$project/out.txt")"
fi

test-end
