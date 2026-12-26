#!/usr/bin/env bash
# Spec: docs/spec/010-wasm.md — JavaScript CLI wrapper
# Spec: docs/spec/013-tests.md — T010-06-wasm-cli
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"

test-start "T010-06 wasm JavaScript CLI"
cd "$CLI_ROOT"

test-step "build artifacts"
if [ "${KAME_TEST_SKIP_BUILD:-0}" != 1 ]; then make dist-wasm >/dev/null; fi
cli_build

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

run() {
	set +e
	node "$CLI_ROOT/dist/kame.js" "$@" >"$work/out" 2>"$work/err"
	status=$?
	set -e
}

test-step "conditional discovery uses each authoring directory"
mkdir -p "$work/selection/modules"
cat >"$work/selection/Kamefile" <<'EOF'
include ./modules/config.km
def one paths
	let total = count paths
	return total == 1
if (one PARTS) and (one (files ${module/dir}/modules/p*.km))
	include ./modules/part.km
EOF
echo 'PARTS = files ${module/dir}/p*.km' >"$work/selection/modules/config.km"
echo 'task selected' >"$work/selection/modules/part.km"
run do plan -C "$work/selection" selected
if [ "$status" = 0 ]; then test-ok "file-backed predicate and definition"; else test-fail "conditional discovery"; cat "$work/err"; fi

test-step "-C resolves relative explicit files in both option orders"
mkdir -p "$work/project"
cat > "$work/project/Makefile.km" <<'EOF'
task default
	(out! "directory-ok\n")
EOF
for args in first last absolute discover plan; do
	case "$args" in
	first) invocation=(-C "$work/project" -f Makefile.km default) ;;
	last) invocation=(-f Makefile.km -C "$work/project" default) ;;
	absolute) invocation=(-C "$work/project" -f "$work/project/Makefile.km" default) ;;
	discover) invocation=(-C "$work/project" default) ;;
	plan) invocation=(do plan -C "$work/project" -f Makefile.km default) ;;
	esac
	run "${invocation[@]}"
	wasm_status=$status
	cp "$work/out" "$work/wasm-directory.out"
	set +e
	"$CLI_BIN" "${invocation[@]}" >"$work/native-directory.out" 2>"$work/native-directory.err"
	native_status=$?
	set -e
	if [ "$wasm_status" = 0 ] && [ "$native_status" = 0 ] && cmp -s "$work/wasm-directory.out" "$work/native-directory.out"; then
		test-ok "directory source parity: $args"
	else
		test-fail "directory source parity: $args wasm=$wasm_status native=$native_status"
	fi
done

test-step "misplaced typed inspection options cannot run build targets"
cat >"$work/project/Makefile.km" <<'EOF'
NAME = 0
task do
	touch ./misexecuted
task plan
	touch ./misexecuted
EOF
for option in '--define NAME=1 do plan' '-f Makefile.km do plan' '--set NAME=1 do plan' '--set=NAME=1 do plan' '--set NAME=1 --set=NAME=2 do plan' '--set NAME=1 do -j 2 plan' 'do plan --set NAME=1' 'do plan --set NAME=1 --'; do
	read -r -a set_args <<<"$option"
	for runner in wasm native; do
		rm -f "$work/project/misexecuted"
		if [ "$runner" = wasm ]; then run -C "$work/project" "${set_args[@]}"; else
			set +e
			"$CLI_BIN" -C "$work/project" "${set_args[@]}" >"$work/out" 2>"$work/err"
			status=$?
			set -e
		fi
		if [ "$status" = 2 ] && grep -q OPT_CONFLICT "$work/err" && [ ! -e "$work/project/misexecuted" ]; then
			test-ok "$runner rejects $option before recipes"
		else
			test-fail "$runner accepted $option or ran a target (status=$status)"
		fi
	done
done

