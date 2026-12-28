#!/usr/bin/env bash
# Spec: docs/spec/015-distribution.md — backend selection, integrity, cache
# Spec: docs/spec/013-tests.md — T015-02-dist-launcher-backends
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-release.sh"

test-start "T015-02 distribution launcher backends and cache"
cd "$CLI_ROOT"

launcher="$CLI_ROOT/bin/kame"

sha() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

root="$TMPDIR/t015b"
mkdir -p "$root"
release_test_keys "$root/keys"
export KAME_RELEASE_PUBKEY_B64_OVERRIDE="$RELEASE_TEST_KEY_B64"

# build_release DIR native_BODY writes a complete verified release tree.
build_release() {
	local dir="$1" ape="$2"
	mkdir -p "$dir"
	printf '%s\n' "$ape" >"$dir/kame-linux-x86_64"
	chmod +x "$dir/kame-linux-x86_64"
	printf 'const a=process.argv.slice(2);process.stdout.write("wasm:"+a.join(",")+"\\n");\n' >"$dir/kame.js"
	printf 'dummy-wasm' >"$dir/kame.wasm"
	printf '9.9.9\n' >"$dir/VERSION"
	release_test_sign "$dir" 9.9.9 fixture "$root/keys"
}

good="$root/good"
build_release "$good" '#!/bin/sh
echo "native:$*"'

broken="$root/broken"
build_release "$broken" '#!/bin/sh
exit 1'

export KAME_VERSION=9.9.9

test-step "auto falls back to wasm when the native probe fails"
out="$(KAME_RELEASE_URL="file://$broken" KAME_HOME="$root/broken-cache" "$launcher" a b)"
if [ "$out" = "wasm:a,b" ] && [ "$(cat "$root/broken-cache/9.9.9/.backend")" = "wasm" ]; then
	test-ok "a failed native probe selects the wasm backend"
else
	test-fail "ape probe fallback: out=$out backend=$(cat "$root/broken-cache/9.9.9/.backend" 2>/dev/null)"
fi

test-step "KAME_BACKEND forces the native strategy"
out="$(KAME_RELEASE_URL="file://$good" KAME_HOME="$root/ape-cache" KAME_BACKEND=native "$launcher" a b)"
if [ "$out" = "native:a b" ] && [ -x "$root/ape-cache/9.9.9/native/linux-x86_64/kame" ]; then
	test-ok "KAME_BACKEND=native provisions and runs the native"
else
	test-fail "forced native: out=$out"
fi

test-step "a missing manifest entry fails closed"
nomanifest="$root/nomanifest"
build_release "$nomanifest" '#!/bin/sh
echo "native:$*"'
{
	echo "$(sha "$nomanifest/kame-linux-x86_64")  kame-linux-x86_64"
	echo "$(sha "$nomanifest/kame.wasm")  kame.wasm"
	echo "$(sha "$nomanifest/VERSION")  VERSION"
	echo "$(sha "$nomanifest/PROVENANCE.json")  PROVENANCE.json"
} | sort -k2 >"$nomanifest/SHA256SUMS"
openssl pkeyutl -sign -inkey "$root/keys/signing.pem" -rawin -in "$nomanifest/SHA256SUMS" -out "$nomanifest/SHA256SUMS.sig"
set +e
KAME_RELEASE_URL="file://$nomanifest" KAME_HOME="$root/nomanifest-cache" KAME_BACKEND=wasm "$launcher" x >"$root/out" 2>"$root/err"
status=$?
set -e
if [ "$status" = 1 ] && grep -q 'missing manifest entry: kame.js' "$root/err" && [ ! -e "$root/nomanifest-cache/9.9.9/wasm" ]; then
	test-ok "a missing manifest entry is fatal with no partial install"
else
	test-fail "missing manifest entry: status=$status err=$(cat "$root/err")"
fi

test-step "a valid signature for a different release fails on install and offline reuse"
if KAME_VERSION=9.9.8 KAME_RELEASE_URL="file://$good" KAME_HOME="$root/wrong-cache" \
	KAME_BACKEND=wasm "$launcher" x >"$root/out" 2>"$root/err"; then
	test-fail "launcher accepted the wrong signed release"
elif grep -q 'signed VERSION does not match' "$root/err" &&
	[ ! -e "$root/wrong-cache/9.9.8/SHA256SUMS" ] && [ ! -s "$root/out" ]; then
	test-ok "wrong release is rejected before installation"
else
	test-fail "wrong release install: $(cat "$root/err")"
