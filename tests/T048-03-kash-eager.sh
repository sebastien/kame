#!/usr/bin/env bash
# Spec: docs/spec/048-kash-practical-scripting.md — eager immutable bindings
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T048-03 Kash eager immutable bindings"
cli_build
wasm_runner=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_runner"); fi
	invoke() { "${runner[@]}" do run -C "$work" --allow-run --allow-read --allow-write "$@"; }
	reject() {
		local code="$1" status=0
		shift
		invoke "$@" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && grep -q "$code" "$work/err"; then test-ok "$backend rejects $code";
		else test-fail "$backend expected $code ($status)"; cat "$work/out" "$work/err"; fi
	}
	cat >"$work/eager.kash" <<'KASH'
unused = $(printf forbidden)
acquired := $(printf A)
ignored := out!["B"]
$ printf "%s%s" $acquired $acquired
probe[item] =
	value := $(printf %s $item)
	defer $ printf "%s" $value
	$ printf "%s" $value
probe["C"]
probe["D"]
for item in [1, 2]
	if item == item
		value := $(printf %s $item)
		$ printf "%s%s" $value $value
runner[] =
	value := $(printf E)
	$ printf %s $value
runner[]
callback := ([] => "F")
$ printf "%s" $callback[]
mixed := [([] => 42), out!["G"], $(printf H)]
$ printf "%s" $count[mixed]
KASH
	invoke ./eager.kash >"$work/out" 2>"$work/err"
	if [ "$(cat "$work/out")" = BAACCDD1122EFG3 ] && [ ! -s "$work/err" ]; then test-ok "$backend eager ordering, cleanup, fresh scopes and callables";
	else test-fail "$backend eager runtime"; cat "$work/out" "$work/err"; fi
	"${runner[@]}" do fmt -l kash "$work/eager.kash" >"$work/formatted.kash"
	invoke ./formatted.kash >"$work/formatted.out" 2>"$work/err"
	if cmp -s "$work/out" "$work/formatted.out"; then test-ok "$backend eager formatting roundtrip"; else test-fail "$backend eager formatting"; fi
	"${runner[@]}" do parse --json -l kash -c 'value := 42' >"$work/ast"
	if grep -q '"eager":true' "$work/ast" && grep -q '"kind":"kash-let"' "$work/ast"; then test-ok "$backend AST preserves eager declaration and statement"; else test-fail "$backend eager AST"; cat "$work/ast"; fi
	reject BINDING_UNINITIALIZED -l kash -c $'value = 42\nprobe[] =\n\tproxy = value\n\tuse := proxy ?? "fallback"\n\tvalue := 1\nprobe[]'
	reject BINDING_UNINITIALIZED -l kash -c $'$ printf %s $value\nvalue := 1'
	reject PARSE_ERR -l kash -c $'value := 1\nvalue = 2'
	reject DEF_INVALID --define value=override -l kash -c 'value := 1'
	reject DEF_INVALID --set value=2 -l kash -c 'value := 1'
	printf 'eager := $(touch ./executed)\n' >"$work/library.kash"
	printf 'include ./library.kash\n' >"$work/include.kash"
	reject DEF_INVALID ./include.kash
	invoke -n -l kash -c $'$ printf %s $value\nvalue := $(touch ./executed)\n$ printf %s $value' >"$work/out" 2>"$work/err"
	if [ ! -s "$work/out" ] && [ ! -e "$work/executed" ]; then test-ok "$backend dry-run skips eager effects and defers reads"; else test-fail "$backend eager dry-run effects"; fi
	KAME_value=override invoke -l kash -c 'value := 1; $ printf %s $value' >"$work/out" 2>"$work/err"
	if [ "$(cat "$work/out")" = 1 ]; then test-ok "$backend environment does not override eager values"; else test-fail "$backend eager environment override"; fi
done
test-end
