#!/usr/bin/env bash
# Spec: docs/spec/010-wasm.md — JavaScript CLI wrapper, --json event streams
# Spec: docs/spec/009-cli.md — JSON output
# Spec: docs/spec/013-tests.md — T010-14-wasm-json
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"

test-start "T010-14 wasm JSON event stream"
cd "$CLI_ROOT"

test-step "build artifacts"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
cli_build

project="$TMPDIR/wasm-json"
mkdir -p "$project"
cat >"$project/Makefile.km" <<'EOF'
rule ./out.txt ; {shell: "sh"}
	printf out > out.txt
	echo to-stdout
	echo to-stderr 1>&2
EOF

normalize() {
	# Hosts have different clocks and establish distinct cache-miss qualifications.
	jq -c 'del(.node,.request,.generation,.attempt,.runtimeMS,.elapsedMS) |
		if .type == "target-reason" and (.message == "saved record unavailable" or .message == "saved record missing") then .reason = "not-reusable" | .message = "saved record not reusable" else . end' | sort
}

normalizeProcessDisplay() {
	jq -c 'select(.type == "process-started" or .type == "process-exited") | del(.node,.request,.generation,.attempt,.runtimeMS)' | sort
}

test-step "a successful primary build streams native JSON Lines"
(cd "$project" && rm -f out.txt && node "$wasm_wrapper" --json ./out.txt) >"$project/wasm.jsonl" 2>"$project/wasm.err"
# Both hosts share the records of a project; each starts without any.
rm -rf "$project/.kame"
(cd "$project" && rm -f out.txt && "$CLI_BIN" --json ./out.txt) >"$project/native.jsonl" 2>"$project/native.err"
if [ ! -s "$project/wasm.err" ] && normalize <"$project/wasm.jsonl" >"$project/wasm.norm" && normalize <"$project/native.jsonl" >"$project/native.norm" && cmp -s "$project/wasm.norm" "$project/native.norm"; then
	test-ok "wasm --json matches native and leaves stderr unused"
else
	test-fail "wasm --json: err=$(cat "$project/wasm.err")"
fi
if jq -e -s 'all(.[] | select(.type == "process-started"); (.program | type == "string") and (.argv | type == "array") and (.argv | length <= 8) and ((.program | utf8bytelength) + ([.argv[] | utf8bytelength] | add // 0) <= 160)) and all(.[] | select(.type == "process-exited"); (.runtimeMS | type == "number") and .runtimeMS >= 0)' "$project/wasm.jsonl" >/dev/null; then
	test-ok "WASM process display and runtime fields are bounded"
else
	test-fail "WASM process display or runtime fields exceeded their contract"
fi
if jq -e -s 'all(.[]; .schema == 1 and (.type | type == "string"))' "$project/wasm.jsonl" >/dev/null; then
	test-ok "every line is a schema-1 JSON object"
else
	test-fail "stdout was not valid JSON Lines"
fi

test-step "direct-argv pipeline display matches native"
cat >>"$project/Makefile.km" <<'EOF'

task pipeline
	(out! (pipe! (run! "printf" "one") (run! "cat") (run! "cat") (run! "cat") (run! "cat")))
EOF
(cd "$project" && node "$wasm_wrapper" --json pipeline) >"$project/pipeline.wasm.jsonl" 2>"$project/pipeline.wasm.err"
(cd "$project" && "$CLI_BIN" --json pipeline) >"$project/pipeline.native.jsonl" 2>"$project/pipeline.native.err"
if [ ! -s "$project/pipeline.wasm.err" ] && [ ! -s "$project/pipeline.native.err" ] && normalizeProcessDisplay <"$project/pipeline.wasm.jsonl" >"$project/pipeline.wasm.norm" && normalizeProcessDisplay <"$project/pipeline.native.jsonl" >"$project/pipeline.native.norm" && cmp -s "$project/pipeline.wasm.norm" "$project/pipeline.native.norm" && jq -e -s 'any(.[]; .type == "process-started" and .displayTruncated == true and ([.argv[] | select(. == "|")] | length <= 3))' "$project/pipeline.wasm.jsonl" >/dev/null; then
	test-ok "native and WASM preserve bounded pipeline display"
else
	test-fail "pipeline process events differ: wasm=$(cat "$project/pipeline.wasm.err") native=$(cat "$project/pipeline.native.err")"
fi

test-step "a failing build stays valid JSON Lines with status 1"
cat >"$project/Makefile.km" <<'EOF'
rule ./fail.txt ; {shell: "sh"}
	echo fail-out
	echo fail-err 1>&2
	false
EOF
set +e
(cd "$project" && node "$wasm_wrapper" --json ./fail.txt) >"$project/fail.jsonl" 2>"$project/fail.err"
status=$?
set -e
if [ "$status" = 1 ] && [ ! -s "$project/fail.err" ] && jq -e -s 'map(select(.type == "target-failed")) | length == 1' "$project/fail.jsonl" >/dev/null; then
	test-ok "failure emits a target-failed event with status 1 and no stderr"
else
	test-fail "failure: status=$status err=$(cat "$project/fail.err")"
fi

test-step "a failing build diagnostic matches native"
set +e
(cd "$project" && "$CLI_BIN" --json ./fail.txt) >"$project/fail.native.jsonl" 2>/dev/null
set -e
if normalize <"$project/fail.jsonl" >"$project/fail.wasm.norm" && normalize <"$project/fail.native.jsonl" >"$project/fail.native.norm" && cmp -s "$project/fail.wasm.norm" "$project/fail.native.norm"; then
	test-ok "failure diagnostics carry source, span, target stack, and cause like native"
else
	test-fail "failure diagnostics differ: $(diff "$project/fail.wasm.norm" "$project/fail.native.norm" | head -4)"
fi

test-step "WASM diagnostic causes omit process captures without filtering live streams"
set +e
(cd "$project" && node "$wasm_wrapper" --json -l km -c $'task fails ; {shell: "sh"}\n\tprintf diagnostic-secret-output\n\tprintf diagnostic-secret-error >&2\n\texit 7\n' fails) >"$project/secret.jsonl" 2>"$project/secret.err"
status=$?
set -e
if [ "$status" = 7 ] && jq -e -s 'map(select(.diagnostic.cause != null)) | length > 0 and all(.[]; .diagnostic.cause | .status == 7 and (has("stdout") | not) and (has("stderr") | not))' "$project/secret.jsonl" >/dev/null && jq -e -s 'map(select(.type == "stdout" or .type == "stderr") | .data) | join("") | contains("diagnostic-secret-output") and contains("diagnostic-secret-error")' "$project/secret.jsonl" >/dev/null; then
	test-ok "WASM causes retain metadata only; live streams remain unchanged"
else
	test-fail "WASM output-omission policy failed"
fi

test-step "JSON expressions and generated reads agree across hosts"
if CLI_BIN="$CLI_BIN" KAME_TEST_WASM_WRAPPER="$wasm_wrapper" python3 "$CLI_ROOT/tests/json-operation.py"; then
	test-ok "parse-json values, failures and template-produced reads match native"
else
	test-fail "JSON parity or generated-read regression"
fi

test-end
