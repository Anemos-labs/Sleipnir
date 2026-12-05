#!/bin/sh
# Record a REAL session of the chat for docs/media: a real model, real tools, real timing, nothing scripted but the person's keys.
#
#   scripts/record-real.sh --scenario chat|first-run|agents --model provider/model --out real-chat.svg [--key-env HEIMDALLM_API_KEY] [--goal TEXT] [--max-gap 1.5s]
#   STILL=file.svg [STILLAT=40s] in the environment also writes one moment as a static SVG
#
# A temporary project and a temporary home (which receives the key from the environment variable named by --key-env, in its own auth.json, and is
# removed afterwards) are made; tmux runs the chat under script(1), which writes everything the terminal showed with its timing; a typist (this
# script) types `/allow tests`, then the goal, answers every approval question with the key 1, and ends the chat with /exit; `sleipnir term-svg`
# plays the recording into the repository's own terminal emulator and writes the animated SVG. A wait longer than --max-gap is shortened to it
# (the model thinks for seconds, and the picture would be still): the pictures say so.
#
# --scenario chat (the default): a project with a failing test; after the turn the stats page (ctrl+t) and the agents page (ctrl+g) are opened.
# --scenario first-run: the same project, with no configuration at all: the first provider chosen with the arrows and enter, the key typed at the
#   hidden prompt, --search WORDS typed to narrow the model list, enter, then the goal.
# --scenario agents: three packages whose functions panic with todo, and a goal that has the main agent start one child agent for each
#   (`sleipnir chat --agents-max 3`, edits accepted, each child in a git worktree of its own and merged back); the agents page (ctrl+g) is
#   opened while the children work and again when the turn is over.
#
# Costs real model requests (a few cents; the agents scenario more); needs tmux, script (util-linux), go, git.
set -eu
LC_ALL=C
export LC_ALL
cd "$(dirname "$0")/.."

STILL=${STILL:-} STILLAT=${STILLAT:-}
SCENARIO=chat SEARCH=
MODEL= OUT= KEYENV=HEIMDALLM_API_KEY KEYENV_SET= MAXGAP=1500ms COLS=110 ROWS=30
DEFAULTGOAL="Slugify turns \"Hello, World!\" into \"hello,-world!\" and the test in slug_test.go fails. Fix it so the tests pass, and run them."
GOAL=$DEFAULTGOAL
while [ "$#" -gt 0 ]; do
  case "$1" in
    -h|--help) awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"; exit 0 ;;
    --model) shift; MODEL=${1:?} ;;
    --out) shift; OUT=${1:?} ;;
    --key-env) shift; KEYENV=${1:?}; KEYENV_SET=1 ;;
    --goal) shift; GOAL=${1:?} ;;
    --scenario) shift; SCENARIO=${1:?} ;;
    --search) shift; SEARCH=${1:?} ;;
    --max-gap) shift; MAXGAP=${1:?} ;;
    *) echo "record-real: unknown option $1 (try --help)" >&2; exit 2 ;;
  esac
  shift
done
[ -n "$MODEL" ] && [ -n "$OUT" ] || { echo "record-real: --model and --out are required" >&2; exit 2; }
case "$SCENARIO" in
  chat|first-run|agents) ;;
  *) echo "record-real: unknown scenario $SCENARIO (want chat, first-run or agents)" >&2; exit 2 ;;
esac
eval "key=\${$KEYENV:-}"
# The provider was formerly heimdall: a key only in HEIMDALL_API_KEY is used, and stored under the current name.
[ -n "$key" ] || [ -n "$KEYENV_SET" ] || key=${HEIMDALL_API_KEY:-}
[ -n "$key" ] || { echo "record-real: $KEYENV is not set" >&2; exit 2; }
for t in tmux script go git; do command -v "$t" >/dev/null || { echo "record-real: $t is needed" >&2; exit 2; }; done

BIN=$(pwd)/bin/sleipnir
go build -o "$BIN" ./cmd/sleipnir
# A short, tidy path (it shows in the picture), created fresh and private: a fixed
# name in the shared /tmp could be planted by another user before the key is
# written beneath it.
tmp=$(mktemp -d /tmp/rec.XXXXXX)
trap 'tmux kill-session -t sleipnir-rec 2>/dev/null || true; sleep 1; rm -rf "$tmp" 2>/dev/null || true' EXIT
home=$tmp/home proj=$tmp/slug
[ "$SCENARIO" != agents ] || proj=$tmp/three
mkdir -p "$home/.sleipnir" "$proj"
umask 077
if [ "$SCENARIO" != first-run ]; then
  printf '{"%s":"%s"}\n' "$KEYENV" "$key" > "$home/.sleipnir/auth.json"
  umask 022
  mode=default
  [ "$SCENARIO" != agents ] || mode=accept-edits # three children editing at once: the approvals would fill the picture
  printf '{"models":{"default":"%s"},"permissions":{"mode":"%s"}}\n' "$MODEL" "$mode" > "$home/.sleipnir/config.json"