for runner in wasm native; do
	for mode in inspection literal; do
		rm -f "$work/project/misexecuted"
		if [ "$mode" = inspection ]; then
			invocation=(do plan -C "$work/project" --set NAME=1 do plan)
		else
			invocation=(-C "$work/project" --set NAME=1 -- do plan)
		fi
		if [ "$runner" = wasm ]; then run "${invocation[@]}"; else
			set +e
			"$CLI_BIN" "${invocation[@]}" >"$work/out" 2>"$work/err"
			status=$?
			set -e
		fi
		if [ "$status" = 0 ] && { { [ "$mode" = inspection ] && [ ! -e "$work/project/misexecuted" ]; } || { [ "$mode" = literal ] && [ -e "$work/project/misexecuted" ]; }; }; then
			test-ok "$runner preserves $mode target selection"
		else
			test-fail "$runner changed $mode target selection (status=$status)"
		fi
	done
done

test-step "the module carries its identity"
for flag in --version -V; do
	KAME_VERSION=label-only run "$flag"
	if [ "$status" = 0 ] && [ ! -s "$work/err" ] && grep -Eq "^kame $(<"$CLI_ROOT/VERSION") \([^;]*; [^;]*; release; Blood\)$" "$work/out"; then
		test-ok "$flag prints the version of the module, not of a selector"
	else
		test-fail "$flag: status=$status out=$(cat "$work/out") err=$(cat "$work/err")"
	fi
done
run --json --version
if [ "$status" = 0 ] && [ ! -s "$work/err" ] && jq -e '.schema == 1 and .type == "version" and .runtime == "Blood"' "$work/out" >/dev/null; then
	test-ok "version JSON names the runtime"
else
	test-fail "version JSON: status=$status out=$(cat "$work/out") err=$(cat "$work/err")"
fi

test-step "the wrapper finds the module next to it, under another name too"
mkdir -p "$work/pair" && printf '{"type":"commonjs"}\n' >"$work/pair/package.json"
cp "$CLI_ROOT/dist/kame.js" "$work/pair/kame.mjs" && cp "$CLI_ROOT/dist/kame.wasm" "$work/pair/"
if node "$work/pair/kame.mjs" --version >"$work/out" 2>"$work/err"; then test-ok "a renamed pair runs"; else test-fail "renamed pair: $(cat "$work/err")"; fi
if KAME_WASM="$work/missing.wasm" node "$work/pair/kame.mjs" --version >"$work/out" 2>"$work/err"; then test-fail "KAME_WASM was not used"; else test-ok "KAME_WASM selects the module"; fi

test-step "help prints usage"
run --help
if [ "$status" = 0 ] && [ -s "$work/out" ]; then
	test-ok "--help prints usage and exits 0"
else
	test-fail "--help: status=$status"
fi

test-step "CLI starts when invoked through an npm-style bin symlink"
ln -s "$CLI_ROOT/dist/kame.js" "$work/kame"
node "$work/kame" --version >"$work/out" 2>"$work/err"
if grep -Eq "^kame $(cat "$CLI_ROOT/VERSION") \(.*; Blood\)$" "$work/out" && [ ! -s "$work/err" ]; then
	test-ok "main-module detection follows the bin symlink"
else
	test-fail "bin symlink invocation: out=$(cat "$work/out") err=$(cat "$work/err")"
fi

test-step "do run --lang expr matches native output byte-for-byte"
for expression in '(count [1, 2, 3])' '(join ":" ["a", "b"])' '(uppercase "kame")' '((a => out! "hello" a) 10)' '(out! "generated")'; do
	node "$CLI_ROOT/dist/kame.js" do run --lang expr -c "$expression" >"$work/wasm.out"
	"$CLI_BIN" do run --lang expr -c "$expression" >"$work/native.out"
	if cmp -s "$work/wasm.out" "$work/native.out"; then
		test-ok "parity: $expression"
	else
		test-fail "parity: $expression (wasm=$(cat "$work/wasm.out") native=$(cat "$work/native.out"))"
	fi