fi
cp -R "$root/broken-cache/9.9.9" "$root/broken-cache/9.9.8"
if KAME_VERSION=9.9.8 KAME_HOME="$root/broken-cache" KAME_BACKEND=wasm KAME_NO_DOWNLOAD=1 \
	"$launcher" x >"$root/out" 2>"$root/err"; then
	test-fail "launcher reused the wrong signed release"
elif grep -q 'signed VERSION does not match' "$root/err" && [ ! -s "$root/out" ]; then
	test-ok "offline reuse still verifies the pinned version"
else
	test-fail "wrong cached release: $(cat "$root/err")"
fi

test-step "an existing cache acquires authenticated VERSION before going offline"
rm "$root/broken-cache/9.9.9/VERSION"
if out="$(KAME_RELEASE_URL="file://$broken" KAME_HOME="$root/broken-cache" KAME_BACKEND=wasm "$launcher" refresh)" &&
	[ "$out" = "wasm:refresh" ] &&
	out="$(KAME_HOME="$root/broken-cache" KAME_BACKEND=wasm KAME_NO_DOWNLOAD=1 "$launcher" offline)" &&
	[ "$out" = "wasm:offline" ]; then
	test-ok "older cache refreshes VERSION and supports verified offline reuse"
else
	test-fail "cache VERSION refresh or offline reuse failed: $out"
fi

test-step "KAME_NO_DOWNLOAD fails when the artifact is absent"
set +e
KAME_RELEASE_URL="file://$good" KAME_HOME="$root/nodl-cache" KAME_BACKEND=wasm KAME_NO_DOWNLOAD=1 "$launcher" x >"$root/out" 2>"$root/err"
status=$?
set -e
if [ "$status" = 1 ] && grep -q 'download disabled' "$root/err" && [ ! -e "$root/nodl-cache/9.9.9/wasm" ]; then
	test-ok "downloads disabled with an empty cache is fatal"
else
	test-fail "no download: status=$status err=$(cat "$root/err")"
fi

test-step "concurrent first invocations install exactly one verified artifact"
conc="$root/conc-cache"
pids=()
for i in 1 2 3 4; do
	(
		KAME_RELEASE_URL="file://$good" KAME_HOME="$conc" KAME_BACKEND=wasm "$launcher" "t$i" >"$root/cout$i" 2>"$root/cerr$i"
		echo $? >"$root/cst$i"
	) &
	pids+=("$!")
done
wait "${pids[@]}"
conc_ok=1
for i in 1 2 3 4; do
	[ "$(cat "$root/cst$i")" = 0 ] || conc_ok=0
	[ "$(cat "$root/cout$i")" = "wasm:t$i" ] || conc_ok=0
done
if [ "$conc_ok" = 1 ] && [ "$(sha "$conc/9.9.9/wasm/kame.js")" = "$(sha "$good/kame.js")" ] && [ ! -e "$conc/9.9.9/.staging.$$" ] && [ ! -e "$conc/9.9.9/.lock" ]; then
	test-ok "four concurrent launchers installed one verified artifact"
else
	test-fail "concurrent install: ok=$conc_ok err=$(cat "$root/cerr1" "$root/cerr2" "$root/cerr3" "$root/cerr4")"
fi

test-step "cache root selection honors XDG_DATA_HOME then HOME"
env -u KAME_HOME -u HOME KAME_RELEASE_URL="file://$good" XDG_DATA_HOME="$root/xdg" KAME_BACKEND=wasm "$launcher" x >/dev/null
xdg_ok=0
[ -f "$root/xdg/kame/9.9.9/wasm/kame.js" ] && xdg_ok=1
env -u KAME_HOME -u XDG_DATA_HOME KAME_RELEASE_URL="file://$good" HOME="$root/home" KAME_BACKEND=wasm "$launcher" x >/dev/null
home_ok=0
[ -f "$root/home/.local/share/kame/9.9.9/wasm/kame.js" ] && home_ok=1
set +e
env -u KAME_HOME -u XDG_DATA_HOME -u HOME KAME_RELEASE_URL="file://$good" KAME_BACKEND=wasm "$launcher" x >"$root/out" 2>"$root/err"
status=$?
set -e
if [ "$xdg_ok" = 1 ] && [ "$home_ok" = 1 ] && [ "$status" = 1 ] && grep -q 'no usable cache root' "$root/err"; then
	test-ok "XDG_DATA_HOME, HOME, and the no-root failure all behave"
else
	test-fail "cache root: xdg=$xdg_ok home=$home_ok no-root-status=$status err=$(cat "$root/err")"
fi

test-end