fi
umask 022
printf 'module example.com/%s\n\ngo 1.24\n' "${proj##*/}" > "$proj/go.mod"
if [ "$SCENARIO" != agents ]; then
cat > "$proj/slug.go" <<'GO'
package slug

import "strings"

// Slugify makes a URL slug: lower case, words joined by single hyphens, nothing else.
func Slugify(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), " ", "-")
}
GO
cat > "$proj/slug_test.go" <<'GO'
package slug

import "testing"

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Hello World":     "hello-world",
		"Hello, World!":   "hello-world",
		"  many   spaces": "many-spaces",
		"Go 1.25 is out":  "go-1-25-is-out",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
GO
else
  for pkg in a b c; do mkdir -p "$proj/$pkg"; done
  printf 'package a\n\n// Reverse returns s with its runes in reverse order.\nfunc Reverse(s string) string { panic("todo") }\n' > "$proj/a/a.go"
  printf 'package a\n\nimport "testing"\n\nfunc TestReverse(t *testing.T) {\n\tif got := Reverse("héllo"); got != "olléh" {\n\t\tt.Fatalf("got %%q", got)\n\t}\n}\n' > "$proj/a/a_test.go"
  printf 'package b\n\n// Fib returns the nth Fibonacci number, with Fib(0) = 0 and Fib(1) = 1.\nfunc Fib(n int) int { panic("todo") }\n' > "$proj/b/b.go"
  printf 'package b\n\nimport "testing"\n\nfunc TestFib(t *testing.T) {\n\tif got := Fib(10); got != 55 {\n\t\tt.Fatalf("got %%d", got)\n\t}\n}\n' > "$proj/b/b_test.go"
  printf 'package c\n\n// Dedup returns xs without repeated values, keeping the first of each, in order.\nfunc Dedup(xs []int) []int { panic("todo") }\n' > "$proj/c/c.go"
  printf 'package c\n\nimport (\n\t"reflect"\n\t"testing"\n)\n\nfunc TestDedup(t *testing.T) {\n\tif got := Dedup([]int{3, 1, 3, 2, 1}); !reflect.DeepEqual(got, []int{3, 1, 2}) {\n\t\tt.Fatalf("got %%v", got)\n\t}\n}\n' > "$proj/c/c_test.go"
  AG="Each of the packages a, b and c has one function that panics with todo, and a test. Start one child agent for each package to implement it, all three at once, then make go test ./... pass."
  [ "$GOAL" != "$DEFAULTGOAL" ] || GOAL=$AG
fi
git -C "$proj" init -q && git -C "$proj" add -A && git -C "$proj" -c user.name=rec -c user.email=rec@example.com commit -qm "start"
(cd "$proj" && go test ./... >/dev/null 2>&1) || true # warm the build cache: the recording shows the tests, not the toolchain

# The chat itself; the agents scenario caps the children running at once at the three it asks for.
CHAT=$BIN
[ "$SCENARIO" != agents ] || CHAT="$BIN chat --agents-max 3"

