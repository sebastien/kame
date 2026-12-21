#!/usr/bin/env bash
# Spec: docs/spec/009-cli.md — Plan
# Spec: docs/spec/006-runtime.md — Planning
# Spec: docs/spec/037-build-inspection.md — External file roots
# Spec: docs/spec/013-tests.md — T009-05-cli-plan
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/lib-bootstrap.sh"

test-start "T009-05 CLI plan inspection"

test-step "toolchain and binary"
cli_require_tools
cli_build

fixture_copy plan plan

test-step "plan emits a schema-2 graph and runs nothing"
(
	cd plan
	cli_run -- do plan --json ./artifact.txt
	cli_expect_status 0
	cli_expect_jsonl "$CLI_OUT"
	cli_expect_json_query "$CLI_OUT" '.schema' '2'
	cli_expect_json_query "$CLI_OUT" '.type' 'plan'
	cli_expect_json_query "$CLI_OUT" '.targets[0]' './artifact.txt'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("input")) | select(.roles | index("configuration") | not) | .display] | join(",")' './input.txt'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("artifact")) | .display] | join(",")' './artifact.txt'
	cli_expect_json_query "$CLI_OUT" '.producers[0].captures | length' '0'
	cli_expect_json_query "$CLI_OUT" '.producers[0].freshness' 'unknown'
	cli_expect_json_query "$CLI_OUT" '.producers[0].rule.start | type' 'number'
	cli_expect_stderr_empty
	cli_expect_no_file ./runs.log
)

test-step "plan renders capture bindings for template targets"
(
	cd plan
	cli_run -- do plan --json ./capture-one.o
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].captures[0].name' 'name'
	cli_expect_json_query "$CLI_OUT" '.producers[0].captures[0].value' 'one'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("input")) | select(.roles | index("configuration") | not) | .display] | join(",")' './src/one.c'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("artifact")) | .display] | join(",")' './capture-one.o'
)

test-step "plan describes a task and its dependency"
(
	cd plan
	cli_run -- do plan --json default
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].outputs | length' '0'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("artifact")) | .display] | join(",")' './artifact.txt'
)

test-step "plan reports unknown freshness when the body may discover dependencies"
(
	cd plan
	cli_run -- do plan --json ./dynamic.out
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].freshness' 'unknown'
	cli_expect_json_query "$CLI_OUT" '.deferred | map(.reason) | join(",")' 'runtime-discovery'
)

test-step "plan does not infer body-less rule freshness from output timestamps"
(
	cd plan
	cli_run -- do plan --json ./static.out
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].freshness' 'unknown'
	cli_expect_no_file ./static.out

	printf 'result' >./static.out
	set_mtime ./static.out 2000000000
	cli_run -- do plan --json ./static.out
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].freshness' 'unknown'

	set_mtime ./static.out 1000000000
	cli_run -- do plan --json ./static.out
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.producers[0].freshness' 'unknown'
)

test-step "plan accepts multiple targets"
(
	cd plan
	cli_run -- do plan --json ./artifact.txt ./capture-one.o
	cli_expect_status 0
	cli_expect_jsonl "$CLI_OUT"
	if [ "$(jq -s -r 'length == 1 and (.[0].targets | join(",") == "./artifact.txt,./capture-one.o")' "$CLI_OUT")" = "true" ]; then
		test-ok "one shared graph in target order"
	else
		test-fail "plan targets were not emitted in order"
	fi
)

test-step "plan selects the default target when none is given"
(
	cd plan
	cli_run -- do plan --json
	cli_expect_status 0
	cli_expect_json_query "$CLI_OUT" '.targets[0]' 'default'
	cli_expect_json_query "$CLI_OUT" '.producers[0].outputs | length' '0'
	cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.roles | index("artifact")) | .display] | join(",")' './artifact.txt'
	cli_expect_stderr_empty
)

