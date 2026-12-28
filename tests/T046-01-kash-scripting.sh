#!/usr/bin/env bash
# Spec: docs/spec/046-kash-scripting-and-publication.md
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T046-01 Kash scripting and publication"
cli_build
wasm_runner=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
if [ -z "${KAME_WASM:-}${KAME_TEST_WASM_WRAPPER:-}" ]; then
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_runner"); fi
	invoke() { timeout -k 2 30 "${runner[@]}" do run -C "$work" --allow-run --allow-read --allow-write "$@"; }
	check() {
		local expected="$1" source="$2" status=0
		invoke -l kash -c "$source" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 0 ] && [ "$(cat "$work/out")" = "$expected" ]; then test-ok "$backend scripting result"; else
			test-fail "$backend scripting result ($status)"
			cat "$work/out" "$work/err"
		fi
	}
	reject() {
		local code="$1" source="$2" status=0
		invoke -l kash -c "$source" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && grep -q "$code" "$work/err"; then test-ok "$backend rejects $code"; else
			test-fail "$backend expected $code ($status)"
			cat "$work/err"
		fi
	}
	test-step "$backend typed iteration, fresh scopes and ordered effects"
	check '<one><two>' $'for item in ["one", "two"]\n\t$ printf "<%s>" $item'
	check 'listab' $'for item in ([ignored] => ["a", "b"])[out!["list"]]\n\t$ printf "%s" $item'
	check 'condition' $'while ([ignored] => false)[out!["condition"]]\n\tnop[]'
	check 'outera1a2b1b2outer' $'item := "outer"\n$ printf "%s" $item\nfor item in ["a", "b"]\n\tvalue := $(printf "%s" $item)\n\tfor n in [1, 2]\n\t\t$ printf "%s%s" $value $n\n$ printf "%s" $item'
	check 'abBA' $'for item in ["a", "b"]\n\t$ printf "%s" $item\n\tdefer $ printf "%s" $uppercase[item]'
	check 'abBA' $'for item in ["a", "b"]\n\t$ printf "%s" $item\n\tdefer out![uppercase[item]]'
	check 'done' $'for item in []\n\t$ missing-executable\nwhile false\n\t$ missing-executable\n$ printf done'
	check 'localalocalb' $'for item in ["a", "b"]\n\tvalue := ([ignored] => item)[out!["local"]]\n\t$ printf "%s" $value $(printf "")'
	check 'ab' $'script[items...] =\n\tfor item in items\n\t\t$ printf "%s" $item\nscript["a" "b"]'
	check 'aa' $'for callback in [([x] => x), ([x] => x)]\n\t$ printf "%s" $callback["a"]\n\tnop[([x] => x)]\n\tif eq?[callback["b"] "b"]\n\t\tnop[]'
	reject EXPR_INVALID $'for item in "text"\n\t$ printf wrong'
	reject EXPR_INVALID $'for item in ([x] => x)\n\tnop[]'
	reject REF_MISSING $'for item in [1]\n\tnop[item]\n$ printf "%s" $item'
	reject RECIPE_FAIL $'for item in [1, 2]\n\t$ printf "%s" $item\n\t$ false'
	if [ "$(cat "$work/out")" = 1 ]; then test-ok "$backend loop is fail-fast"; else test-fail "$backend continued after failure"; fi
	cat >"$work/probe" <<'SH'
