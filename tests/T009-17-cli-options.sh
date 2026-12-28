#!/usr/bin/env bash
# Spec: docs/spec/009-cli.md — option consistency and language-tool sources
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T009-17 CLI options"
test-step "build both hosts"
cli_build
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make -C "$CLI_ROOT" dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
test-step "source, action, option, and effect-boundary matrix"
if python3 "$CLI_ROOT/tests/py/cli-options.py" "$CLI_BIN" "$wasm_wrapper"; then
	test-ok "native and WASM command options agree"
else
	test-fail "CLI option matrix failed"
fi
test-end
