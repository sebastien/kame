#!/usr/bin/env bash
# Spec: docs/spec/017-kash.md — scalar expression words and retained fragments
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T017-21 mixed Kash expression words"
test-step "build native and WASM artifacts"
cli_build
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}

for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work/build/debug dir" "$work/out" "$work/repos/alpha" "$work/repos/beta repo"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_wrapper"); fi
	check() {
		local expected="$1"; shift
		if "${runner[@]}" do run -C "$work" --allow-run --allow-read --allow-write --lang kash -c "$1" >"$work/stdout" 2>"$work/stderr" && [ "$(cat "$work/stdout")" = "$expected" ]; then
			test-ok "$backend scalar word"
		else
			test-fail "$backend scalar word"
			cat "$work/stdout" "$work/stderr"
		fi
	}
	test-step "$backend composition, quoting and standalone list splicing"
	check '<--config-path=a b.json><name=a b><a b.json>' $'name = "a b"\n$ printf "<%s>" --config-path=${name}.json name=${name} ${name}.json'
	check '<prefix-a b-3-true-suffix><{a b}>' $'name = "a b"\n$ printf "<%s>" prefix-${name}-$nop[3]-$nop[true]-suffix {${name}}'
	check '<--config-path=(missing)><(literal)><[x]>' '$ printf "<%s>" "--config-path=(missing)" \(literal\) "[x]"'
	check '<><two words><tail>' $'modules = ["", "two words"]\n$ printf "<%s>" $modules tail'
	check '<value><captured><empty->' $'head = "printf"\n$ ${head}$nop[""] "<%s>" ${"value" |> str} $str[$(printf captured)] empty-$nop[""]'
	check '<quoted suffix>' '$ printf "<%s>" $nop["quoted"]" suffix"'
	check '<one two/docs><prefix-ONE TWO-suffix>' $'REPOS = "one two"\ndirs[repo] = str[repo "/docs"]\n$ printf "<%s>" ${dirs[REPOS]} "prefix-${uppercase[REPOS]}-suffix"'
	check '<Repos ./repos/alpha ./repos/beta repo><./repos/alpha><./repos/beta repo>' $'REPOS = ./repos/*\n$ printf "<%s>" "Repos ${dirs[REPOS]}" ${dirs[REPOS]}'
	check '<Value a 2 true {key = "text"}><empty=><record={key = 1}><callable=<callable>>' '$ printf "<%s>" "Value ${["a", [2, true], {key = "text"}]}" empty=${[]} "record=${{key = 1}}" "callable=${([x] => x)}"'
	check '<$(touch forbidden) | ; > ${}>' $'data = """$(touch forbidden) | ; > ${}"""\n$ printf "<%s>" $nop[data]'
	check '<a><><z>' $'b = nil\n$ printf "<%s>" a "$b" z'
	check '<a><z><x-><-y>' $'b = nil\n$ printf "<%s>" a $b $nop[nil] z x-$nop[nil] "-$b"y'

	test-step "$backend scalar setup and redirection destinations"
	check 'release-debug' $'variant = "debug"\n$ MODE=release-${variant} printenv MODE'
	check 'cwd' $'variant = "debug dir"\n$ cwd=./build/${variant} timeout=${1 + 0.5} printf cwd'
	check 'artifact' $'name = "a b"\n$ printf artifact > ./out/${name}.txt\n$ cat < ${str["./out/" name]}.txt'
	check 'typed' $'settings = {MODE="typed"}\n$ env=$settings printenv MODE'
	check '' $'if nop[false]\n  $ printf forbidden-${missing}'

	test-step "$backend invalid scalars fail before launch or truncation"
	for operand in 'prefix-$nop[[1]]' 'prefix-$nop[{secret="never-print-this"}]' 'prefix-$nop[([x] => x)]'; do
		for destination in argument head redirect cwd timeout environment; do
			printf unchanged >"$work/protected"
			case "$destination" in
				argument) source="$ printf forbidden $operand > ./protected"; guidance=argument ;;
				head) source="$ prefix-$operand > ./protected"; guidance='command head' ;;
				redirect) source="$ printf forbidden > $operand"; guidance=redirection ;;
				cwd) source="$ cwd=$operand printf forbidden > ./protected"; guidance='setup cwd:' ;;
				timeout) source="$ timeout=$operand printf forbidden > ./protected"; guidance='setup timeout:' ;;
				environment) source="$ MODE=$operand printf forbidden > ./protected"; guidance='setup MODE:' ;;
			esac
			status=0
			"${runner[@]}" do run --json -C "$work" --allow-run --allow-write --lang kash -c "$source" >"$work/error.jsonl" 2>"$work/stderr" || status=$?
			if [ "$status" = 1 ] && grep -q EXPR_INVALID "$work/error.jsonl" && grep -q "$guidance" "$work/error.jsonl" && ! grep -q 'process-started' "$work/error.jsonl" && [ "$(cat "$work/protected")" = unchanged ]; then
				test-ok "$backend rejects $destination scalar before launch"
			else
				test-fail "$backend scalar rejection ($destination/$status)"
				cat "$work/error.jsonl" "$work/stderr"
			fi
		done
	done
	if [ ! -e "$work/forbidden" ]; then test-ok "$backend result bytes remain inert"; else test-fail "$backend result bytes executed"; fi

	test-step "$backend format preserves words and expression boundaries"
	printf '%s\n' 'name = "a b"' '$ printf "<%s>" --config=${name}.json ${name}" suffix" "literal(parentheses)" ${"a" |> str} "list=${[1, 2]}" list=${[1, 2]}' >"$work/source.kash"
	"${runner[@]}" do fmt --lang kash "$work/source.kash" >"$work/formatted.kash"
	"${runner[@]}" do fmt --lang kash "$work/formatted.kash" >"$work/again.kash"
	"${runner[@]}" do run --allow-run "$work/source.kash" >"$work/before"
	"${runner[@]}" do run --allow-run "$work/formatted.kash" >"$work/after"
	if cmp -s "$work/formatted.kash" "$work/again.kash" && cmp -s "$work/before" "$work/after"; then test-ok "$backend mixed word format round trip"; else test-fail "$backend mixed word format changed behavior"; fi
done
test-end