#!/bin/sh
printf x >> probes
test ! -e finished
SH
	chmod +x "$work/probe"
	check 'body' $'while $?(./probe).ok\n\t$ printf body\n\t$ touch finished'
	if [ "$(cat "$work/probes")" = xx ]; then test-ok "$backend while launches a fresh condition"; else test-fail "$backend reused a condition"; fi
	rm "$work/finished" "$work/probes"
	check 'body' $'probe[] =\n\treturn $?(./probe ?)\nwhile probe[].status == 0\n\t$ printf body\n\t$ touch finished'
	test-step "$backend pure option parsing and Unicode token boundaries"
	check 'a b|c|main.css|print.css' $'schema := {fonts = {names = ["-f", "--fonts"], arity = "many", repeat = "append"}, css = {names = ["-c", "--css"], arity = "many", repeat = "append"}}\nparsed := parse-args[schema ["-f", "a b", "--css", "main.css", "--fonts", "c", "--css", "print.css"]]\n$ printf "%s" $join["|" concat[parsed.options.fonts parsed.options.css]]'
	check 'New,New Font-alt éFont Font² FontⅣ /New/ $1' $'$ printf "%s" $sub-token["Font" "New" "Font,Font Font-alt éFont Font² FontⅣ /Font/ $1"]'
	reject ARGS_INVALID 'parse-args[{x = {names = ["-x"], arity = "one", repeat = "reject"}} ["-x", "--private-sentinel"]]'
	if ! grep -q private-sentinel "$work/err"; then test-ok "$backend parser diagnostic redacts values"; else test-fail "$backend parser leaked argv"; fi
	for source in $'for in []\n\t$ true' $'for x in []\n\tx :=' $'for x of []\n\t$ true' $'while true; false\n\t$ true' $'while $?(true).\n\t$ true' $'for x in []\n$ true'; do reject PARSE_ERR "$source"; done
	test-step "$backend loops retain timeout and dry-run boundaries"
	status=0
	invoke --timeout 50 -l kash -c $'while true\n\tnop[]' >"$work/out" 2>"$work/err" || status=$?
	if [ "$status" = 1 ] && grep -q RECIPE_TIMEOUT "$work/err"; then test-ok "$backend pure while yields for timeout"; else test-fail "$backend pure while timeout"; fi
	invoke -n -l kash -c $'while $?(touch forbidden).ok\n\t$ touch forbidden\nfor x in $(touch forbidden)\n\t$ touch forbidden' >"$work/out" 2>"$work/err"
	if [ ! -e "$work/forbidden" ]; then test-ok "$backend dry-run does not probe loops"; else test-fail "$backend dry-run ran effects"; fi
	test-step "$backend no-clobber publication"
	printf complete >"$work/staged"
	check 'complete' $'publish![./staged ./published]\n$ cat < ./published'
	if [ ! -e "$work/staged" ]; then test-ok "$backend staging consumed"; else test-fail "$backend staging remains"; fi
	printf other >"$work/staged"
	reject FS_EXISTS 'publish![./staged ./published]'
	if [ "$(cat "$work/published")" = complete ] && [ "$(cat "$work/staged")" = other ]; then test-ok "$backend collision preserves both files"; else test-fail "$backend clobbered a file"; fi
	ln -s missing "$work/dangling"
	reject FS_EXISTS 'publish![./staged ./dangling]'
	ln -s staged "$work/staged-link"
	reject FS_ERR 'publish![./staged-link ./unexpected]'
	mkdir "$work/existing-directory"
	reject FS_EXISTS 'publish![./staged ./existing-directory]'
	reject FS_UNSUPPORTED 'publish![resource["mem://workspace/staged"] ./unexpected]'
	invoke -n -l kash -c 'publish![./staged ./dry-published]' >"$work/out" 2>"$work/err"
	if [ -f "$work/staged" ] && [ ! -e "$work/dry-published" ]; then test-ok "$backend dry-run does not publish"; else test-fail "$backend dry-run publication"; fi
	if [ -d /dev/shm ] && [ -w /dev/shm ] && [ "$(stat -c %d "$work")" != "$(stat -c %d /dev/shm)" ]; then
		cross=$(mktemp /dev/shm/kame-publication.XXXXXX)
		printf cross >"$cross"
		reject FS_UNSUPPORTED "publish![\"$cross\" ./cross-published]"
		if [ -f "$cross" ] && [ ! -e "$work/cross-published" ]; then test-ok "$backend cross-filesystem failure preserves staging"; else test-fail "$backend cross-filesystem publication"; fi
		rm "$cross"
	fi
	status=0
	"${runner[@]}" do run -C "$work" --allow-read="$work/staged" --allow-write="$work/published" -l kash -c 'publish![./staged ./denied]' >"$work/out" 2>"$work/err" || status=$?
	if [ "$status" = 1 ] && grep -q CAP_DENIED "$work/err" && [ -f "$work/staged" ] && [ ! -e "$work/denied" ]; then test-ok "$backend publication grants checked before mutation"; else test-fail "$backend publication authority"; fi
	if [ "$(id -u)" != 0 ]; then
		mkdir "$work/private"
		printf complete >"$work/private/staged"
		chmod 500 "$work/private"
		status=0
		invoke --json -l kash -c 'publish![./private/staged ./partial]' >"$work/partial.json" 2>"$work/err" || status=$?
		chmod 700 "$work/private"
		if [ "$status" = 1 ] && [ "$(cat "$work/partial")" = complete ] && [ -f "$work/private/staged" ] && jq -es 'any(.[]; .diagnostic.code == "FS_PUBLISHED" and .diagnostic.cause.published == true and .diagnostic.cause.stagedRemoved == false)' "$work/partial.json" >/dev/null; then test-ok "$backend post-publication failure preserves commit outcome"; else
			test-fail "$backend partial publication reporting"
			cat "$work/partial.json" "$work/err"
		fi
	fi
	test-step "$backend synchronized competing publishers"
	for n in 1 2; do
		printf 'writer-%s' "$n" >"$work/stage-$n"
		mkfifo "$work/ready-$n" "$work/gate-$n"
		invoke -l kash -c "$ sh -c \"printf ready > ready-$n; cat < gate-$n\"; publish![./stage-$n ./winner]" >"$work/race-$n.out" 2>"$work/race-$n.err" &
		if [ "$n" = 1 ]; then pid1=$!; else pid2=$!; fi
	done
	timeout 30 cat "$work/ready-1" >/dev/null
	timeout 30 cat "$work/ready-2" >/dev/null
	printf go >"$work/gate-1" &
	gate1=$!
	printf go >"$work/gate-2" &
	gate2=$!
	status1=0
	status2=0
	wait "$pid1" || status1=$?
	wait "$pid2" || status2=$?
	wait "$gate1" "$gate2"
	if { [ "$status1:$status2" = 0:1 ] || [ "$status1:$status2" = 1:0 ]; } && grep -q FS_EXISTS "$work"/race-*.err && { [ "$(cat "$work/winner")" = writer-1 ] || [ "$(cat "$work/winner")" = writer-2 ]; }; then test-ok "$backend exactly one publisher wins"; else
		test-fail "$backend publication race"
		cat "$work"/race-*.err
	fi
	test-step "$backend loop syntax round trips"
	printf '%s\n' 'for item in [1, 2]' '  while false' '    $ printf "%s" $item' >"$work/source.kash"
	"${runner[@]}" do parse -l kash "$work/source.kash" >"$work/ast"
	"${runner[@]}" do fmt -l kash "$work/source.kash" >"$work/formatted"
	"${runner[@]}" do fmt -l kash "$work/formatted" >"$work/again"
	if cmp -s "$work/formatted" "$work/again" && grep -q kash-for "$work/ast" && grep -q kash-while "$work/ast"; then test-ok "$backend loop AST and formatter"; else test-fail "$backend loop round trip"; fi
	cat >"$work/Makefile.km" <<'KAME'
default :
	for item in ["first", "second"]
		if true
			written := write![joinpath["." item] item]
			nop[written]
KAME
	invoke "$work/Makefile.km" default >"$work/out" 2>"$work/err"
	if [ "$(cat "$work/first")" = first ] && [ "$(cat "$work/second")" = second ]; then test-ok "$backend loop recipe retains deferred writes"; else test-fail "$backend loop recipe lost effects"; fi
done
test-end
