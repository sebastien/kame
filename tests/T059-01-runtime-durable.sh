#!/usr/bin/env bash
# Spec: docs/spec/059-durable-execution.md
set -euo pipefail
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"
test-start "T059-01 durable execution"
cli_require_tools
cli_build

if [[ $(uname) == Linux ]]; then
	mkdir durable
	cd durable
	cat >Kamefile <<'KM'
ingest : ./a ./b
./a : ./request ; {shell = "sh", replay = "safe", pool = "net", retry = {attempts = 1, statuses = [75], backoff-ms = 10}}
	echo try >> attempts
	test -f allow || exit 75
	cp request a
./b : ./request ; {shell = "sh", replay = "safe", pool = "net"}
	echo b >> visits
	cp request b
manual : ; {shell = "sh"}
	echo manual >> log
	test -f approve
recover : ; {shell = "sh", replay = "safe", retry = {attempts = 1}}
	echo started >> runs
	if test ! -f released; then echo ready > notice; read answer < release; fi
deadline : ; {shell = "sh", timeout-ms = 100, replay = "safe", retry = {attempts = 1, backoff-ms = 10}}
	echo timed >> timeouts
	sleep 5
parallel : left right independent
left : ; {shell = "sh", pool = "model"}
	mkdir exclusive || exit 1
	read message < sync
	rmdir exclusive
	echo done > ack
right : ; {shell = "sh", pool = "model"}
	mkdir exclusive || exit 1
	read message < sync
	rmdir exclusive
	echo done > ack
independent : ; {shell = "sh", pool = "net"}
	echo first > sync
	read answer < ack
	echo second > sync
	read answer < ack
cancel : ; {shell = "sh", replay = "safe", retry = {attempts = 1}}
	echo entered >> cancellations
	if test ! -f proceed; then echo ready > notice; sleep 60; fi
secret : ; {shell = "sh"}
	echo "$TOKEN"
status :
	$ echo ordinary
cooldown : ; {shell = "sh", replay = "safe", retry = {attempts = 1, statuses = [75], backoff-ms = 1500}}
	echo started >> starts
	test -f retry-now || exit 75
	echo ready > notice
	read answer < release
nospace : ; {shell = "sh"}
	touch unexpected
