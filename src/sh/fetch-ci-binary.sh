#!/bin/sh
# Downloads a native binary that CI built and tested for the checked-out commit.
#
#   src/sh/fetch-ci-binary.sh ARTIFACT OUTPUT
#
# Needs `gh`, and a successful run of ci.yml for a push of exactly this commit.
set -eu
artifact=$1
output=$2
die() {
	printf 'fetch-ci-binary: %s\n' "$1" >&2
	exit 1
}
command -v gh >/dev/null 2>&1 || die "the GitHub CLI (gh) is required to fetch $artifact"
revision=$(git rev-parse HEAD) || die "not in a git checkout"
[ -z "$(git status --porcelain -- kame reactive wasm workspace.blood VERSION)" ] ||
	die "the sources have uncommitted changes, which CI has not built"
run=$(gh run list --workflow ci.yml --event push --commit "$revision" --status success \
	--limit 1 --json databaseId --jq '.[0].databaseId // empty')
[ -n "$run" ] || die "no successful CI run for $revision: push that commit and wait for ci.yml"
made=$(mktemp -d)
trap 'rm -rf "$made"' EXIT
gh run download "$run" --name "$artifact" --dir "$made"
[ -s "$made/kame" ] || die "the artifact $artifact of run $run holds no kame"
mkdir -p "$(dirname "$output")"
# Artifacts do not keep permissions.
chmod 755 "$made/kame"
cp "$made/kame" "$output.new"
mv -f "$output.new" "$output"
