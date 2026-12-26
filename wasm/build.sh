#!/bin/sh
# Builds the runner: dist/kame.wasm. Needs wasm-ld (LLVM) and wasm-opt
# (binaryen); `KAME_WASM_LD` and `KAME_WASM_OPT` name them when they are not in PATH.
set -eu
cd "$(dirname "$0")/.."
if [ -z "${KAME_STAMPED:-}" ]; then KAME_STAMPED=1 exec ./build.sh --stamp wasm/build.sh; fi
mkdir -p dist
made=$(mktemp -d)
trap 'rm -rf "$made"' EXIT
BLOOD_WASM_LD="$PWD/wasm/link.sh" blood build kame.main --release \
	--target wasm32-unknown-unknown -o "$made/kame.wasm"
# The calls that may wait: `GIVES_WAY` in host.mjs, and `fork`.
calls=""
for name in fork host_read host_write poll host_wait nanosleep flock fcntl sigwait open openat host_clock sigpending; do
	calls="$calls${calls:+,}env.$name"
done
# shellcheck disable=SC2086
${KAME_WASM_OPT:-wasm-opt} "$made/kame.wasm" -O2 --asyncify --pass-arg="asyncify-imports@$calls" \
	--enable-bulk-memory --enable-bulk-memory-opt --enable-sign-ext --enable-simd \
	--enable-nontrapping-float-to-int --enable-mutable-globals --enable-multivalue \
	--enable-reference-types -o dist/kame.wasm.new
mv -f dist/kame.wasm.new dist/kame.wasm
