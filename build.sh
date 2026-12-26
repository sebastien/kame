#!/bin/sh
# Builds dist/kame and dist/kash with their version and revision.
# `build.sh --output FILE` writes the program to FILE instead.
# `build.sh --stamp COMMAND...` runs another build with both filled in.
set -eu
cd "$(dirname "$0")"
output=
case "${1:-}" in
--output) output=$2; shift 2 ;;
esac
# Builds fill in kame/version.blood while they run: one at a time.
mkdir -p build
if command -v flock >/dev/null 2>&1; then
	exec 9>build/.stamp.lock
	flock 9
fi
# Blood compiles one object at a time unless told otherwise.
: "${BLOOD_JOBS:=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1)}"
export BLOOD_JOBS
version=$(tr -d ' \t\r\n' <VERSION)
case "$version" in
'' | *[!0-9A-Za-z.-]*) echo "build.sh: invalid version in VERSION: $version" >&2; exit 1 ;;
esac
revision=$(git rev-parse --short=12 HEAD 2>/dev/null) ||
	revision=$(jj log --ignore-working-copy --no-graph -r @ -T 'commit_id.short(12)' 2>/dev/null) ||
	revision=unknown
stamp() {
	made=$(sed -e "s/^pub const VERSION: str = .*/pub const VERSION: str = \"$version\"/" \
		-e "s/^const REVISION: str = .*/const REVISION: str = \"$1\"/" \
		-e "s/^const BUILD_MODE: str = .*/const BUILD_MODE: str = \"$2\"/" kame/version.blood)
	printf '%s\n' "$made" >kame/version.blood
}
trap 'stamp unknown development' EXIT
trap 'exit 1' HUP INT TERM
stamp "$revision" release
if [ "${1:-}" = --stamp ]; then
	shift
	"$@" 9>&-
	exit
fi
if [ -n "$output" ]; then
	mkdir -p "$(dirname "$output")"
	blood build kame.main --release -o "$output.new" 9>&-
	mv -f "$output.new" "$output"
	exit
fi
mkdir -p dist
blood build kame.main --release -o dist/kame.new 9>&-
mv -f dist/kame.new dist/kame
ln -sf kame dist/kash
