#!/usr/bin/env bash
# Spec: docs/spec/008-cache.md — cache locks between runners, on Node and native
# Spec: docs/spec/010-wasm.md — runners exclude each other
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T010-30 cache locks between runners"
cd "$CLI_ROOT"

test-step "build both runners"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then make dist-wasm >/dev/null; fi
cli_build
node_runner=(node "${KAME_TEST_WASM_WRAPPER:-$CLI_ROOT/dist/kame.js}")
native_runner=("$CLI_BIN")

# new_project NAME BODY...: a cached task that says when it runs.
new_project() {
	project="$TMPDIR/$1"
	mkdir -p "$project"
	{
		printf 'SHELL = "sh"\ncached memoized :\n\ttouch started\n'
		shift
		printf '\t%s\n' "$@"
	} >"$project/Makefile.km"
}

wait_started() {
	for _ in $(seq 1 500); do
		[ -e "$project/started" ] && return 0
		sleep 0.02
	done
	test-fail "the recipe never started: $(cat "$project"/*.err)"
}

for pair in "node node" "native node" "node native"; do
	read -r first second <<<"$pair"
	declare -n one="${first}_runner" two="${second}_runner"

	test-step "$first and $second: a cold task runs once"
	new_project "once-$first-$second" 'sleep 1' 'echo run >> runs.log' 'echo locked-output'
	"${one[@]}" -C "$project" memoized >"$project/one.out" 2>"$project/one.err" &
	owner=$!
	wait_started
	"${two[@]}" -C "$project" memoized >"$project/two.out" 2>"$project/two.err"
	wait "$owner"
	if [ "$(wc -l <"$project/runs.log")" -eq 1 ] && cmp -s "$project/one.out" "$project/two.out" && grep -q locked-output "$project/one.out"; then
		test-ok "$second waits for $first and replays its result"
	else
		test-fail "runs=$(wc -l <"$project/runs.log"); one=$(cat "$project/one.err"); two=$(cat "$project/two.err")"
	fi

	test-step "$first and $second: a killed owner blocks nobody"
	new_project "killed-$first-$second" 'if [ -e again ]; then echo done > result; else sleep 30; fi'
	"${one[@]}" -C "$project" memoized >"$project/one.out" 2>"$project/one.err" &
	owner=$!
	wait_started
	touch "$project/again"
	kill -TERM "$owner"
	status=0
	wait "$owner" || status=$?
	if [ "$status" -ne 0 ] && timeout 20 "${two[@]}" -C "$project" memoized >"$project/two.out" 2>"$project/two.err" && [ -e "$project/result" ]; then
		test-ok "$second runs after $first was stopped"
	else
		test-fail "owner status=$status; second=$(cat "$project/two.err")"
	fi

	test-step "$first and $second: an interrupted waiter leaves the owner undisturbed"
	new_project "waiter-$first-$second" 'sleep 2' 'echo run >> runs.log' 'echo waiter-output'
	"${one[@]}" -C "$project" memoized >"$project/one.out" 2>"$project/one.err" &
	owner=$!
	wait_started
	"${two[@]}" -C "$project" memoized >"$project/two.out" 2>"$project/two.err" &
	waiter=$!
	sleep 0.7
	kill -TERM "$waiter" 2>/dev/null || true
	status=0
	wait "$waiter" || status=$?
	if wait "$owner" && [ "$status" -ne 0 ] && [ "$(wc -l <"$project/runs.log")" -eq 1 ] && grep -q waiter-output "$project/one.out"; then
		test-ok "$first publishes although $second was stopped"
	else
		test-fail "waiter status=$status; owner=$(cat "$project/one.err"); waiter=$(cat "$project/two.err")"
	fi
	unset -n one two
done

test-end