s=sleipnir-rec
tmux kill-session -t $s 2>/dev/null || true
tmux new-session -d -s $s -x "$COLS" -y "$ROWS" "cd $proj && env -u $KEYENV -u HEIMDALL_API_KEY -u HEIMDALLM_API_KEY HOME=$home LC_ALL=C.UTF-8 TERM=xterm-256color COLORTERM=truecolor script -q --log-out $tmp/o --log-timing $tmp/t --logging-format advanced -c '$CHAT'; touch $tmp/done"
pane() { tmux capture-pane -t $s -p 2>/dev/null || true; }
waitfor() { # waitfor PATTERN SECONDS
  i=0
  while [ "$i" -lt $(( $2 * 2 )) ]; do pane | grep -Eq "$1" && return 0; sleep 0.5; i=$((i + 1)); done
  echo "record-real: gave up waiting for: $1" >&2; pane >&2; return 1
}
typist() { # one key at a time, as a hand would
  printf '%s' "$1" | awk 'BEGIN{ORS=""} {for(i=1;i<=length($0);i++) print substr($0,i,1) "\n"}' | while IFS= read -r ch; do
    if [ -z "$ch" ]; then tmux send-keys -t $s Space; else tmux send-keys -t $s -l -- "$ch"; fi
    sleep 0.045
  done
}
if [ "$SCENARIO" = first-run ]; then
  waitfor 'up/down move' 60; sleep 2
  tmux send-keys -t $s Down; sleep 0.8; tmux send-keys -t $s Up; sleep 1; tmux send-keys -t $s Enter # the arrows move the highlight; Heimdallm, the first row, is chosen
  waitfor 'Paste your' 20; sleep 2
  typist "$key"; sleep 0.8; tmux send-keys -t $s Enter
  waitfor 'type to search' 60; sleep 2.5
  typist "$SEARCH"; sleep 1.2; tmux send-keys -t $s Enter # typing narrows the list, enter chooses the highlighted row
fi
waitfor 'Message Sleipnir' 60
sleep 1.5
typist "/allow tests"; sleep 0.6; tmux send-keys -t $s Enter; sleep 1.5
typist "$GOAL"; sleep 0.8; tmux send-keys -t $s Enter
# The run: every question is answered with 1. The turn is over when its summary line (the time, the tool calls, the spend) shows while no
# turn runs and no child agent works (the status line would say "esc to interrupt" or "ctrl+g to see them"), and the agents page is not up;
# it must stay so for two seconds, as an idle main agent is woken when a child it did not wait for finishes.
summary='[0-9]+ tool calls? .*\$[0-9]'
busy='esc to interrupt|ctrl\+g to see them|ctrl\+g back to the chat'
working='Waiting for [0-9]+ agents?|[0-9]+ agents? working'
limit=900
[ "$SCENARIO" != agents ] || limit=2400
i=0 still=0 opened=
while [ "$i" -lt "$limit" ]; do
  p=$(pane)
  if printf '%s' "$p" | grep -q 'esc says no'; then sleep 1.6; tmux send-keys -t $s 1; sleep 1; still=0; i=$((i + 1)); continue; fi
  if [ "$SCENARIO" = agents ]; then
    # the agents page, once, while the children work: ctrl+g opens it, and ctrl+g closes it about ten seconds later unless a question
    # closed it first (a question takes the screen until it is answered)
    if [ -z "$opened" ] && printf '%s' "$p" | grep -Eq "$working"; then sleep 3; tmux send-keys -t $s C-g; opened=$i; fi
    if [ -n "$opened" ] && [ "$opened" != done ] && [ "$i" -ge $((opened + 20)) ]; then
      printf '%s' "$(pane)" | grep -q 'ctrl+g back to the chat' && tmux send-keys -t $s C-g
      opened=done
    fi
  fi
  if printf '%s' "$p" | grep -Eq "$summary" && ! printf '%s' "$p" | grep -Eq "$busy"; then
    still=$((still + 1)); [ "$still" -lt 4 ] || break
  else
    still=0
  fi
  sleep 0.5; i=$((i + 1))
done
[ "$i" -lt "$limit" ] || { echo "record-real: the turn did not end in $((limit / 2)) s" >&2; pane >&2; exit 1; }
echo "record-real: the turn took about $((i / 2)) s" >&2
sleep 3
case "$SCENARIO" in
  chat) # the two pages the footer names: ctrl+t is the stats page, ctrl+g the agents page
    tmux send-keys -t $s C-t; sleep 3.5; tmux send-keys -t $s C-g; sleep 4 ;;
  agents) # the tree when the work is done: every child with its model, its state and what it cost
    tmux send-keys -t $s C-g; sleep 6; tmux send-keys -t $s C-g; sleep 1.5 ;;
esac
typist "/exit"; sleep 0.5; tmux send-keys -t $s Enter
i=0; while [ ! -e "$tmp/done" ] && [ "$i" -lt 60 ]; do sleep 0.5; i=$((i + 1)); done
"$BIN" term-svg --log "$tmp/o" --timing "$tmp/t" --out "$OUT" --cols "$COLS" --rows "$ROWS" --max-gap "$MAXGAP" ${STILL:+--still "$STILL" ${STILLAT:+--still-at "$STILLAT"}} --title "sleipnir  ($MODEL, a real session)"
