#!/usr/bin/env bash
# Spec: docs/spec/020-watch.md — service retention across watch cycles and source reload
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"
test-start "T009-20 watch-retained services"
cli_build
if [ -n "${KAME_WASM:-}" ]; then wasm_cli="$CLI_ROOT/src/js/kame.js"; else
	make -C "$CLI_ROOT" dist-wasm >/dev/null
	wasm_cli="$CLI_ROOT/dist/kame.js"
fi

wait_for() {
	local label="$1"
	shift
	local attempt
	for attempt in {1..400}; do
		if "$@"; then return 0; fi
		sleep .025
	done
	test-fail "timed out: $label"
	return 1
}

file_text() {
	[ -f "$1" ] && [ "$(cat "$1")" = "$2" ]
}

log_count() {
	local count
	count="$(grep -c "$1" "$2" 2>/dev/null || true)"
	[ "${count:-0}" -ge "$3" ]
}

file_size() {
	[ -f "$1" ] && [ "$(wc -c <"$1")" -eq "$2" ]
}

for backend in native wasm; do
	work="$TMPDIR/$backend"
	mkdir -p "$work"
	if [ "$backend" = native ]; then runner=("$CLI_BIN"); else runner=(node "$wasm_cli"); fi

	test-step "$backend retained service across edits, repair, replacement and shutdown"
	printf 'one\n' >"$work/input.txt"
	cat >"$work/Kamefile" <<'KM'
service extra ; {shell: "sh", stop: {grace-ms: 50}}
	printf 'x\n' >> service.starts
	printf '%s\n' "$$" > service.pid
	while :; do sleep 2; done
task asset : ./input.txt ; {shell: "sh"}
	cp ./input.txt ./output.txt
task run-web : extra asset ; {shell: "sh"}
	printf x >> runs
KM
	timeout 30 "${runner[@]}" -C "$work" --json --watch=50 run-web >"$work/watch.log" 2>"$work/watch.err" &
	watcher=$!
	stop_watch() {
		kill -TERM "$watcher" 2>/dev/null || true
		wait "$watcher" 2>/dev/null || true
	}
	trap 'stop_watch' EXIT
	wait_for "initial build" test -s "$work/service.pid"
	wait_for "initial asset" file_text "$work/output.txt" one
	pid="$(cat "$work/service.pid")"
	starts="$(wc -l <"$work/service.starts")"

	printf 'two\n' >"$work/input.txt"
	wait_for "asset rebuild" file_text "$work/output.txt" two
	sleep .2
	if [ "$(wc -l <"$work/service.starts")" -eq "$starts" ] && [ "$(cat "$work/service.pid")" = "$pid" ]; then
		test-ok "$backend asset invalidation kept the service running"
	else
		test-fail "$backend asset invalidation restarted the service"
	fi

	printf '\ntask unrelated ; {shell: "sh"}\n\ttrue\n' >>"$work/Kamefile"
	wait_for "source reload" log_count '"type":"watch-idle"' "$work/watch.log" 3
	if [ "$(wc -l <"$work/service.starts")" -eq "$starts" ] && [ "$(cat "$work/service.pid")" = "$pid" ]; then
		test-ok "$backend source reload adopted the unchanged service"
	else
		test-fail "$backend source reload restarted the unchanged service"
	fi

	printf 'this is not valid kame (((\n' >"$work/Kamefile"
	wait_for "malformed source diagnostic" grep -q PARSE_ERR "$work/watch.log"
	sleep .1
	if kill -0 "$pid" 2>/dev/null; then
		test-ok "$backend malformed source kept the service alive"
	else
		test-fail "$backend malformed source stopped the service"
	fi

	cat >"$work/Kamefile" <<'KM'
service extra ; {shell: "sh", stop: {grace-ms: 50}}
	printf 'x\n' >> service.starts
	printf '%s\n' "$$" > service.pid
	printf changed > service.changed
	while :; do sleep 2; done
task asset : ./input.txt ; {shell: "sh"}
	cp ./input.txt ./output.txt
task run-web : extra asset ; {shell: "sh"}
	printf x >> runs
KM
	wait_for "service replacement" test -s "$work/service.changed"
	wait_for "old service reaped" bash -c "! kill -0 '$pid' 2>/dev/null"
	newpid="$(cat "$work/service.pid")"
	if [ "$newpid" != "$pid" ] && [ "$(wc -l <"$work/service.starts")" -gt "$starts" ]; then
		test-ok "$backend changed service restarted after reaping"
	else
		test-fail "$backend changed service did not restart cleanly"
	fi

	stop_watch
	trap - EXIT
	wait_for "session shutdown reaped service" bash -c "! kill -0 '$newpid' 2>/dev/null"

	test-step "$backend cancel-on-change keeps the service and restarts build roots"
	rm -f "$work"/{service.starts,service.pid,runs,output.txt,service.changed}
	printf 'one\n' >"$work/input.txt"
	rm -f "$work/Kamefile"
	cat >"$work/Makefile.km" <<'KM'
service extra ; {shell: "sh", stop: {grace-ms: 50}}
	printf 'x\n' >> service.starts
	printf '%s\n' "$$" > service.pid
	while :; do sleep 2; done
task slow : ./input.txt ; {shell: "sh"}
	printf x >> slow.starts
	sleep 5
	printf x >> slow.ends
task run-web : extra slow ; {shell: "sh"}
	true
KM
	timeout 30 "${runner[@]}" -C "$work" --json --watch=50 --cancel run-web >"$work/cancel.log" 2>"$work/cancel.err" &
	watcher=$!
	trap 'stop_watch' EXIT
	wait_for "cancel service ready" test -s "$work/service.pid"
	wait_for "cancel active task" test -s "$work/slow.starts"
	pid="$(cat "$work/service.pid")"
	printf 'two\n' >"$work/input.txt"
	wait_for "cancel warning" grep -q INPUT_CHANGE_CANCELLED "$work/cancel.log"
	wait_for "cancel restart" log_count '"status":"success"' "$work/cancel.log" 2
	wait_for "cancel task rerun" file_size "$work/slow.starts" 2
	if [ "$(cat "$work/service.pid")" = "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		test-ok "$backend cancel-on-change retained the service"
	else
		test-fail "$backend cancel-on-change restarted the service"
	fi
	stop_watch
	trap - EXIT
	wait_for "cancel shutdown reaped service" bash -c "! kill -0 '$pid' 2>/dev/null"
done
test-ok "watched services retain identity and are reaped on replacement or shutdown"
test-end
