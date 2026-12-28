#!/usr/bin/env bash
# Spec: docs/spec/022-target-arguments.md — native target arguments
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T009-15 CLI target arguments"
test-step "build native CLI"
cli_build
test-step "binding, defaults, dependency scope, identity and rejection"
if python3 "$CLI_ROOT/tests/py/target-arguments.py" "$CLI_BIN"; then
	test-ok "native CLI binds named target arguments consistently"
else
	test-fail "native target argument scenarios"
fi
test-end
