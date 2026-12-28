#!/usr/bin/env bash
# Spec: docs/spec/006-runtime.md — Scheduling, Rule Instances, Failure
# Spec: docs/spec/013-tests.md — T006-02-runtime-deps
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T006-02 runtime dependency scheduling"

test-step "toolchain and binary"
cli_require_tools
cli_build

test-step "a diamond executes its shared node once per root"
mkdir -p deps
(
	cd deps
	printf './shared :\n\t$ echo run >> runs.log\n\t$ touch $outputs[0]\n./a : ./shared\n\t$ touch $outputs[0]\n./b : ./shared\n\t$ touch $outputs[0]\n./top : ./a ./b\n\t$ touch $outputs[0]\n' >Makefile.km
	cli_run -- ./top
	cli_expect_status 0
	cli_expect_file ./top
	if [ "$(run_count ./runs.log)" = 1 ]; then
		test-ok "shared prerequisite executed once"
	else
		test-fail "shared runs: $(run_count ./runs.log)"
	fi
)

test-step "a failed dependency blocks its dependent's recipe"
fixture_copy errors deps-fail
(
	cd deps-fail
	cli_run -- --json ./direct.out
	cli_expect_status 1
	cli_expect_event "$CLI_OUT" target-failed '.target == "./dep-fails.out"'
	if grep -q 'dependent' "$CLI_OUT" "$CLI_ERR"; then
		test-fail "dependent recipe ran after its dependency failed"
	else
		test-ok "dependent recipe did not run"
	fi
	cli_expect_no_file ./direct.out
)

test-step "a missing declared input fails before execution"
(
	cd deps
	printf './missing.out : ./no-such-input.c\n\t$ cp $inputs[0] $outputs[0]\n' >Missing.km
	cli_run -- -f Missing.km ./missing.out
	cli_expect_status 1
	cli_expect_stderr_contains 'required input does not exist' 'no-such-input.c'
	cli_expect_no_file ./missing.out
)

test-step "independent roots continue when another root fails"
(
	mkdir mixed
	cd mixed
	printf './bad.out :\n\texit 4\n./good.out :\n\t$ echo good > $outputs[0]\n' >Makefile.km
	cli_run -- ./bad.out ./good.out
	cli_expect_status 1
	cli_expect_file ./good.out "good
"
	cli_expect_no_file ./bad.out
)

test-step "sibling outputs of one declaration share one execution"
(
	mkdir siblings
	cd siblings
	printf './a.o ./b.o :\n\t$ echo run >> sib.log\n\t$ touch $outputs\n' >Makefile.km
	cli_run -- ./a.o ./b.o
	cli_expect_status 0
	cli_expect_file ./a.o
	cli_expect_file ./b.o
	if [ "$(run_count ./sib.log)" = 1 ]; then
		test-ok "sibling outputs shared one execution"
	else
		test-fail "sibling executions: $(run_count ./sib.log)"
	fi
)

test-step "output parent directories are created before execution"
(
	cd deps
	printf './nested/deep/out.txt :\n\t$ printf built > $outputs[0]\n' >Nested.km
	cli_run -- -f Nested.km ./nested/deep/out.txt
	cli_expect_status 0
	cli_expect_file ./nested/deep/out.txt 'built'
)

test-end
