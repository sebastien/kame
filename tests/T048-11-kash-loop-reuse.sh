#!/usr/bin/env bash
# Spec: docs/spec/006-runtime.md — unchanged loop recipes reuse their outputs.
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T048-11 Kash loop reuse"
cli_build
wasm_runner=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
if [ -z "${KAME_TEST_WASM_WRAPPER:-}${KAME_WASM:-}" ]; then
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
for backend in native wasm; do
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_runner"); fi
	for mode in direct wrapped global; do
		work="$TMPDIR/$backend-$mode"
		mkdir -p "$work"
		printf first >"$work/input"
		if [ "$mode" = direct ]; then
			printf './out : ./input\n\tfor item in ["."]\n\t\t$ test -d $item\n\t$ cat ./input > ./out\n' >"$work/Makefile.km"
		elif [ "$mode" = wrapped ]; then
			printf 'helper[path] =\n\tfor item in [path]\n\t\t$ test -d $item\n./out : ./input\n\thelper["."]\n\t$ cat ./input > ./out\n' >"$work/Makefile.km"
		else
			printf 'helper[] =\n\t$ true\n./out : ./input\n\thelper[]\n\t$ cat ./input > ./out\n' >"$work/Makefile.km"
		fi
		(cd "$work" && "${runner[@]}" --json ./out >first.json && "${runner[@]}" --json ./out >second.json)
		if grep -q '"type":"process-started"' "$work/first.json" && ! grep -q '"type":"process-started"' "$work/second.json"; then
			test-ok "$backend $mode loop reuses unchanged output"
		else test-fail "$backend $mode loop reuse"; fi
		printf changed >"$work/input"
		(cd "$work" && "${runner[@]}" --json ./out >changed.json)
		if grep -q '"type":"process-started"' "$work/changed.json" && [ "$(cat "$work/out")" = changed ]; then
			test-ok "$backend $mode loop invalidates on input change"
		else test-fail "$backend $mode loop invalidation"; fi
	done
	work="$TMPDIR/$backend-global"
	mkdir -p "$work"
	printf input >"$work/input"
	printf first >"$work/config"
	printf 'helper[] =\n\t$ printf %%s $text[read[./config]] > ./out\n' >"$work/helper.km"
	printf 'include ./helper.km\n./out : ./input\n\thelper[]\n' >"$work/Makefile.km"
	(cd "$work" && "${runner[@]}" --json ./out >first.json && "${runner[@]}" --json ./out >second.json)
	if [ "$(cat "$work/out")" = first ] && ! grep -q '"type":"process-started"' "$work/second.json"; then
		test-ok "$backend global callable reuses unchanged output"
	else test-fail "$backend global callable reuse"; fi
	printf changed >"$work/config"
	(cd "$work" && "${runner[@]}" --json ./out >changed.json)
	if grep -q '"type":"process-started"' "$work/changed.json" && [ "$(cat "$work/out")" = changed ]; then
		test-ok "$backend global callable tracks body reads"
	else test-fail "$backend global callable body dependency"; fi
	printf 'helper[] =\n\t$ printf updated > ./out\n' >"$work/helper.km"
	(cd "$work" && "${runner[@]}" --json ./out >script-changed.json)
	if grep -q '"type":"process-started"' "$work/script-changed.json" && [ "$(cat "$work/out")" = updated ]; then
		test-ok "$backend global callable tracks included source changes"
	else test-fail "$backend global callable included source dependency"; fi
	work="$TMPDIR/$backend-closure"
	mkdir -p "$work"
	printf input >"$work/input"
	printf first >"$work/config"
	printf 'make[value] =\n\tproduce[] =\n\t\t$ printf %%s $value > ./out\n\treturn produce\nuse[callback] =\n\tcallback[]\n./out : ./input\n\tuse[make[text[read[./config]]]]\n' >"$work/Makefile.km"
	(cd "$work" && "${runner[@]}" --json ./out >first.json && "${runner[@]}" --json ./out >second.json)
	if [ "$(cat "$work/out")" = first ] && grep -q '"type":"process-started"' "$work/first.json" &&
		! grep -q '"type":"process-started"' "$work/second.json"; then
		test-ok "$backend captured configuration reuses unchanged output"
	else test-fail "$backend captured callable reuse"; fi
	printf changed >"$work/config"
	(cd "$work" && "${runner[@]}" --json ./out >changed.json)
	if grep -q '"type":"process-started"' "$work/changed.json" && [ "$(cat "$work/out")" = changed ]; then
		test-ok "$backend captured configuration invalidates changed output"
	else test-fail "$backend captured callable identity"; fi
done
test-end
