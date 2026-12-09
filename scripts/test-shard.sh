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

# plan SHARDS: one line per unit, "shard package part parts", for every package that has test files.
plan() {
  go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./... | awk -v root="$(pwd)" '{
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
          load[best] += uw[i]; print best, up[i], uk[i], un[i]
        }
      }'
}

if [ "${1:-}" = "--plan" ]; then
  [ "$#" -eq 2 ] || usage
  plan "$2" | sort -k1,1n -k2,2 -k3,3n
  exit 0
fi

[ "$#" -ge 2 ] || usage
shard=$1 shards=$2
shift 2
case "$shard$shards" in *[!0-9]*) usage ;; esac
[ "$shard" -ge 1 ] && [ "$shard" -le "$shards" ] || usage
for a in "$@"; do case $a in -run|-run=*|--run|--run=*) echo "test-shard.sh: the flags must not include -run (it selects tests itself)" >&2; exit 2 ;; esac; done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
plan "$shards" | awk -v s="$shard" '$1 == s' > "$tmp/units"
if [ ! -s "$tmp/units" ]; then echo "shard $shard of $shards has nothing to run"; exit 0; fi

echo "shard $shard of $shards:"
awk '{ if ($4 > 1) print "  " $2 " (part " $3 " of " $4 ")"; else print "  " $2 }' "$tmp/units"

# Whole packages in one go test (it runs them in parallel), each part of a split package in a go test of its own, all at
# once. Each writes to its own log, printed when it ends, so that the output of two processes never interleaves. The parts
# take a core each, and the whole packages the rest (go test -p), so that no more test binaries run than there are cores: a
# test that times itself (a linear-time guard, a retry deadline) would otherwise fail on a starved runner.
awk '$4 > 1 { print $2, $3, $4 }' "$tmp/units" > "$tmp/parts"
cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || nproc 2>/dev/null || echo 2)
p=$((cores - $(wc -l < "$tmp/parts")))
[ "$p" -ge 1 ] || p=1
for a in "$@"; do case $a in -p|-p=*) p= ;; esac; done
i=0
whole=$(awk '$4 == 1 { print $2 }' "$tmp/units")
if [ -n "$whole" ]; then
  i=$((i + 1))
  # shellcheck disable=SC2086 # package paths contain no spaces (go list prints import-path-shaped directories); $p is a number
  ( go test ${p:+-p $p} "$@" $whole > "$tmp/log.$i" 2>&1; echo $? > "$tmp/rc.$i" ) &
fi
while read -r pkg k n; do
  i=$((i + 1))
  (
    if ! go test "$@" -list . "$pkg" > "$tmp/list.$i" 2>&1; then
      cat "$tmp/list.$i" > "$tmp/log.$i"; echo 1 > "$tmp/rc.$i"; exit 0
    fi
    names=$(awk -v k="$k" -v n="$n" '/^(Test|Example|Fuzz)/ { if (c++ % n == k - 1) printf "%s%s", (m++ ? "|" : ""), $1 }' "$tmp/list.$i")
    if [ -z "$names" ]; then echo "ok  	$pkg (part $k of $n: no test)" > "$tmp/log.$i"; echo 0 > "$tmp/rc.$i"; exit 0; fi
    go test "$@" -run "^($names)\$" "$pkg" > "$tmp/log.$i" 2>&1
    echo $? > "$tmp/rc.$i"
  ) &
done < "$tmp/parts"
wait

status=0
j=1
while [ "$j" -le "$i" ]; do
  cat "$tmp/log.$j"
  rc=$(cat "$tmp/rc.$j" 2>/dev/null || echo 1)
  [ "$rc" -eq 0 ] || status=1
  j=$((j + 1))
done
exit "$status"
