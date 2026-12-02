#!/usr/bin/env bash
# Spec: docs/spec/013-tests.md — per-artifact version metadata and incrementality
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"
test-start "T013-09 per-artifact build mode"
test-step "build current native artifacts"
cli_require_tools
cli_build
CLI_BIN="$CLI_ROOT/build/kame.debug" cli_build
if [ ! -x "$CLI_ROOT/dist/kame" ] || cli_sources_newer "$CLI_ROOT/dist/kame"; then
 make -C "$CLI_ROOT" dist/kame > "$TMPDIR/release-build.log" 2>&1
fi

test-step "native artifacts depend on the embedded bridge and pinned module sources"
for artifact in ./build/kame.debug ./dist/kame; do
 if (cd "$CLI_ROOT" && "$CLI_ROOT/build/kame.debug" do plan --json "$artifact") |
  jq -e '[.resources[].display] | contains([
    "./src/go/kame/host/posix/foreign_bash.sh",
    "./.gitdeps", "./deps/readline/go.mod", "./deps/readline/readline.go"
  ])' >/dev/null; then
  test-ok "$artifact tracks native compiler inputs"
 else
  test-fail "$artifact does not track all native compiler inputs"
 fi
done

test-step "debug and release artifacts report independent modes"
"$CLI_ROOT/build/kame.debug" --version > "$TMPDIR/debug-version"
"$CLI_ROOT/dist/kame" --version > "$TMPDIR/release-version"
if rg -q '; debug; Go\)$' "$TMPDIR/debug-version" && rg -q '; release; Go\)$' "$TMPDIR/release-version"; then test-ok "debug and release modes belong to their artifacts"; else test-fail "native artifact build modes"; fi

test-step "the instrumented CLI reports sanitize when selected"
if [ "$CLI_BIN" = "$CLI_ROOT/build/kame.sanitize" ]; then
 "$CLI_BIN" --version > "$TMPDIR/sanitize-version"
 if rg -q '; sanitize; Go\)$' "$TMPDIR/sanitize-version"; then test-ok "sanitizer artifact reports sanitize"; else test-fail "sanitizer artifact mode"; fi
fi

test-step "regenerating shared metadata leaves it untouched"
metadata="$CLI_ROOT/src/go/kame/cmd/kame/version_generated.go"
# Kame owns the generated source; artifact modes are link-time flags only.
"$CLI_BIN" -C "$CLI_ROOT" ./src/go/kame/cmd/kame/version_generated.go >/dev/null 2>&1
before="$(stat -c %y "$metadata")"
cp "$metadata" "$TMPDIR/version-before"
"$CLI_BIN" -C "$CLI_ROOT" ./src/go/kame/cmd/kame/version_generated.go >/dev/null 2>&1
if cmp -s "$metadata" "$TMPDIR/version-before" && [ "$(stat -c %y "$metadata")" = "$before" ] && ! rg -q 'buildMode|artifactMode' "$metadata"; then test-ok "shared version source is independent of artifact mode"; else test-fail "regeneration rewrote generated source"; fi

test-step "establish successful artifact execution contexts"
# The test task holds the repository output lock, so exercise incremental reuse
# in a scratch project rather than recursively locking CLI_ROOT.
context_project="$TMPDIR/artifact-context"
mkdir -p "$context_project/build" "$context_project/dist"
printf debug > "$context_project/debug-input"
printf release > "$context_project/release-input"
cat > "$context_project/Makefile.km" <<'KAME'
rule ./build/kame.debug : ./debug-input
	cp $inputs.0 $outputs.0
rule ./dist/kame : ./release-input
	cp $inputs.0 $outputs.0
KAME
timeout 30 "$CLI_ROOT/build/kame.debug" --json -C "$context_project" ./build/kame.debug ./dist/kame > "$TMPDIR/context-events" 2> "$TMPDIR/context-err"

test-step "Kame skips unchanged debug and release file outputs"
debug_before="$(stat -c %y "$context_project/build/kame.debug")"
release_before="$(stat -c %y "$context_project/dist/kame")"
timeout 30 "$CLI_ROOT/build/kame.debug" --json -C "$context_project" ./build/kame.debug ./dist/kame > "$TMPDIR/build-events" 2> "$TMPDIR/build-err"
if [ "$(stat -c %y "$context_project/build/kame.debug")" = "$debug_before" ] && [ "$(stat -c %y "$context_project/dist/kame")" = "$release_before" ] && ! rg -q '"type":"process-started"' "$TMPDIR/build-events"; then test-ok "unchanged artifact modes do not relink"; else test-fail "unchanged Kame native outputs relinked"; fi
test-end
