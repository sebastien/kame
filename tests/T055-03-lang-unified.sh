#!/usr/bin/env bash
# Spec: docs/spec/055-unified-kame-kash-language.md — shared language conformance
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T055-03 unified source, values and target requests"
cli_require_tools
cli_build
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make -C "$CLI_ROOT" dist-wasm >/dev/null; fi
for backend in native wasm; do
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "${KAME_TEST_WASM_WRAPPER:-$CLI_ROOT/dist/kame.js}"); fi
	work="$TMPDIR/$backend"
	cp -r "$CLI_ROOT/tests/data/revision3" "$work"
	test-step "$backend application, lexical fields and adjacency"
	check() {
		local expected=$1
		shift
		if "${runner[@]}" do run -C "$work" "$@" >"$work/out" && cmp -s <(printf '%s' "$expected") "$work/out"; then
			test-ok "$backend $expected"
		else
			test-fail "$backend unexpected result: $(cat "$work/out")"
		fi
	}
	check '["b", "a"]' -l expr -c 'map[["a", "b"] [1, 0]]'
	check '{root = 2, n = 3}' -c $'root = 2\nr = {root=outer.root,n=self.root + 1}' r
	check '<a b><><c>' -l kash -c $'argsList = ["a b", "", "c"]\n$ printf "<%s>" $argsList'
	for expr in 'f[x [y]]' 'f[x[y]]'; do
		printf '%s\n' "$expr" >"$work/input"
		"${runner[@]}" do fmt -l expr <"$work/input" | "${runner[@]}" do fmt -l expr >"$work/out"
		if cmp -s "$work/input" "$work/out"; then test-ok "$expr"; else test-fail "$expr changed"; fi
	done
	test-step "$backend rejection precedes effects"
	for src in $'f[x] = out!["bad"]\nf[1 x=2]' $'cmd = []\n$ $cmd printf bad' 'printf bad'; do
		status=0
		"${runner[@]}" do run -l kash -c "$src" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && [ ! -s "$work/out" ] && grep -Eq 'EXPR_INVALID|PARSE_ERR' "$work/err"; then
			test-ok "$backend rejected before dispatch"
		else
			test-fail "$backend unexpected dispatch: $src"
		fi
	done
	test-step "$backend SDK archive configuration and typed target identity"
	"${runner[@]}" do plan --json -C "$work" all >"$work/plan"
	if jq -e '[.producers[].arguments.format.data // empty] | sort == ["bz2","gz","xz"]' "$work/plan" >/dev/null; then
		test-ok "three archive formats"
	else
		test-fail "missing archive instances"
	fi
	"${runner[@]}" -C "$work" all >"$work/archive-output"
	if LC_ALL=C sort "$work/archive-output" | cmp -s - <(printf '%s\n' --threads=1 -9 -9 -9 -n bzip2 gzip kame-3.tar.bz2 kame-3.tar.gz kame-3.tar.xz xz); then
		test-ok "archive methods expand each compressor argument"
	else
		test-fail "unexpected archive arguments: $(cat "$work/archive-output")"
	fi
	mkdir -p "$work/src" "$work/tests"
	touch "$work/src/with spaces.sh" "$work/tests/a.test.sh"
	"${runner[@]}" -C "$work" -f sh.km --set 'SH_CHECK_OPTS=["-x", ""]' check >"$work/check-output"
	if cmp -s "$work/check-output" <(printf '<%s>\n' -x '' './src/with spaces.sh' ./tests/a.test.sh); then
		test-ok "SDK shell inventory, command prefix and option lists"
	else
		test-fail "unexpected check arguments: $(cat "$work/check-output")"
	fi
	cat >"$work/Kamefile" <<'KM'
cached emit[x y?=2] :
	$ printf "%s\n" $fmt[x] >> ./runs
single[x] :
all : emit[1] emit[y=2 x=1] emit["1"] map[single [42]]
KM
	if "${runner[@]}" do plan --json -C "$work" all >"$work/plan" && [ ! -e "$work/runs" ] && jq -e '
		[.producers[] | select(.arguments.y) | .arguments.x.kind] | sort == ["int","string"]
	' "$work/plan" >/dev/null && jq -e 'any(.producers[]; .arguments.x.data == 42)' "$work/plan" >/dev/null; then
		test-ok "planning coalesces equivalent requests without running recipes"
	else
		test-fail "typed request identity"
	fi
	for pass in 1 2; do
		if "${runner[@]}" -C "$work" all && LC_ALL=C sort "$work/runs" | cmp -s - <(printf '"1"\n1\n'); then test-ok "cached run $pass"; else test-fail "cached run $pass"; fi
	done
	test-step "$backend generated targets and per-site limits"
	cat >"$work/Kamefile" <<'KM'
make[] = generated[x] :
	$ printf "%s" $x
all : generated["ok"]
generate make[]
KM
	if "${runner[@]}" -C "$work" all >"$work/out" && [ "$(cat "$work/out")" = ok ]; then
		test-ok "generated constructors bind before dependency demand"
	else
		test-fail "generated constructor unavailable"
	fi
	{
		printf 'item = unused :\ngenerate [item'
		printf ', item%.0s' {1..4096}
		printf ']\n'
	} >"$work/Kamefile"
	if ! "${runner[@]}" do plan -C "$work" unused >"$work/out" 2>"$work/err" && grep -q EVAL_LIMIT "$work/err"; then
		test-ok "generation limit checked before batch registration"
	else
		test-fail "oversized batch escaped validation"
	fi
	{
		printf 'make[x] = ${x} :'
		printf ' ./input%.0s' {1..2049}
		printf '\nfor name in ["one", "two"]\n\tgenerate make[name]\n'
	} >"$work/Kamefile"
	if ! "${runner[@]}" do plan -C "$work" one >"$work/out" 2>"$work/err" && grep -q EVAL_LIMIT "$work/err"; then
		test-ok "input budget spans loop iterations"
	else
		test-fail "input budget reset between iterations"
	fi
done
test-end