KM
	echo data > request
	test-step "dry run, pool validation and ordinary target names"
	"$KAME" --durable --pool net=1 -n ingest
	[[ ! -d .kame/runs && ! -e attempts ]]
	if "$KAME" --durable ingest 2>missing; then test-fail "missing pool accepted"; fi
	[[ ! -e attempts && ! -e visits ]]
	"$KAME" status | grep -q ordinary
	test-ok "no dry-run state or invalid starts"

	test-step "isolate failures and preserve exhausted budgets"
	if "$KAME" --durable -j 2 --pool net=1 ingest 2>first; then test-fail "expected failure"; fi
	id=$(awk '/^run / {print $2; exit}' first)
	[[ ${#id} == 32 && $(wc -l < attempts) == 2 && -f b ]]
	"$KAME" do status --json "$id" | grep -q '"state":"failed"'
	touch allow
	if "$KAME" do resume "$id" ingest; then test-fail "resume replenished budget"; fi
	[[ $(wc -l < attempts) == 2 ]]
	test-ok "independent success and bounded retries"

	test-step "recover a torn final frame, reusing completed output"
	printf 'torn' >> ".kame/runs/$id/journal"
	"$KAME" do retry --failed "$id" ingest
	"$KAME" do resume "$id" ingest
	[[ $(wc -l < attempts) == 3 && $(wc -l < visits) == 1 ]]
	cmp a request
	test-ok "retry reuses unaffected work"

	test-step "replace a declared input without changing size or mtime"
	rm allow a
	if "$KAME" --durable --pool net=1 ingest 2>first; then test-fail "expected failure"; fi
	id=$(awk '/^run / {print $2; exit}' first)
	touch -r request saved-time
	echo more > request
	touch -r saved-time request
	touch allow
	"$KAME" do resume "$id" ingest
	cmp request a
	cmp request b
	[[ $(wc -l < visits) == 2 ]]
	test-ok "changed inputs invalidate prior success and failure"

	test-step "status reads no project code or secrets"
	"$KAME" --durable --env TOKEN=sentinel-secret secret >output 2>first
	grep -q sentinel-secret output
	id=$(awk '/^run / {print $2; exit}' first)
	mv Kamefile saved
	echo 'invalid source {' >Kamefile
	"$KAME" do status --json "$id" >status.json
	grep -q '"state":"succeeded"' status.json
	if grep -r sentinel-secret ".kame/runs/$id" status.json; then test-fail "leaked secret"; fi
	mv saved Kamefile
	if "$KAME" do resume "$id" secret 2>mismatch; then test-fail "lost semantic options"; fi
	grep -q RUN_MISMATCH mismatch
	test-ok "journal and independent inspection exclude secrets"

	test-step "manual replay needs explicit authorization"
	if "$KAME" --durable manual 2>first; then test-fail "expected failure"; fi
	id=$(awk '/^run / {print $2; exit}' first)
	touch approve
	if "$KAME" do retry --failed "$id" manual; then test-fail "unexpected replay"; fi
	node=$("$KAME" do status "$id" | awk '$2 == "needs-review" { print $NF }')
	"$KAME" do retry --allow-replay "$node" "$id" manual
	if "$KAME" do retry --allow-replay "$node" "$id" manual; then test-fail "stale approval"; fi
	[[ $(wc -l < log) == 2 ]]
	test-ok "operator approved one replay"

	test-step "reject damaged frames and invalid run paths"
	printf 'damaged\n' >> ".kame/runs/$id/journal"
	if "$KAME" do status "$id"; then test-fail "accepted corrupt journal"; fi
	if "$KAME" do status ../; then test-fail "accepted invalid ID"; fi
	test-ok "inspection fails closed"

	test-step "a surviving recipe fences recovery when its writer dies"
	mkfifo notice release
	"$KAME" --durable recover 2>first >child-output &
	writer=$!
	read -r ready <notice
	id=$(awk '/^run / {print $2; exit}' first)
	"$KAME" do status --json "$id" | grep -q '"state":"active"'
	kill -KILL "$writer"
	wait "$writer" 2>/dev/null || true
	if "$KAME" do resume "$id" recover 2>busy; then test-fail "overlapping work"; fi
	grep -q RUN_BUSY busy
	touch released
	echo go >release
	# Wait for the orphan's lease through the same kernel lock namespace.
	python3 - ".kame/runs/$id/lock" <<'PY'
import fcntl, sys
with open(sys.argv[1], 'r+') as f:
    fcntl.lockf(f, fcntl.LOCK_EX)
PY
	"$KAME" do status "$id" | grep -q interrupted
	"$KAME" do resume "$id" recover
	[[ $(wc -l < runs) == 2 ]]
	test-ok "survivor released the lease before bounded replay"

	test-step "cancel and resume a foreground recipe"
	"$KAME" --durable cancel 2>first &
	writer=$!
	read -r ready <notice
	id=$(awk '/^run / {print $2; exit}' first)
	kill -TERM "$writer"
	if wait "$writer"; then test-fail "cancelled run returned success"; fi
	"$KAME" do status "$id" | grep -q "^$id cancelled"
	[[ $(wc -l < cancellations) == 1 ]]
	touch proceed
	"$KAME" do resume "$id" cancel
	[[ $(wc -l < cancellations) == 2 ]]
	test-ok "cancellation suspends retries until resumed"

	test-step "recover during backoff and arbitrate concurrent resumes"
	mkfifo events
	"$KAME" --durable --json cooldown >events &
	writer=$!
	while IFS= read -r event; do
		if [[ $event == *'"state":"backoff"'* ]]; then
			kill -KILL "$writer"
			break
		fi
	done <events
	wait "$writer" 2>/dev/null || true
	id=$(sed -n 's/.*"run":"\([^"]*\)".*/\1/p' <<<"$event")
	"$KAME" do status "$id" | grep -q ' backoff '
	touch retry-now
	"$KAME" do resume "$id" cooldown 2>resume &
	writer=$!
	read -r ready <notice
	if "$KAME" do resume "$id" cooldown 2>busy; then test-fail "second resume"; fi
	grep -q RUN_BUSY busy
	echo done >release
	wait "$writer"
	awk '$7 == "backoff" { deadline=$11 } $7 == "running" && $8 == 2 && $4 >= deadline { ok=1 } END { exit !(deadline && ok) }' ".kame/runs/$id/journal"
	[[ $(wc -l < starts) == 2 ]]
	mv ".kame/runs/$id/lock" original-lock
	"$KAME" do status "$id" | grep -q "^$id unknown"
	mv original-lock ".kame/runs/$id/lock"
	test-ok "deadline persisted and only one writer could dispatch"

	test-step "an unreadable run does not hide the others"
	mkdir -m 700 .kame/runs/0123456789abcdef0123456789abcdef
	"$KAME" do status >list
	grep -q "^0123456789abcdef0123456789abcdef unreadable" list
	grep -q "^$id " list
	"$KAME" do status --json | jq -e -s 'any(.[]; .run == "0123456789abcdef0123456789abcdef" and .state == "unreadable")' >/dev/null
	if "$KAME" do status 0123456789abcdef0123456789abcdef 2>/dev/null; then test-fail "unreadable run accepted"; fi
	rmdir .kame/runs/0123456789abcdef0123456789abcdef
	test-ok "the list names it and goes on"

	test-step "failed header commit cannot start a recipe"
	if (trap '' XFSZ; ulimit -f 0; "$KAME" --durable nospace >/dev/null 2>&1); then test-fail "write failure ignored"; fi
	[[ ! -e unexpected ]]
	test-ok "failed commit prevented dispatch"

	test-step "timeouts use the same finite budget"
	if "$KAME" --durable deadline 2>first; then test-fail "deadline ignored"; fi
	[[ $(wc -l < timeouts) == 2 ]]
	test-ok "deadline exhausted after two attempts"

	test-step "a saturated pool leaves other pools runnable"
	mkfifo sync ack
	"$KAME" --durable --pool model=1 --pool net=1 -j 2 parallel
	test-ok "both pools progressed"
fi
test-end
