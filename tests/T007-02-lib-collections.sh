#!/usr/bin/env bash
# Spec: docs/spec/007-library.md — Collection Operations
# Spec: docs/spec/013-tests.md — T007-02-lib-collections
set -euo pipefail

# shellcheck disable=SC1091
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/sh/lib-bootstrap.sh"

test-start "T007-02 library collection operations"

test-step "toolchain and binary"
cli_require_tools
cli_build

evaluates() { # EXPR EXPECTED
	cli_run -- do run --lang expr -c "$1"
	cli_expect_status 0 "$1"
	cli_expect_stdout "$2" "$1"
	cli_expect_stderr_empty
}

diag() { # EXPR CODE
	cli_run -- do run --lang expr -c "$1"
	cli_expect_status 1 "$1"
	cli_expect_stderr_contains "$2"
	cli_expect_printable "$CLI_ERR"
}

test-step "map preserves input order"
evaluates 'map[([x] => str[x]) [1, 2, 3]]' '["1", "2", "3"]'
evaluates 'map[([x] => str[x]) ["b", "a"]]' '["b", "a"]'
evaluates 'map[([x] => str[x]) []]' '[]'

test-step "map passes value then key when the callback declares it"
evaluates 'map[([value key] => [value, key]) ["a", "b"]]' '[["a", 0], ["b", 1]]'
diag 'map[([value key extra] => [value, key, extra]) ["a"]]' 'EXPR_INVALID'
evaluates 'map[([value key extra?=nil] => [value, key, extra]) ["a"]]' '[["a", 0, nil]]'
evaluates 'reduce[([acc item index?=10] => acc + item + index) 0 [1]]' '11'
evaluates 'flatmap[([value key] => [value, key]) ["a"]]' '["a", 0]'
evaluates 'filter[([value key] => key == 1) ["a", "b"]]' '["b"]'

test-step "map and filter keep records, passing field names as keys"
evaluates 'map[([value key] => str[key "=" value]) {a = 1, b = 2}]' '{a = "a=1", b = "b=2"}'
evaluates 'map[([value] => str[value "!"]) {a = 1, b = 2}]' '{a = "1!", b = "2!"}'
evaluates 'filter[([value key] => key == "b") {a = 1, b = 2, c = 3}]' '{b = 2}'
evaluates 'filter-out[2 {a = 1, b = 2}]' '{a = 1}'
diag 'flatmap[([value] => [value]) {a = 1}]' 'EXPR_INVALID'

test-step "record callbacks preserve completed fields across suspension"
cli_run -- do run --lang expr --allow-run -c 'map[([value] => line[$(printf "%s\n" $value)]) {a = "one", b = "two"}]'
cli_expect_status 0 "record map resumes"
cli_expect_stdout '{a = "one", b = "two"}' "record map preserves fields"
cli_expect_stderr_empty
cli_run -- do run --lang expr --allow-run -c 'filter[([value] => eq?["keep" line[$(printf "%s\n" $value)]]) {a = "keep", b = "drop", c = "keep"}]'
cli_expect_status 0 "record filter resumes"
cli_expect_stdout '{a = "keep", c = "keep"}' "record filter preserves selected fields"
cli_expect_stderr_empty
diag 'map[([value] => if value == 2 then fail!["later field failed"] else ([ignored] => value)) {a = 1, b = 2}]' 'USER_ERROR'

test-step "reduce passes the position to a third parameter"
evaluates 'reduce[([acc item index] => concat[acc [[item, index]]]) [] ["a", "b"]]' '[["a", 0], ["b", 1]]'
evaluates 'reduce[([acc item] => str[acc item]) ["a", "b"]]' '"ab"'

test-step "flatmap flattens one level"
evaluates 'flatmap[([x] => [x, x]) [1, 2]]' '[1, 1, 2, 2]'
evaluates 'flatmap[([x] => [x]) [1, 2]]' '[1, 2]'

test-step "filter and filter-out"
evaluates 'filter[([x] => includes?["a" x]) ["a", "b", "aa"]]' '["a", "aa"]'
evaluates 'filter-out[([x] => includes?["a" x]) ["a", "b", "aa"]]' '["b"]'
evaluates 'filter["a" ["a", "b", "a"]]' '["a", "a"]'
evaluates 'filter-out["a" ["a", "b", "a"]]' '["b"]'
evaluates 'filter[1.0 [1, "1", 1.0]]' '[1, 1.0]'
evaluates 'filter[[1] [1]]' '[]'

test-step "reduce folds from the left"
evaluates 'reduce[([a b] => join["" [b, a]]) "z" ["a", "b"]]' '"baz"'
evaluates 'reduce[([a b] => str[a]) 1 [3]]' '"1"'

test-step "concat appends lists and scalars"
evaluates 'concat[[1, 2] 3]' '[1, 2, 3]'
evaluates 'concat[[1] [2, 3]]' '[1, 2, 3]'
evaluates 'concat["a" "b"]' '["a", "b"]'
evaluates 'concat[]' '[]'
evaluates '([x] => map[([f] => f[]) concat[[([unused...] => x)] ([unused...] => 2)]])[1]' '[1, 2]'

test-step "slice uses half-open bounds"
evaluates 'slice[1 3 [1, 2, 3, 4]]' '[2, 3]'
evaluates 'slice[0 0 [1, 2, 3]]' '[]'

test-step "sorted and unique"
evaluates 'sorted[["b", "a", "c"]]' '["a", "b", "c"]'
evaluates 'sorted[[3, 1, 2]]' '[1, 2, 3]'
evaluates 'unique[["a", "b", "a"]]' '["a", "b"]'
evaluates 'unique[[1, 1, 2, 1]]' '[1, 2]'

test-step "mixed-kind sorting is invalid"
diag 'sorted[[1, "a"]]' 'EXPR_INVALID'
diag 'unique[[1, "a", 1]]' 'EXPR_INVALID'

test-end
