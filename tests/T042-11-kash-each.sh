#!/usr/bin/env bash
# Spec: docs/spec/042-kash-streaming.md — explicit bounded per-record workers
# shellcheck disable=SC1091,SC2016
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T042-11 Kash explicit per-record worker parity"
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
export KAME_TEST_WASM_WRAPPER=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
cli_build
work="$TMPDIR/each"
mkdir -p "$work"
run_case() {
	local text="$1" expected="${2:-0}" code="${3:-}" status=0
	timeout 20 "${command[@]}" do run --lang kash --allow-run --allow-read --allow-write -c "$text" >"$work/$backend.out" 2>"$work/$backend.err" || status=$?
	if [ "$status" = "$expected" ]; then test-ok "$backend status"; else test-fail "$backend expected $expected got $status: $(cat "$work/$backend.err")"; fi
	if [ -n "$code" ]; then if grep -q "$code" "$work/$backend.err"; then test-ok "$backend $code"; else test-fail "$backend missing $code: $(cat "$work/$backend.err")"; fi; fi
}
expect() { local name="$1"; shift; if "$@"; then test-ok "$backend $name"; else test-fail "$backend $name"; fi; }
pid_token='\$\$'
for backend in native wasm; do
	if [ "$backend" = native ]; then command=("$CLI_BIN"); else command=(node "$KAME_TEST_WASM_WRAPPER"); fi
	output="$work/$backend-result"
	marker="$work/$backend-marker"
	test-step "$backend: exactly one prepared command per record, stdin EOF and ordered byte output"
	run_case '$ printf "a\nb\nlast" |(frame "lines") |(each) sh -c "printf start:; cat; printf :end"'
	printf 'start:a\n:endstart:b\n:endstart:last:end' >"$work/expected"
	expect "each record gets its own EOF" cmp -s "$work/$backend.out" "$work/expected"
	run_case "$ printf \"\" |(frame \"lines\") |(each) sh -c \"touch $marker\""
	expect "empty input launches no worker" test ! -e "$marker"
	run_case "$ printf \"a\\nb\\n\" |(frame \"lines\") |(each) sh -c \"echo $pid_token; cat > /dev/null\""
	expect "two records use distinct executable processes" test "$(sort -u "$work/$backend.out" | wc -l)" -eq 2
	printf '$(touch BAD); *\n' >"$work/expected"
	run_case "$ cat < $work/expected |(frame \"lines\") |(each) cat"
	expect "record data is never reparsed as argv or shell text" cmp -s "$work/$backend.out" "$work/expected"
	run_case "$ printf \"a\\nb\" |(frame \"lines\") |(each) cat > $output"
	expect "redirected worker stdout is opened once, not truncated per record" test "$(cat "$output")" = $'a\nb'
	run_case "$ printf c |(frame \"lines\") |(each) cat >> $output"
	expect "worker append preserves earlier output" test "$(cat "$output")" = $'a\nbc'
	run_case "$ printf \"a\\nb\" |(frame \"lines\") |(each) cwd=$work EACH_VALUE=fixed sh -c \"cat; printenv EACH_VALUE\""
	expect "cwd and environment setup are reused by every worker" test "$(cat "$work/$backend.out")" = $'a\nfixed\nbfixed'
	test-step "$backend: framing, named graphs, capture, and async composition"
	run_case '$ printf "a\nb\n" |(frame "lines") |(each) cat |(frame "lines") |(each) tr a-z A-Z'
	expect "explicit reframing composes workers" test "$(cat "$work/$backend.out")" = $'A\nB'
	run_case '$ (printf "a\nb\n" |(frame "lines") |(each) cat |(frame "lines"), printf "x\ny\n" |(frame "lines")) |(merge order=round-robin) cat'
	expect "worker output rejoins only after reframing" test "$(cat "$work/$backend.out")" = $'a\nx\nb\ny'
	run_case "$ printf \"a\\nb\\n\" |(frame \"lines\") |(each) cat > $output &"
	expect "async completion joins every worker" test "$(cat "$output")" = $'a\nb'
	run_case '$ cat <(printf "a\nb\n" |(frame "lines") |(each) cat)'
	expect "anonymous producer owns each worker" test "$(cat "$work/$backend.out")" = $'a\nb'
	run_case "$ printf \"a\\nb\\nc\\nd\\n\" |(frame \"lines\") |(balance) (|(each) cat > $work/$backend-left, |(each) cat > $work/$backend-right)"
	expect "explicit balance branches bound parallel workers" test "$(cat "$work/$backend-left")" = $'a\nc'
	expect "balance assigns complete records to the other worker" test "$(cat "$work/$backend-right")" = $'b\nd'
	test-step "$backend: bounded bidirectional I/O exceeds pipe capacity without deadlock"
	printf '%65535s\n' '' | tr ' ' x >"$work/large"
	run_case "$ cat < $work/large |(frame \"lines\") |(each) sh -c \"head -c 262144 /dev/zero; cat\" | wc -c"
	expect "stdout drains before the child reads a full 64KiB record" test "$(tr -d '[:space:]' <"$work/$backend.out")" = 327680
	test-step "$backend: failures never become reserved operator diagnostics"
	for status in 7 118 120 121 124 125 126 127; do
		run_case "$ printf a |(frame \"lines\") |(each) sh -c \"cat > /dev/null; exit $status\"" "$status" RECIPE_FAIL
	done
	run_case "$ printf \"a\\nb\\n\" |(frame \"lines\") |(each) sh -c \"cat; echo worker >> $marker; exit 7\"" 7 RECIPE_FAIL
	expect "fail-fast launches no later record" test "$(wc -l <"$marker")" -eq 1
	run_case '$ (printf "a\nb\n" |(frame "lines") |(each) sh -c "cat; exit 7", printf z) |(merge failure=collect) sh -c "sleep 0.1; cat"' 7 RECIPE_FAIL
	expect "collection processes all remaining records" test "$(tr -d z <"$work/$backend.out")" = $'a\nb'
	run_case '$ printf a |(frame "lines") |(each) /no-such-worker' 1
	run_case "$ printf a |(frame \"lines\") |(each) sh -c \"cat > /dev/null; kill -TERM $pid_token\"" 143 RECIPE_FAIL
	test-step "$backend: malformed/unsupported topology fails before effects"
	printf preserve >"$output"
	for text in "$ printf a |(each) cat > $output" "$ printf a |(frame \"lines\") |(each) cat <& > $output" "$ printf a |(frame \"lines\") |(each) cat < $work/large > $output"; do
		run_case "$text" 1
		expect "invalid each graph preserves destinations" test "$(cat "$output")" = preserve
	done
	run_case '$ printf a |(frame "lines") |(each :jobs 2) cat' 1 PARSE_ERR
	test-step "$backend: timeout kills an active worker and prevents the next record"
	pid="$work/$backend-pid"
	status=0
	timeout 10 "${command[@]}" do run --lang kash --allow-run --timeout=300 -c "$ printf \"a\\nb\\n\" |(frame \"lines\") |(each) sh -c \"echo $pid_token > $pid; exec sleep 30\"" >"$work/$backend.out" 2>"$work/$backend.err" || status=$?
	if [ "$status" -eq 1 ] && grep -q RECIPE_TIMEOUT "$work/$backend.err" && { [ ! -e "$pid" ] || ! kill -0 "$(cat "$pid")" 2>/dev/null; }; then test-ok "$backend timeout reaps worker"; else test-fail "$backend timeout lost worker ownership: $(cat "$work/$backend.err")"; fi
	run_case '$ printf a |(frame "lines") |(each) timeout=0.05 sleep 30' 1 RECIPE_TIMEOUT
	run_case '$ sh -c "sleep 0.2; printf a" |(frame "lines") |(each) timeout=0.05 cat' 1 RECIPE_TIMEOUT
	test-step "$backend: accepted Results retain bounded worker identity and payload counters"
	directory="$work/$backend-record"
	mkdir -p "$directory"
	cat >"$directory/Makefile.km" <<'KM'
probe :
	result := $?((printf "a\nb\n" |(frame "lines") |(each) sh -c "cat; exit 126", printf z) |(merge failure=collect) cat > ./output ?)
	out![json[{status = result.status, effectiveStatus = result.effectiveStatus, graph = result.graph}]]
KM
	if timeout 20 "${command[@]}" -C "$directory" probe >"$directory/result.json" 2>"$directory/error" && node --input-type=module - "$directory/result.json" <<'NODE'
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
const result = JSON.parse(readFileSync(process.argv[2], 'utf8'));
assert.equal(result.status, 126);
assert.equal(result.effectiveStatus, 0);
const worker = result.graph.nodes.find((node) => node.kind === 'each');
assert.equal(worker.status, 126); assert.equal(worker.state, 'failed');
assert.equal(result.graph.edges.find((edge) => edge.from === worker.id).bytes, 4);
assert.equal(result.graph.edges.find((edge) => edge.from === worker.id).items, null);
NODE
	then test-ok "$backend Result worker identity and byte accounting"; else test-fail "$backend worker Result: $(cat "$directory/error")"; fi
done

test-end
