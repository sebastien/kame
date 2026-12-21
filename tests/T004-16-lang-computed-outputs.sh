#!/usr/bin/env bash
# Spec: docs/spec/004-language.md — pure computed output registration
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"
test-start "T004-16 computed outputs"
test-step "build native and WASM runners"
cli_require_tools
cli_build
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
status=0
for backend in native wasm; do
	test-step "$backend computed output acceptance"
	if python3 tests/computed-outputs.py "$CLI_ROOT" "$backend" "$CLI_BIN" values; then
		test-ok "$backend computed outputs"
	else
		status=1
	fi
done
if [ "$status" != 0 ]; then test-fail "computed output acceptance failed"; fi

test-step "a loop include that lacks a shared definition explains its scope"
mkdir -p "$TMPDIR/loop/m"
printf 'rule ${B_DIST}/a.txt :\n\treturn "a"\n' >"$TMPDIR/loop/m/a.km"
printf 'B_DIST = ./dist\n' >"$TMPDIR/loop/m/b.km"
for backend in native wasm; do
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "${KAME_TEST_WASM_WRAPPER:-$CLI_ROOT/dist/kame.js}"); fi
	printf 'for name in ["a", "b"]\n\tinclude ./m/${name}.km\ntask default : ./dist/a.txt\n' >"$TMPDIR/loop/Kamefile"
	if ! (cd "$TMPDIR/loop" && "${runner[@]}") >"$TMPDIR/loop/log" 2>&1 && grep -q 'no definition of B_DIST is in scope' "$TMPDIR/loop/log"; then test-ok "$backend names the undefined name"; else test-fail "$backend loop include: $(cat "$TMPDIR/loop/log")"; fi
	if [ "$backend" = native ]; then
		if grep -q 'include ...LIST' "$TMPDIR/loop/log"; then test-ok "native suggests a batch include"; else test-fail "missing batch include tip"; fi
		# Batch composition is native-only (004 §7.1).
		printf 'include ...(map (name => ./m/${name}.km) ["a", "b"])\ntask default : ./dist/a.txt\n' >"$TMPDIR/loop/Kamefile"
		if (cd "$TMPDIR/loop" && rm -rf dist && "${runner[@]}") >"$TMPDIR/loop/log" 2>&1 && [ -f "$TMPDIR/loop/dist/a.txt" ]; then test-ok "$backend batch include shares definitions"; else test-fail "$backend batch include: $(cat "$TMPDIR/loop/log")"; fi
	fi
done
test-end
