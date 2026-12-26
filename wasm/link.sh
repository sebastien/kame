#!/bin/sh
# Links the runner: `KAME_WASM_LD` is a wasm-ld, by default the one in PATH.
exec "${KAME_WASM_LD:-wasm-ld}" "$@" --allow-undefined --export-memory \
	--export=__errno_location --export=__stack_pointer -z stack-size=5242880
