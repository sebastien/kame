#!/usr/bin/env bash
# Spec: docs/spec/009-cli.md — Expression
# Spec: docs/spec/005-evaluation.md — Arguments
# Spec: docs/spec/013-tests.md — T005-04-eval-args
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T005-04 expression arguments and input sources"

test-step "toolchain and binary"
cli_require_tools
cli_build

test-step "arguments after -- are available as args"
cli_run -- do run --lang expr -c 'join["-" args]' -- a b c
cli_expect_status 0
cli_expect_stdout '"a-b-c"'

cli_run -- do run --lang expr -c 'json[count[args]]' -- a b c
cli_expect_status 0
cli_expect_stdout '"3"'

cli_run -- do run --lang expr -c 'first[args]' -- first second
cli_expect_status 0
cli_expect_stdout '"first"'

cli_run -- do run --lang expr -c 'args[1]' -- first second
cli_expect_status 0
cli_expect_stdout '"second"'

test-step "no arguments yields an empty argument list"
cli_run -- do run --lang expr -c 'join["-" args]'
cli_expect_status 0
cli_expect_stdout '""'
cli_expect_stderr_empty

cli_run -- do run --lang expr -c 'count[args]'
cli_expect_status 0
cli_expect_stdout '0'

test-step "expression read from stdin"
printf 'join["" ["x", "y"]]' >expression.km
cli_run --stdin expression.km -- do run --lang expr -
cli_expect_status 0
cli_expect_stdout '"xy"'
cli_expect_stderr_empty

test-step "expression read from a file"
cli_run -- do run --lang expr expression.km
cli_expect_status 0
cli_expect_stdout '"xy"'

test-step "cwd is available to path operations"
mkdir -p work
cli_run -- do run --lang expr -C work -c 'abspath["."]'
cli_expect_status 0
if [ "$(cat "$CLI_OUT")" = "\"$PWD/work\"" ]; then
	test-ok "abspath resolved against -C"
else
	test-fail "abspath was $(cat "$CLI_OUT"), wanted $PWD/work"
fi

test-step "ordered source inputs and missing values"
cli_run -- do run --lang expr -c 'list[1]' expression.km
cli_expect_status 0
cli_expect_stdout '"xy"'

cli_run -- do run --lang expr -c
cli_expect_status 2
cli_expect_stderr_contains 'OPT_NO_VALUE'

cli_run -- do run --lang expr --bogus
cli_expect_status 2
cli_expect_stderr_contains 'OPT_UNKNOWN'

test-end
