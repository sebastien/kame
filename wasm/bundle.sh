#!/bin/sh
# Makes dist/kame-windows-x64.zip, for Windows with Node 18 or later, from
# dist/kame.js and dist/kame.wasm.
set -eu
cd "$(dirname "$0")/.."
made=$(mktemp -d)
trap 'rm -rf "$made"' EXIT
printf '{"type":"module"}\n' >"$made/package.json"
cp wasm/kame.cmd dist/kame.js dist/kame.wasm VERSION "$made/"
zip -qj "$made/kame.zip" "$made/kame.cmd" "$made/kame.js" "$made/kame.wasm" "$made/package.json" "$made/VERSION"
mv -f "$made/kame.zip" dist/kame-windows-x64.zip
