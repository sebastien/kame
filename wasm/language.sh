#!/bin/sh
# Builds the formatter and parser for JavaScript: dist/kame-language.wasm.
# Needs wasm-ld (LLVM); KAME_WASM_LD names it when it is not on PATH.
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist
BLOOD_WASM_LD="${KAME_WASM_LD:-wasm-ld}" exec ./build.sh --stamp blood build kame_wasm --release \
	--target wasm32-unknown-unknown --emit cdylib -o dist/kame-language.wasm
