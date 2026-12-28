#!/usr/bin/env bash
# Spec: docs/spec/015-distribution.md — self-build inputs and generated metadata
# Spec: docs/spec/013-tests.md — T015-03-dist-self-build
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T015-03 self-build incremental"

test-step "toolchain and existing CLI"
cli_require_tools
if [ ! -x "$CLI_BIN" ]; then
	test-fail "CLI binary is missing: $CLI_BIN"
fi

test-step "a build leaves the sources as they were"
before="$(git -C "$CLI_ROOT" hash-object kame/version.blood)"
"$CLI_ROOT/build.sh" --stamp grep -c "^pub const VERSION: str = \"$(<"$CLI_ROOT/VERSION")\"" kame/version.blood >/dev/null || test-fail "VERSION does not reach the program"
if [ "$before" = "$(git -C "$CLI_ROOT" hash-object kame/version.blood)" ]; then
	test-ok "the revision is taken out again"
else
	test-fail "kame/version.blood changed"
fi

test-step "concurrent builds do not mix their stamps"
pids=()
for _attempt in {1..4}; do
	"$CLI_ROOT/build.sh" --stamp sh -c 'sleep 0.2; grep -q "BUILD_MODE: str = \"release\"" kame/version.blood' &
	pids+=("$!")
done
for pid in "${pids[@]}"; do
	if wait "$pid"; then test-ok "a build saw its own stamp"; else test-fail "a build lost its stamp"; fi
done

test-step "self-build source prerequisites are declared"
cli_run --dir "$CLI_ROOT" -- do inputs --json ./dist/kame
cli_expect_status 0
cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.key.kind == "file") | .display] | (contains([
  "./kame/main.blood",
  "./reactive/lib.blood",
  "./workspace.blood",
  "./build.sh",
  "./VERSION"
]) and (index("./kame/version.blood") == null))' true

test-end
