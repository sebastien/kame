#!/usr/bin/env bash
# Spec: docs/spec/006-runtime.md — Reading declared inputs, Inputs Changing During Production
set -euo pipefail
# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"

test-start "T006-12 rule bodies and their own inputs"
cli_require_tools
cli_build
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}

for backend in native wasm; do
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_wrapper"); fi
	project="$TMPDIR/$backend/project"
	mkdir -p "$project" "$TMPDIR/$backend/sibling"
	printf 'data\n' >"$TMPDIR/$backend/sibling/in.txt"
	printf 'other\n' >"$TMPDIR/$backend/sibling/other.txt"
	cd "$project"
	cat >Kamefile <<'KAME'
rule ./value.out : ../sibling/in.txt
	return (text (read (first inputs)))
rule ./action.out : ../sibling/in.txt
	(write! ./action.out (text (read ../sibling/in.txt)))
rule ./undeclared.out : ../sibling/in.txt
	return (text (read ../sibling/other.txt))
rule ./order-only.out : | ../sibling/in.txt
	return (text (read ../sibling/in.txt))
task redirected :
	let old = if (exists? ./redirected.txt) then (text (read ./redirected.txt)) else ""
	printf "%s" "x${old}" > ./redirected.txt
task written :
	let old = if (exists? ./written.txt) then (text (read ./written.txt)) else ""
	(write! ./written.txt "x${old}")
task opaque :
	let old = if (exists? ./opaque.txt) then (text (read ./opaque.txt)) else ""
	sh -c 'printf y >> ./opaque.txt'
KAME

	test-step "$backend: a body reads exactly its declared inputs"
	for target in value action; do
		if "${runner[@]}" "./$target.out" >log 2>&1 && [ "$(cat "$target.out")" = data ]; then test-ok "$backend $target body read its declared input"; else test-fail "$backend $target body: $(cat log)"; fi
	done
	for target in undeclared order-only; do
		if ! "${runner[@]}" "./$target.out" >log 2>&1 && grep -q CAP_DENIED log; then test-ok "$backend $target read stays denied"; else test-fail "$backend $target read: $(cat log)"; fi
	done
	rm -f value.out
	if ! "${runner[@]}" --allow-run=/usr/bin ./value.out >log 2>&1 && grep -q CAP_DENIED log; then test-ok "$backend narrowed run authority adds no read"; else test-fail "$backend narrowed run authority: $(cat log)"; fi

	test-step "$backend: a task may replace a file it read"
	for target in redirected written; do
		"${runner[@]}" "$target" >log 2>&1
		"${runner[@]}" "$target" >>log 2>&1
		if ! grep -q INPUT_UNSTABLE log && [ "$(cat "$target.txt")" = xx ]; then test-ok "$backend $target own write is not unstable"; else test-fail "$backend $target own write: $(cat log)"; fi
	done
	"${runner[@]}" opaque >log 2>&1
	if grep -q INPUT_UNSTABLE log; then test-ok "$backend opaque write still warns"; else test-fail "$backend opaque write: $(cat log)"; fi
done
test-end
