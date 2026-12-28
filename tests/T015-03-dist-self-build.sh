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

# A checkout with a compiler that only tells where it was called.
checkout="$TMPDIR/checkout"
stubs="$TMPDIR/stubs"
blood_log="$TMPDIR/blood.log"
mkdir -p "$checkout" "$stubs"
cp -r "$CLI_ROOT"/{Kamefile,VERSION,workspace.blood,kame,reactive,wasm,src} "$checkout"
cat >"$stubs/blood" <<SH
#!/bin/sh
pwd >"$blood_log"
while [ \$# -gt 1 ]; do shift; done
cp kame/version.blood "\$1"
SH
chmod +x "$stubs/blood"
version="$(<"$checkout/VERSION")"
sources="$(cat "$checkout"/kame/*.blood | sha256sum)"
self_build() { PATH="$stubs:$PATH" cli_run --dir "$checkout" -- "$@"; }

test-step "a build fills in the version and the revision, in a copy"
printf '9.8.7\n' >"$checkout/VERSION"
self_build ./dist/kame
cli_expect_status 0
for line in 'pub const VERSION: str = "9.8.7"' 'const REVISION: str = "unknown"' 'const BUILD_MODE: str = "release"'; do
	if grep -qxF "$line" "$checkout/dist/kame"; then test-ok "$line"; else test-fail "missing: $line"; fi
done
if [ "$(head -n 1 "$blood_log")" = "$(realpath "$checkout")/build/stamped" ]; then test-ok "the copy is built"; else test-fail "built in $(head -n 1 "$blood_log")"; fi
if [ "$sources" = "$(cat "$checkout"/kame/*.blood | sha256sum)" ]; then test-ok "the sources stay as they were"; else test-fail "a source changed"; fi
printf '%s\n' "$version" >"$checkout/VERSION"

test-step "the copy follows the sources, and an unchanged build is skipped"
printf 'namespace kame\n' >"$checkout/kame/extra.blood"
self_build ./dist/kame
cli_expect_status 0
if [ -f "$checkout/build/stamped/kame/extra.blood" ]; then test-ok "a new source is copied"; else test-fail "a new source is missing"; fi
rm "$checkout/kame/extra.blood" "$blood_log"
self_build ./dist/kame
cli_expect_status 0
if [ ! -e "$checkout/build/stamped/kame/extra.blood" ]; then test-ok "a removed source is removed"; else test-fail "a removed source stays"; fi
rm "$blood_log"
self_build ./dist/kame
cli_expect_status 0
if [ ! -e "$blood_log" ]; then test-ok "nothing is built again"; else test-fail "built again"; fi

test-step "the revision is that of the checkout"
git -C "$checkout" init -q
git -C "$checkout" -c user.name=test -c user.email=test@example.com commit -q --allow-empty -m start
self_build --force ./build/stamped/kame/version.blood
cli_expect_status 0
if grep -qxF "const REVISION: str = \"$(git -C "$checkout" rev-parse --short=12 HEAD)\"" "$checkout/build/stamped/kame/version.blood"; then
	test-ok "the revision is filled in"
else
	test-fail "wrong revision: $(grep REVISION: "$checkout/build/stamped/kame/version.blood")"
fi

test-step "an invalid VERSION is refused"
printf '1.0 "x\n' >"$checkout/VERSION"
self_build ./dist/kame
cli_expect_status 1

test-step "self-build source prerequisites are declared"
cli_run --dir "$CLI_ROOT" -- do inputs --json ./dist/kame
cli_expect_status 0
cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.key.kind == "file") | .display] | (contains([
  "./kame/main.blood",
  "./reactive/lib.blood",
  "./workspace.blood",
  "./kame/version.blood",
  "./VERSION"
]))' true

test-end
