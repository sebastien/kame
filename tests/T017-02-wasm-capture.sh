#!/usr/bin/env bash
# Spec: docs/spec/017-kash.md — Native/WASM embedded-command parity
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T017-02 embedded Kash backend parity"
test-step "build artifacts"
cd "$CLI_ROOT"
if [ -z "${KAME_TEST_WASM_WRAPPER:-}" ]; then make dist-wasm >/dev/null; fi
wasm_wrapper=${KAME_TEST_WASM_WRAPPER:-"$CLI_ROOT/dist/kame.js"}
cli_build
work="$TMPDIR/kash-parity"
mkdir -p "$work"

parity() {
	local expression="$1" expected_status="$2"
	shift 2
	set +e
	"$CLI_BIN" do run --lang expr "$@" -c "$expression" >"$work/native.out" 2>"$work/native.err"
	local native_status=$?
	node "$wasm_wrapper" do run --lang expr "$@" -c "$expression" >"$work/wasm.out" 2>"$work/wasm.err"
	local wasm_status=$?
	set -e
	if [ "$native_status" = "$expected_status" ] && [ "$wasm_status" = "$expected_status" ] && cmp -s "$work/native.out" "$work/wasm.out"; then
		test-ok "$expression"
	else
		test-fail "backend mismatch: native=$native_status wasm=$wasm_status: $expression"
	fi
}

test-step "captured values and distinct function/callback execution"
parity 'str[$(printf a) $(printf b)]' 0 --allow-run
parity 'str[eval["$(printf a)"] eval["$(printf b)"]]' 0 --allow-run
parity '$(printf "one\ntwo\n")' 0 --allow-run
parity '([files] => $(printf "[%s]" $files))[["a b", "c"]]' 0 --allow-run
parity 'map[([x] => $(printf "%s" $x)) ["a", "b"]]' 0 --allow-run
parity '([f] => str[f["a"] f["b"]])[([x] => $(printf "%s" $x))]' 0 --allow-run
parity '$(printf "%s" $(printf nested))' 0 --allow-run
parity '([files] => $(printf "[%s]" $files))[concat[["a b"] ["c"]]]' 0 --allow-run
parity '$(printf "%s" ${"a" |> uppercase})' 0 --allow-run
parity '"$(printf literal)"' 0

test-step "capabilities, exit failures, invalid encoding, capture overflow"
parity '$(printf abc)' 0 --allow-run --capture-limit 3
parity '$(printf abcd)' 1 --allow-run --capture-limit=3
grep -q CAPTURE_LIMIT "$work/native.err"
grep -q CAPTURE_LIMIT "$work/wasm.err"
parity 'str[$(printf abc) $(printf def)]' 0 --allow-run --capture-limit=3
parity '$(printf "%s" $(printf abcd))' 1 --allow-run --capture-limit=3
parity '$(printf "é")' 0 --allow-run --capture-limit=2
parity '$(printf "é")' 1 --allow-run --capture-limit=1
parity '$(head -c 1048577 /dev/zero)' 0 --allow-run --capture-limit=1048577
for invalid in 0 -1 nope 999999999999999999999999 ''; do
	parity '$(printf unused)' 2 "--capture-limit=$invalid"
done

test-step "eager bindings inherit the invocation capture limit"
printf '%s\n' 'value := $(printf abcd)' 'out![value]' >"$work/definition.kash"
for limit in 3 4; do
	set +e
	"$CLI_BIN" --allow-run --capture-limit="$limit" -f "$work/definition.kash" >"$work/native.out" 2>"$work/native.err"
	native_status=$?
	node "$wasm_wrapper" --allow-run --capture-limit="$limit" -f "$work/definition.kash" >"$work/wasm.out" 2>"$work/wasm.err"
	wasm_status=$?
	set -e
	if [ "$limit" = 3 ]; then expected=1; else expected=0; fi
	if [ "$native_status" = "$expected" ] && [ "$wasm_status" = "$expected" ] && cmp -s "$work/native.out" "$work/wasm.out"; then
		test-ok "definition capture limit $limit"
	else
		test-fail "definition capture policy differs"
	fi
	if [ "$limit" = 3 ]; then
		grep -q CAPTURE_LIMIT "$work/native.err"
		grep -q CAPTURE_LIMIT "$work/wasm.err"
	fi
done
parity '$(printf denied)' 1
parity '$(sh -c "printf live >&2; exit 7")' 7 --allow-run
grep -q live "$work/native.err"
grep -q live "$work/wasm.err"
parity '$(printf "\\377")' 1 --allow-run
parity '$(head -c 1048577 /dev/zero)' 1 --allow-run
parity '$(no-such-executable-kash)' 1 --allow-run
parity '$(printf denied)' 1 --allow-run="$work"
parity '$(kame-test-printf granted)' 0 --allow-run --tool kame-test-printf=/usr/bin/printf
parity '$(kame-test-printf denied)' 1 --allow-run=/usr/bin --tool kame-test-printf=/usr/bin/printf
grep -q CAP_DENIED "$work/native.err"
grep -q CAP_DENIED "$work/wasm.err"
parity '$(/usr/bin/printf granted)' 0 --allow-run=/usr/bin

test-step "neither backend implicitly treats executable text as shell code"
printf '%s\n' 'printf unwanted-shell-fallback' >"$work/no-shebang"
chmod +x "$work/no-shebang"
parity "\$($work/no-shebang)" 1 --allow-run

test-step "AST and formatter parity with nested substitutions"
printf '%s\n' 'str[$(printf "%s" ${project.name}) [$(printf $str["a" "b"])]]' >"$work/expression.km"
for command in parse fmt; do
	"$CLI_BIN" do "$command" --lang expr "$work/expression.km" >"$work/native.out"
	node "$wasm_wrapper" do "$command" --lang expr "$work/expression.km" >"$work/wasm.out"
	if cmp -s "$work/native.out" "$work/wasm.out"; then test-ok "$command parity"; else test-fail "$command parity"; fi
done

test-end
