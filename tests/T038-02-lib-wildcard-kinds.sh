#!/usr/bin/env bash
# Spec: docs/spec/038-direct-kash-and-values.md — wildcard entry kinds and watch
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"
test-start "T038-02 wildcard kind masks"
test-step "build artifacts"
cd "$CLI_ROOT"
wasm_runner="$CLI_ROOT/src/js/kame.js"
if [ -z "${KAME_WASM:-}" ]; then
	make dist-wasm >/dev/null
	wasm_runner="$CLI_ROOT/dist/kame.js"
fi
cli_build
for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work/assets/nested" "$work/outside"
	printf file >"$work/assets/file"
	printf nested >"$work/assets/nested/sub"
	printf excluded >"$work/outside/secret"
	printf flag-shaped >"$work/+files"
	ln -s file "$work/assets/linkfile"
	ln -s ../outside "$work/assets/dirlink"
	ln -s missing "$work/assets/dangling"
	ln -s loop "$work/assets/loop"
	ln -s missing "$work/assets/nested/dangling"
	mkfifo "$work/assets/fifo"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_runner"); fi
	check() {
		local want="$1" expression="$2"; shift 2
		if timeout 20 "${runner[@]}" do run -C "$work" --lang expr --allow-read="$work" "$@" -c "$expression" >"$work/out" 2>"$work/err" && [ "$(cat "$work/out")" = "$want" ]; then
			test-ok "$backend $expression"
		else
			test-fail "$backend wildcard kind result: $expression"
			cat "$work/out" "$work/err"
		fi
	}
	reject() {
		local code="$1" expression="$2" status=0
		timeout 20 "${runner[@]}" do run -C "$work" --lang expr --allow-read="$work" -c "$expression" >"$work/out" 2>"$work/err" || status=$?
		if [ "$status" = 1 ] && grep -q "$code" "$work/err" && [ ! -s "$work/out" ]; then test-ok "$backend rejects $code"; else test-fail "$backend $expression ($status)"; cat "$work/out" "$work/err"; fi
	}
	test-step "$backend union masks, flag order, duplicates and computed flags"
	check '[./assets/file]' '(wildcard :+files ./assets/*)'
	check '[./assets/file]' '(files ./assets/*)'
	check '[./assets/nested]' '(wildcard ./assets/* :+dir)'
	check '[./assets/nested]' '(dirs ./assets/*)'
	check '[./assets/dangling, ./assets/dirlink, ./assets/linkfile, ./assets/loop]' '(wildcard :+symlinks ./assets/*)'
	check '[./assets/dangling, ./assets/dirlink, ./assets/file, ./assets/linkfile, ./assets/loop]' '(wildcard :+files ./assets/* :+symlinks :-dir :+files)'
	check '[./assets/file, ./assets/nested]' '(wildcard :-symlinks ./assets/* :+files :+dir)'
	check '[./assets/fifo]' '(wildcard :-files :-dir :-symlinks ./assets/*)'
	check '[./assets/file]' '(flags => wildcard flags.0 ./assets/* flags.1) [:+files, :-symlinks]'
	check '[./+files]' '(wildcard :+files (pattern "./+files"))'
	check '[./+files]' '(files (pattern "./+files"))'
	test-step "$backend traversal, literal matches, dangling links and empty results"
	check '[./assets/file, ./assets/nested/sub]' '(wildcard :+files ./assets/** ./assets/nested/*)'
	check '[./assets/file, ./assets/nested/sub]' '(files ./assets/** ./assets/nested/*)'
	check '[./assets/nested]' '(wildcard :+dir ./assets/**)'
	check '[./assets/nested]' '(dirs ./assets/**)'
	check '[./assets/dangling]' '(wildcard :+symlinks (pattern "./assets/dangling"))'
	check '[./assets/nested/dangling]' '(wildcard :+symlinks ./assets/*/dangling)'
	check '[]' '(wildcard :+files ./absent/**)'
	check '[./assets/file]' '(files [./assets/absent, ./assets/file])'
	check '[./assets/dangling]' '(wildcard :+symlinks [./assets/absent, ./assets/dangling])'
	reject FS_ERR '(lstat ./assets/absent)'
	reject FS_ERR '(files [./assets/loop/file])'
	check '[./assets/dirlink/secret]' '(wildcard :+files ./assets/dirlink/*)'
	check 'true' '(get "regular" (lstat ./assets/file))'
	check 'false' '(get "regular" (lstat ./assets/linkfile))'
	test-step "$backend invalid flags and real metadata errors"
	for expression in '(wildcard :+files)' '(wildcard :-dir :-symlinks)' '(wildcard :+files :-files ./assets/*)' '(wildcard :-symlinks :+symlinks ./assets/*)' '(wildcard "+unknown" ./assets/*)' '(wildcard "-unknown" ./assets/*)' '(wildcard "+files/child")' 'files ()' 'dirs ()' '(files :+dir ./assets/*)' '(dirs :+files ./assets/*)' '(files "+files")'; do reject EXPR_INVALID "$expression"; done
	reject FS_ERR '(wildcard :+files ./assets/loop/*)'
	test-step "$backend memory resources expose normalized entry kinds"
	check '[mem://masks/root]' '(wildcard :+dir (pattern "mem://masks/*"))' --allow-read=mem://masks/ --allow-write=mem://masks/ -c '(write! (resource "mem://masks/root/input") "x")'
	check '[mem://masks/root/input]' '(wildcard :+files (pattern "mem://masks/**"))' --allow-read=mem://masks/ --allow-write=mem://masks/ -c '(write! (resource "mem://masks/root/input") "x")'
	test-step "$backend kind changes invalidate shared filtered watch consumers"
	mkdir -p "$work/watch/items/slot"
	printf x >"$work/watch/seed"
	cat >"$work/watch/Kamefile" <<'KMK'
