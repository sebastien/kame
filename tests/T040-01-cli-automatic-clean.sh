#!/usr/bin/env bash
# Spec: docs/spec/040-automatic-clean.md — historical output ownership and safety
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T040-01 automatic clean"
test-step "build native and WASM runners"
cli_require_tools
cli_build
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make -C "$CLI_ROOT" dist-wasm >/dev/null; fi
test-step "historical ledger, rule changes, protection and filesystem safety"
if python3 "$CLI_ROOT/tests/py/automatic-clean.py" "$CLI_BIN" "${KAME_TEST_WASM_WRAPPER:-$CLI_ROOT/dist/kame.js}"; then
	test-ok "automatic cleanup preserves uncertain and important artifacts"
else
	test-fail "automatic cleanup safety checks"
fi
test-end
