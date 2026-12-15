#!/bin/sh
# Runs one shard of the Go test suite, so that CI can spread `go test ./...` over several runners.
#
#   sh scripts/test-shard.sh SHARD SHARDS [go test flags]   run shard SHARD (1..SHARDS) with those flags
#   sh scripts/test-shard.sh --plan SHARDS                   print what each shard runs, without compiling anything
#   sh scripts/test-shard.sh --weights LOG                   print a weights file from the output of `go test ./...`
#
# Every package with tests belongs to exactly one shard. A package whose weight (seconds, in scripts/test-weights.txt or
# the file TEST_WEIGHTS names) is above PART_SECONDS (default 150) is cut into parts by test name: part k of n runs the
# top-level tests, examples and fuzz seeds whose position in `go test -list` is k modulo n, so the parts together run
# every test once and a new test lands in some part without a list to update. Shards are filled heaviest unit first, each into the lightest shard
# (deterministic: same inputs, same plan). The flags must not include -run; -skip is fine.
set -eu
cd "$(dirname "$0")/.."
PART_SECONDS=${PART_SECONDS:-150}
weights=${TEST_WEIGHTS:-scripts/test-weights.txt}

usage() { sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

if [ "${1:-}" = "--weights" ]; then
  [ "$#" -eq 2 ] || usage
  head -4 "$weights"
  # "ok  <import path>  <seconds>s", optionally prefixed by an Actions timestamp; the parts of a split package are summed.
  awk '{ for (i = 1; i <= NF; i++) if ($i == "ok" || $i == "FAIL") { p = $(i+1); t = $(i+2); break } }
       p ~ /^github.com\/anemos-labs\/sleipnir/ && t ~ /s$/ {
         sub(/^github.com\/anemos-labs\/sleipnir\/?/, "./", p); if (p == "./") p = "."
         sub(/s$/, "", t); w[p] += int(t + 0.999); p = "" }
       END { for (p in w) print p, w[p] }' "$2" | sort -k2,2nr -k1,1
  exit 0
fi

# plan SHARDS: one line per unit, "shard package part parts seconds", for every package that has test files. It fails when
# the packages cannot be listed (a module that does not load): an empty plan would otherwise run nothing and pass.
plan() {
  pkgs=$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./...) || { echo "test-shard.sh: go list failed" >&2; return 1; }
  [ -n "$pkgs" ] || { echo "test-shard.sh: go list found no package with tests" >&2; return 1; }
  printf '%s\n' "$pkgs" | awk -v root="$(pwd)" '{
      d = $0; if (d == root) print "."; else { sub("^" root "/", "", d); print "./" d } }' |
    awk -v shards="$1" -v part="$PART_SECONDS" -v wfile="$weights" '
      BEGIN { while ((getline l < wfile) > 0) if (l !~ /^#/ && split(l, f, " ") == 2) w[f[1]] = f[2] + 0 }
      { pkg = $1; s = (pkg in w) ? w[pkg] : 10; n = (s > part) ? int((s + part - 1) / part) : 1
        for (k = 1; k <= n; k++) { u++; up[u] = pkg; uk[u] = k; un[u] = n; uw[u] = s / n } }
      END {
        # heaviest first, then by package and part, so that the plan does not depend on go list order
        for (i = 2; i <= u; i++) for (j = i; j > 1; j--) {
          a = j - 1
          if (uw[j] > uw[a] || (uw[j] == uw[a] && (up[j] < up[a] || (up[j] == up[a] && uk[j] < uk[a])))) {
            t = up[a]; up[a] = up[j]; up[j] = t; t = uk[a]; uk[a] = uk[j]; uk[j] = t
            t = un[a]; un[a] = un[j]; un[j] = t; t = uw[a]; uw[a] = uw[j]; uw[j] = t
          } else break
        }
        for (s = 1; s <= shards; s++) load[s] = 0
        for (i = 1; i <= u; i++) {
          best = 1; for (s = 2; s <= shards; s++) if (load[s] < load[best]) best = s
          load[best] += uw[i]; printf "%d %s %d %d %.1f\n", best, up[i], uk[i], un[i], uw[i]
        }
      }'
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

if [ "${1:-}" = "--plan" ]; then
  [ "$#" -eq 2 ] || usage
  plan "$2" > "$tmp/plan"
  sort -k1,1n -k2,2 -k3,3n "$tmp/plan"
  exit 0
fi

[ "$#" -ge 2 ] || usage
shard=$1 shards=$2
shift 2
case "$shard$shards" in *[!0-9]*) usage ;; esac
[ "$shard" -ge 1 ] && [ "$shard" -le "$shards" ] || usage
for a in "$@"; do case $a in -run|-run=*|--run|--run=*) echo "test-shard.sh: the flags must not include -run (it selects tests itself)" >&2; exit 2 ;; esac; done

