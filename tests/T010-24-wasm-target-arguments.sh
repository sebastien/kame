#!/usr/bin/env bash
# Spec: docs/spec/022-target-arguments.md — WASM target arguments
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T010-24 WASM target arguments"
test-step "build WASM CLI"
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
test-step "binding, defaults, dependency scope, identity and rejection"
if python3 "$CLI_ROOT/tests/py/target-arguments.py" node "$wasm_wrapper"; then
	test-ok "WASM CLI binds named target arguments consistently"
else
	test-fail "WASM target argument scenarios"
fi
test-end
