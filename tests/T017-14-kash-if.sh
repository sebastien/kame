#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T017-14 Kash conditional blocks"
test-step "build artifacts"
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
cli_build
work="$TMPDIR/control"
mkdir -p "$work"
printf 'noop :\n\t$ true\n' >"$work/policy.km"
for backend in native wasm; do
	if [ "$backend" = native ]; then command=("$CLI_BIN"); else command=(node "$wasm_wrapper"); fi
	check() {
		local expected="$1" source="$2"; shift 2
		local status=0
		"${command[@]}" do run -C "$work" "$@" -l kash -c "$source" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 0 ] && [ "$(cat "$work/out")" = "$expected" ]; then test-ok "$backend conditional"; else test-fail "$backend conditional (status $status)"; cat "$work/err"; fi
	}
	reject() {
		local code="$1" source="$2"
		local status=0
		"${command[@]}" do run -C "$work" -l kash -c "$source" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && grep -q "$code" "$work/err"; then test-ok "$backend preserves $code"; else test-fail "$backend rejected conditional incorrectly"; cat "$work/err"; fi
	}
	test-step "$backend selects commands and Kame truth once"
	check yes $'if true\n\t$ printf yes\nelse\n\t$ printf no'
	check elif $'if false\n\t$ printf no\nelif nop[true]\n\t$ printf elif\nelse\n\t$ printf no'
	check empty $'if nop[""]\n\t$ printf empty\nelse\n\t$ printf no'
	check zero $'if nop[0]\n\t$ printf zero'
	check else $'if nop[nil]\n\t$ printf no\nelif nop[false]\n\t$ printf no\nelse\n\t$ printf else'
	check after $'if $?(false | cat).ok\n\t$ printf no\n$ printf after'
	check nested $'if nop[true]\n  if false\n    $ printf no\n  else\n    $ printf nested\nelse\n  $ printf no'
	check 'liveyes' $'outcome := $?(/bin/sh -c "printf live; printf warning >&2; exit 0")\nif outcome.ok\n\t$ printf "%s" $outcome.value yes'
	if [ "$(cat "$work/err")" = warning ]; then test-ok "$backend forwards condition stderr"; else test-fail "$backend condition stderr"; fi
	test-step "$backend branch definitions are lazy, lexical and forward-visible"
	check innerouter $'name = "outer"\nif true\n\tunused = $(touch forbidden)\n\t$ printf "%s" $name\n\tname = "inner"\n$ printf "%s" $name'
	check ab $'if true\n\tf[x] = $(printf "%s" $x)\n\t$ printf "%s" $f["a"] $f["b"]'
	check outerinner $'if true\n\tparent = "outer"\n\tif true\n\t\tchild = "inner"\n\t\t$ printf "%s" $parent $child'
	check fallback $'if true\n\tbroken = missing\n\tvalue := broken ?? "fallback"\n\t$ printf "%s" $value'
	check '' $'if false\n\t$ printf $(touch forbidden)\n\tbad = first[1]'
	check 'firstsecond' $'if true\n\t$ printf first\n\t$ printf "%s" $(printf second)'
	check 'conditionbody' $'if nop[out!["condition"] true]\n\t$ printf "%s" $(printf body)'
	check 'localvalueaftervalue' $'if true\n\tname := nop[out!["local"] "value"]\n\t$ printf "%s" $name $(printf after)\n\t$ printf "%s" $name'
	check 'valueafterfunction' $'if true\n\tf[x] = nop[out!["function"] x]\n\t$ printf "%s" $f["value"] $(printf after)'
	check done $'if $?(/bin/sh -c "printf x >> attempts").ok\n\t$ printf "%s" $(printf done)'
	if [ "$(cat "$work/attempts")" = x ] && [ ! -e "$work/forbidden" ]; then test-ok "$backend conditions do not replay and unused work stays lazy"; else test-fail "$backend condition replay or branch effects"; fi
	rm "$work/attempts"
	test-step "$backend preserves execution and lexical failures"
	reject REF_MISSING $'if true\n\tlocal = "private"\n$ printf "%s" $local'
	reject DEP_CYCLE $'if true\n\tlocal = local\n\t$ printf "%s" $local'
	check TOOL_MISSING $'r := $?(kame-missing-condition-command)\nif r.ok\n\t$ printf forbidden\nelse\n\t$ printf %s $r.error.code'
	check RECIPE_TIMEOUT $'r := $?(timeout=0.05 sleep 30)\nif r.ok\n\t$ printf forbidden\nelse\n\t$ printf %s $r.error.code'
	check '' $'if nop[false]\n\t$ printf no' --allow-run=/bin/printf
	status=0
	"${command[@]}" do run --allow-run=/bin/printf -l kash -c $'if $?(true).ok\n\t$ printf no\nelse\n\t$ printf forbidden' >"$work/out" 2>"$work/err" || status=$?
	if [ "$status" = 1 ] && grep -q CAP_DENIED "$work/err" && [ ! -s "$work/out" ]; then test-ok "$backend denied condition cannot select else"; else test-fail "$backend condition broadened grants"; fi
	check '' $'if true\n\t$ printf changed > protected\nelse\n\t$ printf changed > protected' -n "$work/policy.km" noop
	if [ ! -e "$work/protected" ]; then test-ok "$backend dry-run suppresses branch effects"; else test-fail "$backend dry-run materialized a branch"; fi
	test-step "$backend rejects malformed indentation and headers"
	for text in $'if true\n$ printf no' $'else\n\t$ printf no' $'if true; $ printf no\n\t$ printf no' $'if [true, , false]\n\t$ printf no' $'if\n\t$ printf no' $'if true ? false\n\t$ printf no' $'if true\n \t$ printf no' $'if true\n  $ printf no\n   $ printf no' $'if true\n\t$ printf no\nelse\n\t$ printf no\nelif true\n\t$ printf no'; do reject PARSE_ERR "$text"; done
	test-step "$backend JSON retains only selected effects"
	"${command[@]}" do run --json -l kash -c $'if false\n\t$ printf forbidden\nelif nop[true]\n\tlocal := out!["selected"]\n\t$ printf "%s" $str[local]\nelse\n\t$ printf forbidden' >"$work/$backend.jsonl" 2>"$work/err"
	if [ ! -s "$work/err" ] && jq -e -s 'all(.schema == 1 and .type != "diagnostic")' "$work/$backend.jsonl" >/dev/null && ! grep -q forbidden "$work/$backend.jsonl"; then test-ok "$backend selected JSON effects"; else test-fail "$backend conditional JSON"; fi
done
test-step "portable conditional events"
for backend in native wasm; do jq -cS 'del(.node,.request,.generation,.attempt,.runtimeMS,.elapsedMS)' "$work/$backend.jsonl" >"$work/$backend.norm"; done
if cmp -s "$work/native.norm" "$work/wasm.norm"; then test-ok "conditional event parity"; else test-fail "conditional events differ"; diff -u "$work/native.norm" "$work/wasm.norm" || true; fi
test-step "conditional AST and canonical formatting parity"
printf '%s\n' 'if nop[true]' '  f[x] = x' '  if false' '    $ printf no' '  else' '    $ printf "%s" $f["yes"]' >"$work/source.kash"
for operation in parse fmt; do
	"$CLI_BIN" do "$operation" -l kash "$work/source.kash" >"$work/native"
	node "$wasm_wrapper" do "$operation" -l kash "$work/source.kash" >"$work/wasm"
	if cmp -s "$work/native" "$work/wasm"; then test-ok "$operation parity"; else test-fail "$operation parity"; fi
done
"$CLI_BIN" do fmt -l kash "$work/native" >"$work/again"
if cmp -s "$work/native" "$work/again"; then test-ok "conditional formatting is idempotent"; else test-fail "formatting changed block structure"; fi
test-end