SHELL = kash
FILES = (wildcard :+files ./items/*)
DIRS = (wildcard :+dir ./items/*)
task report
	(write! ./file-report (join "," (map std/str FILES)))
	(write! ./dir-report (join "," (map std/str DIRS)))
KMK
	settled() {
		local files="$1" dirs="$2" cycles="$3"
		for attempt in {1..300}; do
			if [ -f "$work/watch/file-report" ] && [ -f "$work/watch/dir-report" ] && [ "$(cat "$work/watch/file-report")" = "$files" ] && [ "$(cat "$work/watch/dir-report")" = "$dirs" ] && [ "$(grep -c '"type":"watch-idle"' "$work/watch/log" || true)" -ge "$cycles" ]; then return 0; fi
			sleep .025
		done
		return 1
	}
	timeout -k 2 30 "${runner[@]}" -C "$work/watch" --json --allow-read --allow-write --watch report >"$work/watch/log" 2>"$work/watch/err" &
	watcher=$!
	if settled '' './items/slot' 1; then test-ok "$backend initial shared directory selection"; else test-fail "$backend initial filtered watch"; fi
	rmdir "$work/watch/items/slot"
	cp -p "$work/watch/seed" "$work/watch/items/slot"
	if settled './items/slot' '' 2; then test-ok "$backend unchanged membership changes directory to file"; else test-fail "$backend directory-to-file invalidation"; fi
	rm "$work/watch/items/slot"
	ln -s ../seed "$work/watch/items/slot"
	if settled '' '' 3; then test-ok "$backend same name, bytes and followed metadata change file to symlink"; else test-fail "$backend file-to-link invalidation"; fi
	if [ -s "$work/watch/err" ]; then test-fail "$backend filtered watch diagnostic"; cat "$work/watch/err"; fi
	kill -TERM "$watcher" 2>/dev/null || true
	wait "$watcher" 2>/dev/null || true
done
test-step "wasm excluded writerless FIFO watch remains responsive"
# Real POSIX FIFOs only: do not infer Windows conformance or emulate pipes.
if [ "$(node -p 'process.platform')" = win32 ]; then
	test-ok "FIFO watch skipped on Windows"
else
	work="$TMPDIR/wasm-fifo"
	mkdir -p "$work/items"
	if mkfifo "$work/items/slot"; then
		mkfifo "$work/items/writerless"
		ln -s writerless "$work/items/linkfifo"
		printf before >"$work/items/visible"
		cp -p "$work/items/visible" "$work/seed"
		cat >"$work/Kamefile" <<'KMK'
SHELL = kash
FILES = (wildcard :+files ./items/*)
task report
	(write! ./file-report (join "," (map std/str FILES)))
	(write! ./content-report (read ./items/visible))
KMK
		fifo_settled() {
			local files="$1" content="$2" cycles="$3"
			for attempt in {1..300}; do
				if [ -f "$work/file-report" ] && [ -f "$work/content-report" ] && [ "$(cat "$work/file-report")" = "$files" ] && [ "$(cat "$work/content-report")" = "$content" ] && [ "$(grep -c '"type":"watch-idle"' "$work/log" || true)" -ge "$cycles" ]; then return 0; fi
				sleep .025
			done
			return 1
		}
		timeout -k 2 30 node "$wasm_runner" -C "$work" --json --allow-read --allow-write --watch report >"$work/log" 2>"$work/err" &
		watcher=$!
		trap 'kill -TERM "$watcher" 2>/dev/null || true; wait "$watcher" 2>/dev/null || true' EXIT
		if fifo_settled './items/visible' before 1; then test-ok "wasm initial build excludes FIFO and symlink to FIFO without blocking"; else test-fail "wasm initial FIFO watch"; cat "$work/log" "$work/err"; fi
		printf after! >"$work/items/visible"
		touch -r "$work/seed" "$work/items/visible"
		if fifo_settled './items/visible' 'after!' 2; then test-ok "wasm visible file content change with preserved mtime rebuilds beside FIFO"; else test-fail "wasm FIFO watch content invalidation"; fi
		rm "$work/items/slot"
		printf regular >"$work/items/slot"
		if fifo_settled './items/slot,./items/visible' 'after!' 3; then test-ok "wasm same-name excluded FIFO becomes selected regular file"; else test-fail "wasm FIFO-to-file invalidation"; fi
		if [ -s "$work/err" ]; then test-fail "wasm FIFO watch diagnostic"; cat "$work/err"; fi
		kill -TERM "$watcher" 2>/dev/null || true
		status=0
		wait "$watcher" 2>/dev/null || status=$?
		trap - EXIT
		if [ "$status" = 143 ]; then test-ok "wasm writerless FIFO watcher stops without timeout or leaked child"; else test-fail "wasm FIFO watcher termination ($status)"; fi
	else
		test-ok "FIFO watch skipped: host does not support mkfifo"
	fi
fi
test-step "wasm retries a file changed during its fingerprint scan"
if [ "$(node -p 'process.platform')" != win32 ]; then
	work="$TMPDIR/wasm-scan"
	mkdir -p "$work"
	printf before >"$work/input"
	printf 'task report\n\t(write! ./report (read ./input))\n' >"$work/Kamefile"
	# Deliver one hint. Change the bytes between the digest and the final
	# metadata probe, without a second notification to rescue a missed scan.
	cat >"$work/race.cjs" <<'JS'
const fs = require('node:fs');
const { watch, promises } = fs;
const { stat } = promises;
let probes = -1;
fs.watch = (dir, notify) => watch(dir, (_, name) => {
	if (name !== 'trigger' || probes !== -1) return;
	fs.utimesSync(`${dir}/input`, 1, 1);
	probes = 0;
	notify();
});
promises.stat = (path, options) => {
	if (options?.bigint && path.endsWith('/input') && probes >= 0 && ++probes === 2) {
		fs.writeFileSync(path, 'after');
	}
	return stat(path, options);
};
require('node:module').syncBuiltinESMExports();
JS
	timeout -k 2 20 node --require "$work/race.cjs" "$wasm_runner" -C "$work" --json --watch report >"$work/log" 2>"$work/err" &
	watcher=$!
	for attempt in {1..200}; do grep -q '"type":"watch-idle"' "$work/log" && break; sleep .025; done
	touch "$work/trigger"
	for attempt in {1..200}; do grep -qs '^after$' "$work/report" && break; sleep .025; done
	kill -TERM "$watcher" 2>/dev/null || true
	wait "$watcher" 2>/dev/null || true
	if grep -qs '^after$' "$work/report"; then test-ok "unstable scan retried before slow reconciliation"; else test-fail "missed mid-scan edit"; cat "$work/input" "$work/log" "$work/err"; fi
fi
test-end
