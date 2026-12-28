#!/usr/bin/env bash
# Spec: docs/spec/012-streams.md — host publication backpressure
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T012-04 WASM publication backpressure"
test-step "build WASM host"
cli_require_tools
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then make dist-wasm >/dev/null; fi
wasm_cli=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
for scenario in stdout stderr json argv cache cancel timeout watch; do
 test-step "public pipe pressure: $scenario"
 if python3 "$CLI_ROOT/tests/py/backpressure.py" "$wasm_cli" "$scenario"; then
  test-ok "$scenario pauses producers and resumes or terminates correctly"
 else
  test-fail "$scenario publication backpressure"
 fi
done
test-end