plan "$shards" > "$tmp/plan"
awk -v s="$shard" '$1 == s' "$tmp/plan" > "$tmp/units"
if [ ! -s "$tmp/units" ]; then echo "shard $shard of $shards has nothing to run"; exit 0; fi

echo "shard $shard of $shards:"
awk '{ if ($4 > 1) print "  " $2 " (part " $3 " of " $4 ")"; else print "  " $2 }' "$tmp/units"

# Each unit (a package or part of one) runs in a separate go test. Fill the lightest lane first, heaviest unit first.
# On macOS the browser and subprocess suites can starve timing checks even at one lane per core. Keep the four
# shards parallel but run their units serially on each runner. Each unit writes to its
# own log, printed in order at the end, so that the output of two processes never interleaves.
cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || nproc 2>/dev/null || echo 2)
[ "$cores" -ge 1 ] 2>/dev/null || cores=2
if [ "$(uname -s)" = Darwin ]; then cores=1; fi
awk -v lanes="$cores" '{ u++; line[u] = $0; wt[u] = $5 }
  END {
    for (l = 1; l <= lanes; l++) load[l] = 0
    for (i = 1; i <= u; i++) {
      best = 1; for (l = 2; l <= lanes; l++) if (load[l] < load[best]) best = l
      load[best] += wt[i]; print best, i, line[i]
    }
  }' "$tmp/units" > "$tmp/lanes"

# run_unit I PKG K N [go test flags]: run one unit, its output in log.I and its exit status in rc.I
run_unit() {
  i=$1 pkg=$2 k=$3 n=$4
  shift 4
  rc=0
  if [ "$n" -le 1 ]; then
    go test "$@" "$pkg" > "$tmp/log.$i" 2>&1 || rc=$?
    echo "$rc" > "$tmp/rc.$i"
    return
  fi
  if ! go test "$@" -list . "$pkg" > "$tmp/list.$i" 2>&1; then
    cat "$tmp/list.$i" > "$tmp/log.$i"; echo 1 > "$tmp/rc.$i"; return
  fi
  names=$(awk -v k="$k" -v n="$n" '/^(Test|Example|Fuzz)/ { if (c++ % n == k - 1) printf "%s%s", (m++ ? "|" : ""), $1 }' "$tmp/list.$i")
  if [ -z "$names" ]; then printf 'ok  \t%s (part %s of %s: no test)\n' "$pkg" "$k" "$n" > "$tmp/log.$i"; echo 0 > "$tmp/rc.$i"; return; fi
  go test "$@" -run "^($names)\$" "$pkg" > "$tmp/log.$i" 2>&1 || rc=$?
  echo "$rc" > "$tmp/rc.$i"
}

l=1
while [ "$l" -le "$cores" ]; do
  awk -v l="$l" '$1 == l { print $2, $4, $5, $6 }' "$tmp/lanes" > "$tmp/lane.$l"
  if [ -s "$tmp/lane.$l" ]; then
    ( while read -r i pkg k n; do run_unit "$i" "$pkg" "$k" "$n" "$@"; done < "$tmp/lane.$l" ) &
  fi
  l=$((l + 1))
done
wait

status=0
total=$(wc -l < "$tmp/units")
j=1
while [ "$j" -le "$total" ]; do
  cat "$tmp/log.$j" 2>/dev/null || echo "test-shard.sh: unit $j left no output"
  rc=$(cat "$tmp/rc.$j" 2>/dev/null || echo 1)
  [ "$rc" -eq 0 ] || status=1
  j=$((j + 1))
done
exit "$status"