done
run do run --lang expr -c '(err! "notice")'
wasm_status=$status
cp "$work/out" "$work/wasm.err-effect.out"
cp "$work/err" "$work/wasm.err-effect.err"
"$CLI_BIN" do run --lang expr -c '(err! "notice")' >"$work/native.err-effect.out" 2>"$work/native.err-effect.err"
if [ "$wasm_status" = 0 ] && cmp -s "$work/wasm.err-effect.out" "$work/native.err-effect.out" && cmp -s "$work/wasm.err-effect.err" "$work/native.err-effect.err"; then
	test-ok "parity: err preserves stdout and stderr"
else
	test-fail "err parity: wasm-out=$(cat "$work/wasm.err-effect.out") wasm-err=$(cat "$work/wasm.err-effect.err") native-out=$(cat "$work/native.err-effect.out") native-err=$(cat "$work/native.err-effect.err")"
fi
printf '(join "-" ["wasm", "source"])\n' >"$work/expression.km"
node "$CLI_ROOT/dist/kame.js" do run --lang expr "$work/expression.km" >"$work/wasm.expr"
"$CLI_BIN" do run --lang expr "$work/expression.km" >"$work/native.expr"
if cmp -s "$work/wasm.expr" "$work/native.expr" && [ "$(cat "$work/wasm.expr")" = '"wasm-source"' ]; then
	test-ok "do run --lang expr FILE reads an expression file and matches native"
else
	test-fail "do run --lang expr FILE: wasm=$(cat "$work/wasm.expr") native=$(cat "$work/native.expr")"
fi

test-step "rule metadata selects the recipe shell on the wasm host"
cat >"$work/Shell.km" <<'EOF'
task shell-choice ; {shell: "./missing-shell"}
	echo should-not-run
EOF
run -C "$work" -f "$work/Shell.km" shell-choice
if [ "$status" = 1 ] && grep -q 'missing-shell' "$work/err" && ! grep -q should-not-run "$work/out"; then
	test-ok "recipe execution uses the selected shell"
else
	test-fail "selected shell ignored: status=$status out=$(cat "$work/out") err=$(cat "$work/err")"
fi

test-step "capability grants are denied by default"
run do run --lang expr -c '(read "VERSION")'
if [ "$status" = 1 ] && [ ! -s "$work/out" ] && grep -q 'CAP_DENIED' "$work/err"; then
	test-ok "read without --allow-read is denied"
else
	test-fail "read was not denied: status=$status out=$(cat "$work/out") err=$(cat "$work/err")"
fi
run do run --lang expr --allow-read -c '(read "VERSION")'
if [ "$status" = 0 ] && [ "$(cat "$work/out")" = "$(cat "$CLI_ROOT/VERSION")" ]; then
	test-ok "read with --allow-read succeeds"
else
	test-fail "read with grant failed: status=$status out=$(cat "$work/out")"
fi
run do run --lang expr --allow-run -c '(sh! "printf run-ok")'
if [ "$status" = 0 ] && [ "$(cat "$work/out")" = '{status: 0, stdout: run-ok, stderr: , signal: 0, effectiveStatus: 0, effectiveSignal: 0}' ]; then
	test-ok "shell with --allow-run succeeds"
else
	test-fail "shell with grant failed: status=$status out=$(cat "$work/out")"
fi

test-step "unsupported work and usage errors use the right status"
run do nope
if [ "$status" = 2 ] && grep -q 'CMD_UNKNOWN' "$work/err"; then
	test-ok "unknown command exits 2"
else
	test-fail "unknown command: status=$status"
fi
run --nope
if [ "$status" = 2 ] && grep -q 'OPT_UNKNOWN' "$work/err"; then
	test-ok "unknown option exits 2"
else
	test-fail "unknown option: status=$status"
fi

test-end
