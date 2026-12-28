#!/usr/bin/env bash
# Spec: docs/spec/009-cli.md — native watch source graph reload
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T009-14 native watch source graph and active inputs"
test-step "build native CLI"
cli_build
test-step "source reload, scoped environments, repair, bounded output, invalidation and cancellation"
if python3 "$CLI_ROOT/tests/py/watch-runtime.py" "$CLI_BIN"; then
	test-ok "native watch tracks active inputs and reaps children on cancellation"
else
	test-fail "native watch scenarios"
fi
test-end
