#!/bin/sh
# Checks the main paths of a native Kame on any Unix, macOS included: the CLI
# suites need GNU tools and Linux.
#
#   src/sh/smoke-native.sh [KAME]
set -eu
unset CDPATH
kame=${1:-dist/kame}
kame=$(cd "$(dirname "$kame")" && pwd)/$(basename "$kame")
work=$(mktemp -d)
work=$(cd "$work" && pwd -P)
watcher=
trap '[ -z "$watcher" ] || kill "$watcher" 2>/dev/null || :; rm -rf "$work"' EXIT
cd "$work"
failed=0

# check NAME EXPECTED ACTUAL
check() {
	if [ "$2" = "$3" ]; then
		printf 'ok    %s\n' "$1"
	else
		printf 'FAIL  %s\n  expected: %s\n  actual:   %s\n' "$1" "$2" "$3"
		failed=$((failed + 1))
	fi
}
status() { if "$@" </dev/null >out.log 2>&1; then echo 0; else echo "$?"; fi; }
# Waits up to ten seconds until FILE holds TEXT.
wait_for() {
	n=0
	while [ "$n" -lt 100 ] && [ "$(cat "$1" 2>/dev/null)" != "$2" ]; do
		sleep 0.1
		n=$((n + 1))
	done
	cat "$1" 2>/dev/null || :
}

mkdir src
for n in 1 2 3 4 5 6 7 8; do echo "part $n" >"src/$n.txt"; done
cat >Kamefile <<'KAME'
all : ./out/all.txt

./out/{n:*}.up : ./src/{n:*}.txt
	$ echo ran >> ./runs.log
	$ tr a-z A-Z < $inputs[0] > $outputs[0]

./out/all.txt : ./out/1.up ./out/2.up ./out/3.up ./out/4.up ./out/5.up ./out/6.up ./out/7.up ./out/8.up
	$ cat $inputs > $outputs[0]

fails :
	$ sh -c "exit 3"

shell : ; {shell = "sh"}
	printf '%s' "$((6 * 7))" > shell.txt

builtin : ; {shell = "kash"}
	x := join["-" ["a", "b"]]
	$ printf %s $x > ./builtin.txt

slow :
	$ sleep 30.71
KAME

check "a parallel build succeeds" 0 "$(status "$kame" -j 4 all)"
[ "$failed" = 0 ] || cat out.log
check "outputs are complete" "$(cat src/*.txt | tr a-z A-Z)" "$(cat out/all.txt 2>/dev/null)"
check "each rule ran once" 8 "$(wc -l <runs.log | tr -d ' ')"
check "a second build succeeds" 0 "$(status "$kame" all)"
check "a second build runs nothing" 8 "$(wc -l <runs.log | tr -d ' ')"
echo changed >src/3.txt
check "a build after a change succeeds" 0 "$(status "$kame" all)"
check "only the changed part ran" 9 "$(wc -l <runs.log | tr -d ' ')"
check "a failing recipe fails the build" 1 "$(status "$kame" fails)"
check "a foreign shell runs" "0 42" "$(status "$kame" shell) $(cat shell.txt 2>/dev/null)"
check "the built-in shell runs" "0 a-b" "$(status "$kame" builtin) $(cat builtin.txt 2>/dev/null)"
started=$(date +%s)
check "a time limit stops a recipe" 1 "$(status "$kame" --timeout 500 slow)"
check "the time limit is prompt" yes "$([ $(($(date +%s) - started)) -lt 10 ] && echo yes || echo no)"

ln -s "$kame" kash
kash() { ./kash -c "$1" </dev/null 2>&1 || echo "exit $?"; }
check "a pipeline" 3 "$(kash '$ printf "c\na\nb\n" | sort | wc -l | tr -d " "')"
check "a capture" "<hi>" "$(kash 'x := line[$(echo hi)]
$ echo "<${x}>"')"
check "much output through a pipe" 1048576 "$(kash '$ head -c 1048576 /dev/zero | cat | wc -c | tr -d " "')"
check "a reduction over a list" "sum 6" "$(kash 'n := reduce[([a b] => add[a b]) 0 [1, 2, 3]]
$ echo sum $n')"

# A shell starts background programs with SIGINT ignored, and macOS drops ignored
# signals. Ctrl-C in a terminal is not ignored, so give it its usual effect.
background() { exec perl -e '$SIG{INT} = "DEFAULT"; exec @ARGV or die' "$@" </dev/null >background.log 2>&1; }
# Some shells leave a program that ended as a zombie until they wait for it.
running() { case "$(ps -o stat= -p "$watcher" 2>/dev/null)" in '' | Z*) return 1 ;; esac; }
# Waits up to ten seconds for the program in the background to end.
ended() {
	n=0
	while running && [ "$n" -lt 100 ]; do
		sleep 0.1
		n=$((n + 1))
	done
	if running; then
		cat background.log >&2
		kill -9 "$watcher"
		echo no
	else echo yes; fi
}

background "$kame" --watch all &
watcher=$!
sleep 2
echo again >src/1.txt
wait_for out/1.up AGAIN >/dev/null
check "watching rebuilds" AGAIN "$(cat out/1.up)"
kill -INT "$watcher"
check "an interrupt ends watching" yes "$(ended)"
for signal in INT TERM; do
	background "$kame" slow &
	watcher=$!
	sleep 1
	kill -"$signal" "$watcher"
	check "SIG$signal ends a build" yes "$(ended)"
	check "SIG$signal ends its recipe" "" "$(pgrep -f '^sleep 30.71$' || :)"
done
watcher=

mkdir services
cat >services/Kamefile <<'KAME'
service web : ; {shell = "sh", stop = {grace-ms = 100}}
	exec sleep 40.71

default : web
	$ true
KAME
started=$(date +%s)
check "a build with a service succeeds" 0 "$(status "$kame" -C services)"
check "the service stops with the build" "yes " "$([ $(($(date +%s) - started)) -lt 20 ] && echo yes || echo no) $(pgrep -f '^sleep 40.71$' || :)"
started=$(date +%s)
check "a silent stage ends when its reader left" ready "$(kash 'numbers[] =
	out!["ready\n"]
	while true
		yield 42
$ numbers[] | head -n 1')"
check "it ends at once" yes "$([ $(($(date +%s) - started)) -lt 20 ] && echo yes || echo no)"

mkdir plain
printf './made : ./source\n\t$ cp $inputs[0] $outputs[0]\n' >plain/Kamefile
echo x >plain/source
check "a plain rule builds" "0 x" "$(status "$kame" -C plain ./made) $(cat plain/made 2>/dev/null)"
check "clean succeeds" 0 "$(status "$kame" -C plain "do" clean)"
check "clean removes outputs only" "Kamefile source" "$(cd plain && echo *)"

[ "$failed" = 0 ] || {
	printf '%s failed\n' "$failed"
	exit 1
}