test-step "misplaced plan options cannot select build mode"
(
	mkdir inspection-guard
	cat >inspection-guard/Makefile.km <<'EOF'
NAME = 0
task do
	touch ./misexecuted
task plan
	touch ./misexecuted
EOF
	for option in '--define NAME=1' '-f Makefile.km' '--set NAME=1' '--set=NAME=1' '--set NAME=1 --set=NAME=2'; do
		read -r -a set_args <<<"$option"
		cli_run -- -C inspection-guard "${set_args[@]}" do plan
		cli_expect_status 2
		cli_expect_stderr_contains "OPT_CONFLICT" "kame do plan --set NAME=VALUE TARGET"
		cli_expect_no_file inspection-guard/misexecuted
		(
			cd inspection-guard
			cli_run -- "${set_args[@]}" do plan
			cli_expect_status 2
			cli_expect_stderr_contains "OPT_CONFLICT"
			cli_expect_no_file ./misexecuted
		)
	done
	for ordering in '--set NAME=1 do -j 2 plan' 'do plan --set NAME=1' 'do plan --set NAME=1 --'; do
		read -r -a invocation <<<"$ordering"
		cli_run -- -C inspection-guard "${invocation[@]}"
		cli_expect_status 2
		cli_expect_stderr_contains "OPT_CONFLICT"
		cli_expect_no_file inspection-guard/misexecuted
	done
	cli_run -- do plan -C inspection-guard --set NAME=1 do plan
	cli_expect_status 0
	cli_expect_no_file inspection-guard/misexecuted
	cli_run -- -C inspection-guard --set NAME=1 -- do plan
	cli_expect_status 0
	cli_expect_file inspection-guard/misexecuted
)

test-step "plan without a default fails with the available targets"
cli_run -- do plan -c 'task first'
cli_expect_status 1
cli_expect_stdout_empty
cli_expect_stderr_contains "TGT_NO_DEFAULT" "available targets: first"

cli_run -- do plan --json -c 'task first'
cli_expect_status 1
cli_expect_stderr_empty
cli_expect_json_query "$CLI_OUT" '.type' 'diagnostic'
cli_expect_json_query "$CLI_OUT" '.diagnostic.code' 'TGT_NO_DEFAULT'
cli_expect_json_query "$CLI_OUT" '.diagnostic.notes[0]' 'available targets: first'

test-step "plan accepts existing and missing external file roots without effects"
(
	cd plan
	for target in ./input.txt input.txt ./nope.txt nope.txt; do
		cli_run -- do plan --json "$target"
		cli_expect_status 0
		cli_expect_jsonl "$CLI_OUT"
		cli_expect_json_query "$CLI_OUT" '.type' 'plan'
		cli_expect_json_query "$CLI_OUT" '.targets[0]' "./${target#./}"
		cli_expect_json_query "$CLI_OUT" '[.resources[] | select(.root)] | length' '1'
		cli_expect_json_query "$CLI_OUT" '.resources[0].key.kind' 'file'
		cli_expect_json_query "$CLI_OUT" '.resources[0].key.name' "$PWD/${target#./}"
		cli_expect_json_query "$CLI_OUT" '.resources[0].roles | join(",")' 'input'
		cli_expect_json_query "$CLI_OUT" '[.producers, .dependencies, .stages] | map(length) | join(",")' '0,0,0'
		cli_expect_stderr_empty
	done
	cli_expect_no_file ./nope.txt
	cli_expect_no_file ./runs.log
	cli_expect_no_file ./.kame
)

test-step "plan reports unknown logical roots as errors"
(
	cd plan
	cli_run -- do plan unknown
	cli_expect_status 1
	cli_expect_stdout_empty
	cli_expect_stderr_contains "TGT_NO_RULE"

	cli_run -- do plan --json unknown
	cli_expect_status 1
	cli_expect_jsonl "$CLI_OUT"
	cli_expect_stderr_empty
	cli_expect_json_query "$CLI_OUT" '.type' 'diagnostic'
	cli_expect_json_query "$CLI_OUT" '.diagnostic.code' 'TGT_NO_RULE'
	cli_expect_json_query "$CLI_OUT" '.diagnostic.severity' 'error'
)

test-end
