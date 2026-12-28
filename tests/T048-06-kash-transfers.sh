#!/usr/bin/env bash
# Spec: docs/spec/048-kash-practical-scripting.md — lexical loop transfers
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T048-06 Kash break and continue"
cli_build
wasm_runner=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work/a"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_runner"); fi
	invoke() { "${runner[@]}" do run -C "$work" --allow-run --allow-read --allow-write "$@"; }
	run_case() {
		local expected="$1" output="$2" text="$3" status=0
		invoke -l kash -c "$text" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = "$expected" ] && [ "$(cat "$work/out")" = "$output" ]; then test-ok "$backend transfer status $expected preserves target and ordering";
		else test-fail "$backend expected $expected ($status)"; cat "$work/out" "$work/err"; fi
	}
	reject() {
		local text="$1" status=0
		invoke -l kash -c "$text" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && grep -q PARSE_ERR "$work/err" && [ ! -s "$work/out" ]; then test-ok "$backend rejects invalid/nonlocal loop transfer before effects";
		else test-fail "$backend expected PARSE_ERR ($status)"; cat "$work/out" "$work/err"; fi
	}
	run_case 0 1X $'for item in [1, 2, 3]\n\t$ printf %s $item\n\tbreak\n\t$ printf forbidden\n$ printf X'
	run_case 0 123X $'for item in [1, 2, 3]\n\tlocal := item\n\t$ printf %s $local\n\tcontinue; $ printf forbidden\n$ printf X'
	run_case 0 13X $'for item in [1, 2, 3, 4]\n\tif item == 2\n\t\tcontinue\n\tif item == 4\n\t\tbreak\n\t$ printf %s $item\n$ printf X'
	run_case 0 1bX2bXD $'for item in [1, 2]\n\tfor inner in ["a", "b"]\n\t\tif inner == "a"\n\t\t\tcontinue\n\t\t$ printf %s%s $item $inner\n\t\tbreak\n\t$ printf X\n$ printf D'
	run_case 0 X $'while true\n\tbreak\n\t$ printf forbidden\n$ printf X'
	run_case 0 X $'$ touch ./ready\nwhile $?(test -e ./ready).ok\n\t$ rm ./ready\n\tcontinue\n\t$ printf forbidden\n$ printf X'
	run_case 0 B1D1B2D2X $'for item in [1, 2]\n\twith\n\t\tlocal := item\n\t\tdefer $ printf D%s $local\n\t\t$ printf B%s $local\n\t\tcontinue\n\t\t$ printf forbidden\n\t$ printf forbidden\n$ printf X'
	run_case 0 JDX $'for item in [1, 2]\n\twith\n\t\tdefer $ printf D\n\t\t$ sh -c "sleep 0.02; printf J" &\n\t\tbreak\n\t$ printf forbidden\n$ printf X'
	run_case 0 JDJDX $'for item in [1, 2]\n\twith\n\t\tdefer $ printf D\n\t\t$ sh -c "sleep 0.02; printf J" &\n\t\tcontinue\n\t$ printf forbidden\n$ printf X'
	run_case 0 B21X $'with\n\tfor item in [1, 2, 3]\n\t\tdefer $ printf %s $item\n\t\tif item == 2\n\t\t\tbreak\n\t$ printf B\n$ printf X'
	run_case 0 B321X $'with\n\tfor item in [1, 2, 3]\n\t\tdefer $ printf %s $item\n\t\tcontinue\n\t$ printf B\n$ printf X'
	run_case 0 X21 $'for item in [1, 2, 3]\n\tdefer $ printf %s $item\n\tif item == 2\n\t\tbreak\n$ printf X'
	run_case 0 JX $'job := $&(sh -c "sleep 0.02; printf J")\nfor item in [1]\n\tbreak\nresult := $?(wait $job)\nout![result.value]\n$ printf X'
	run_case 1 X $'for item in [1]\n\t$ false &\n\tbreak\n$ printf X'
	for transfer in break continue; do
		run_case 0 X "probe[] ="$'\n\tfor item in [1, 2]\n\t\twith\n\t\t\tdefer $ false\n\t\t\t'"$transfer"$'\n\t\t$ printf forbidden\n\t$ printf forbidden\nresult := $?(probe[])\nif result.state != "failed"\n\tfail!["expected transfer cleanup failure"]\n$ printf X'
		run_case 0 X "probe[] ="$'\n\tfor item in [1, 2]\n\t\twith\n\t\t\t$ false &\n\t\t\t'"$transfer"$'\n\t\t$ printf forbidden\n\t$ printf forbidden\nresult := $?(probe[])\nif result.state != "failed"\n\tfail!["expected transfer cleanup failure"]\n$ printf X'
	done
	run_case 0 12X $'for item in [1, 2]\n\thelper[] =\n\t\tfor inner in [1, 2]\n\t\t\tbreak\n\t\treturn 0\n\thelper[]\n\t$ printf %s $item\n$ printf X'
	run_case 0 B1D $'cleanup[] =\n\tfor item in [1, 2]\n\t\t$ printf %s $item\n\t\tbreak\nprobe[] =\n\tdefer $ printf D\n\tdefer cleanup[]\n\t$ printf B\n\treturn 0\nprobe[]'
	run_case 0 12X $'cleanup[] =\n\tfor item in [1, 2]\n\t\t$ printf %s $item\n\t\tcontinue\ncleanup[]\n$ printf X'
	run_case 0 breakX $'for item in [1]\n\t$ printf %s break\n\tbreak\n$ printf X'
	run_case 0 "$work/a"$'\n'"$work/a"$'\n'"$work" $'for item in [1, 2]\n\twith cwd=./a\n\t\t$ pwd\n\t\tcontinue\n$ pwd'
	for text in 'break' 'continue' $'if 1 == 2\n\tbreak' $'unused[] =\n\tcontinue' $'for item in [1]\n\tunused[] =\n\t\tbreak\n\t$ printf forbidden' $'with\n\tcontinue'; do reject "$text"; done
	for transfer in break continue; do
		for suffix in ' 2' ' label' ' ?' ' ?? 0' ' | cat' ' > ./executed' ' &'; do reject "$ printf forbidden"$'\nfor item in [1]\n\t'"$transfer$suffix"; done
		reject "for item in [1]"$'\n\tdefer '"$transfer"
		reject "runner[] ="$'\n\t'"$transfer"$'\nfor item in [1]\n\trunner[]'
	done
	status=0
	# Allow the Node runner to resolve and arm the defer before testing loop cancellation.
	invoke --timeout 500 -l kash -c $'defer $ printf D\nwhile true\n\tcontinue' >"$work/out" 2>"$work/err" || status=$?
	if [ "$status" = 1 ] && [ "$(cat "$work/out")" = D ] && grep -q RECIPE_TIMEOUT "$work/err"; then test-ok "$backend continue loop obeys deadlines and finalizes"; else test-fail "$backend continue deadline ($status)"; cat "$work/out" "$work/err"; fi
	"${runner[@]}" do run -C "$work" -l kash -c $'for item in [1]\n\tbreak' >"$work/out" 2>"$work/err"
	if [ ! -s "$work/out" ] && [ ! -s "$work/err" ]; then test-ok "$backend standalone transfer launches no command"; else test-fail "$backend standalone transfer"; cat "$work/err"; fi
	invoke -n -l kash -c $'for item in [1]\n\twith cwd=$read[./absent]\n\t\tdefer $ touch ./executed\n\t\tcontinue' >"$work/out" 2>"$work/err"
	if [ ! -s "$work/out" ] && [ ! -e "$work/executed" ]; then test-ok "$backend dry-run executes no transfer body/setup/cleanup"; else test-fail "$backend transfer dry-run effects"; fi
	printf 'for item in [1, 2]\n\twith\n\t\tif item == 1\n\t\t\tcontinue\n\t\t$ printf %%s $item\n\t\tbreak\n' >"$work/source.kash"
	"${runner[@]}" do fmt -l kash "$work/source.kash" >"$work/formatted.kash"
	invoke ./formatted.kash >"$work/out" 2>"$work/err"
	if [ "$(cat "$work/out")" = 2 ]; then test-ok "$backend transfer formatting roundtrip"; else test-fail "$backend transfer formatting"; fi
	"${runner[@]}" do parse --json -l kash "$work/source.kash" >"$work/ast"
	if grep -q '"kind":"kash-break"' "$work/ast" && grep -q '"kind":"kash-continue"' "$work/ast"; then test-ok "$backend AST preserves lexical transfers"; else test-fail "$backend transfer AST"; fi
done
test-end
