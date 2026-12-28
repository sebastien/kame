#!/usr/bin/env bash
# Spec: docs/spec/008-cache.md — Fingerprint, Invalidations
# Spec: docs/spec/013-tests.md — T008-03-cache-fingerprint
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T008-03 cache fingerprint invalidations"

test-step "toolchain and binary"
cli_require_tools
cli_build

mkdir -p fingerprint/globs

test-step "glob membership invalidates the record"
(
	cd fingerprint
	printf 'cached g :\n\t$ echo run >> runs.log\n\tout![str[count[wildcard[./globs/*]]]]\n' >Makefile.km
	cli_run -- g
	cli_expect_status 0
	cli_expect_stdout "0"
	cli_run -- g
	cli_expect_status 0
	if [ "$(run_count ./runs.log)" = 1 ]; then
		test-ok "second g run was a cache hit"
	else
		test-fail "second g run re-executed: $(run_count ./runs.log)"
	fi
	touch ./globs/new.txt
	cli_run -- g
	cli_expect_status 0
	cli_expect_stdout "1"
	if [ "$(run_count ./runs.log)" = 2 ]; then
		test-ok "glob membership invalidated the record"
	else
		test-fail "glob change runs: $(run_count ./runs.log)"
	fi
)

test-step "a bare dependency blocks cache commits"
(
	cd fingerprint
	printf 'cached outer : bare\n\t$ echo outer >> outer.log\n\tout!["outer\\n"]\nbare :\n\t$ true\n' >Makefile.km
	cli_run -- outer
	cli_expect_status 0
	cli_run -- outer
	cli_expect_status 0
	if [ "$(run_count ./outer.log)" = 2 ]; then
		test-ok "cached task with a bare dependency re-ran"
	else
		test-fail "outer runs: $(run_count ./outer.log)"
	fi
)

test-step "rule body changes invalidate the record"
(
	cd fingerprint
	printf 'cached body :\n\t$ echo run >> body.log\n\tout!["one\\n"]\n' >Makefile.km
	cli_run -- body
	cli_expect_status 0
	cli_run -- body
	cli_expect_status 0
	if [ "$(run_count ./body.log)" = 1 ]; then
		test-ok "unchanged body was a cache hit"
	else
		test-fail "unchanged body runs: $(run_count ./body.log)"
	fi
	printf 'cached body :\n\t$ echo run >> body.log\n\tout!["two"]\n' >Makefile.km
	cli_run -- body
	cli_expect_status 0
	cli_expect_stdout "two"
	if [ "$(run_count ./body.log)" = 2 ]; then
		test-ok "body change invalidated the record"
	else
		test-fail "body change runs: $(run_count ./body.log)"
	fi
)

test-step "template-named tasks are distinct instances"
(
	cd fingerprint
	printf 'cached run-{name} :\n\t$ echo "run-$name" >> names.log\n\tout!["ran\\n"]\n' >Makefile.km
	cli_run -- run-alpha
	cli_expect_status 0
	cli_run -- run-alpha
	cli_expect_status 0
	cli_run -- run-beta
	cli_expect_status 0
	cli_run -- run-beta
	cli_expect_status 0
	if [ "$(run_count ./names.log)" = 2 ]; then
		test-ok "one execution per template instance"
	else
		test-fail "template instances ran $(run_count ./names.log) times"
	fi
)

test-step "retry policy participates in the fingerprint"
(
	cd fingerprint
	printf 'cached retried :\n\t$ echo run >> retry.log\n\tout!["ok\\n"]\n' >Makefile.km
	cli_run -- --retry 0 retried
	cli_expect_status 0
	cli_run -- --retry 0 retried
	cli_expect_status 0
	if [ "$(run_count ./retry.log)" = 1 ]; then
		test-ok "unchanged retry policy was a cache hit"
	else
		test-fail "retry log after hit: $(run_count ./retry.log)"
	fi
	cli_run -- --retry 1 retried
	cli_expect_status 0
	if [ "$(run_count ./retry.log)" = 2 ]; then
		test-ok "retry policy change invalidated the record"
	else
		test-fail "retry change runs: $(run_count ./retry.log)"
	fi
)

test-end
