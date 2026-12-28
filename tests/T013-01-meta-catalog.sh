#!/usr/bin/env bash
# Spec: docs/spec/013-tests.md — Test catalog
# Spec: docs/spec/013-tests.md — T013-01-meta-catalog
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T013-01 test catalog consistency"

test-step "every test script is catalogued"
catalog="$CLI_ROOT/tests/CATALOG.tsv"
if [ -f "$catalog" ]; then
	test-ok "catalog exists"
else
	test-fail "missing catalog: $catalog"
	exit 1
fi

test-step "catalog names follow T<spec>-<seq>-<category>-<topic>.sh or .tear.ts"
while IFS=$'\t' read -r file spec category covers; do
	if [ -z "$file" ] || [ "${file#\#}" != "$file" ]; then
		continue
	fi
	if printf '%s' "$file" | grep -Eq '^tests/T[0-9]{3}-[0-9]{2}-(host|lang|eval|runtime|lib|cache|cli|diag|streams|meta|patterns|wasm|dist|kash)-[a-z0-9-]+\.(sh|tear\.ts)$'; then
		test-ok "name $(basename "$file")"
	else
		test-fail "invalid catalog name: $file"
	fi
	if [ "${file#tests/T$spec-}" != "$file" ]; then
		test-ok "spec prefix $spec"
	else
		test-fail "$file does not match spec $spec"
	fi
	basename=${file##*/}
	category_tail=${basename#*-}
	category_tail=${category_tail#*-}
	filename_category=${category_tail%%-*}
	if [ "$category" = "$filename_category" ]; then
		test-ok "category $category"
	else
		test-fail "$file category $category does not match $filename_category"
	fi
	if [ -n "$covers" ]; then
		test-ok "coverage text present"
	else
		test-fail "$file has no coverage text"
	fi
	if [ -f "$CLI_ROOT/$file" ]; then
		test-ok "file exists"
	else
		test-fail "catalogued file missing: $file"
	fi
done <"$catalog"

test-step "catalog test identifiers are unique"
duplicates=$(awk -F '\t' '!/^#/ && NF { n=split($1, path, "/"); split(path[n], part, "-"); print part[1] "-" part[2] }' "$catalog" | sort | uniq -d)
if [ -z "$duplicates" ]; then
	test-ok "unique spec-sequence identifiers and filenames"
else
	test-fail "duplicate test identifiers: $duplicates"
fi

test-step "every test script has a catalog row"
missing=0
for test_file in "$CLI_ROOT"/tests/T*.sh "$CLI_ROOT"/tests/T*.tear.ts; do
	relative="tests/$(basename "$test_file")"
	if grep -q "^$relative	" "$catalog"; then
		continue
	fi
	test-fail "not catalogued: $relative"
	missing=1
done
if [ "$missing" = 0 ]; then
	test-ok "no uncatalogued tests"
fi

test-end
