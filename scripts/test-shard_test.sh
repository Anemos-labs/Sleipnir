#!/bin/sh
# Tests for scripts/test-shard.sh: every package with tests is in exactly one shard (all parts of a split package, each
# once), for any number of shards, and the plan is the same twice. Run: sh scripts/test-shard_test.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
SHARD=$here/test-shard.sh
cd "$here/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

passed=0
failed=0
eq() { # eq DESCRIPTION WANT GOT
  if [ "$2" = "$3" ]; then passed=$((passed + 1)); else
    failed=$((failed + 1)); printf 'FAIL: %s\n  want: %s\n  got:  %s\n' "$1" "$2" "$3" >&2
  fi
}

go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./... | awk -v root="$(pwd)" '{
    d = $0; if (d == root) print "."; else { sub("^" root "/", "", d); print "./" d } }' | sort > "$tmp/want"

for n in 1 2 3 4 7; do
  sh "$SHARD" --plan "$n" > "$tmp/plan"
  # every unit names a shard in 1..n
  eq "shards are numbered 1..$n" "" "$(awk -v n="$n" '$1 < 1 || $1 > n' "$tmp/plan")"
  # each package once per part, and its parts are exactly 1..parts
  eq "every package is planned, each part once ($n shards)" "$(cat "$tmp/want")" "$(awk '{ print $2 }' "$tmp/plan" | sort -u)"
  eq "no part is planned twice ($n shards)" "" "$(awk '{ print $2, $3 }' "$tmp/plan" | sort | uniq -d)"
  eq "every part of a split package is planned ($n shards)" "" "$(awk '{ seen[$2] = seen[$2] + 1; parts[$2] = $4 } END { for (p in seen) if (seen[p] != parts[p]) print p }' "$tmp/plan")"
  sh "$SHARD" --plan "$n" > "$tmp/again"
  eq "the plan is deterministic ($n shards)" "" "$(cmp "$tmp/plan" "$tmp/again" 2>&1 || true)"
done

# a heavy package is split; with a huge part size nothing is
eq "a package heavier than PART_SECONDS is split" "yes" "$(sh "$SHARD" --plan 4 | awk '$4 > 1 { print "yes"; exit }')"
eq "nothing is split when PART_SECONDS is large" "" "$(PART_SECONDS=100000 sh "$SHARD" --plan 4 | awk '$4 > 1')"

# -run is refused: the script selects the tests itself
rc=0; sh "$SHARD" 1 2 -run X > "$tmp/out" 2>&1 || rc=$?
eq "-run is refused" "2" "$rc"
rc=0; sh "$SHARD" 3 2 > "$tmp/out" 2>&1 || rc=$?
eq "a shard past the count is refused" "2" "$rc"

# packages that cannot be listed fail the plan and the run, never an empty plan that passes
rc=0; GOFLAGS=-mod=bogus sh "$SHARD" --plan 2 > "$tmp/out" 2>&1 || rc=$?
eq "a failing go list fails the plan" "1" "$([ "$rc" -ne 0 ] && echo 1 || echo 0)"
rc=0; GOFLAGS=-mod=bogus sh "$SHARD" 1 2 -count=1 > "$tmp/out" 2>&1 || rc=$?
eq "a failing go list fails the run" "1" "$([ "$rc" -ne 0 ] && echo 1 || echo 0)"

# the weights file a CI log yields
printf '%s\n' '2026-01-01T00:00:00.0Z ok  	github.com/anemos-labs/sleipnir/internal/kv	12.3s' \
  'ok  	github.com/anemos-labs/sleipnir/cmd/sleipnir	99.0s' '?   	github.com/anemos-labs/sleipnir/internal/x	[no test files]' > "$tmp/log"
eq "weights are read from go test output" "./cmd/sleipnir 99
./internal/kv 13" "$(sh "$SHARD" --weights "$tmp/log" | grep -v '^#')"

echo "test-shard_test: $passed passed, $failed failed"
[ "$failed" -eq 0 ]
