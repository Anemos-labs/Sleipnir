package shell

import "testing"

// A command that only waits is a sleep of ten seconds or more, or a loop that sleeps between file reads; anything that writes, runs
// another program or pauses briefly is not.
func TestSleepPoll(t *testing.T) {
	waits := []string{
		`sleep 30`, `sleep 1m`, `sleep 5; sleep 5`, `sleep $N`,
		`for i in $(seq 1 40); do ls out/ && cat status.txt; sleep 3; done`,
		`while true; do sleep 2; done`,
		`while ! test -f done.txt; do sleep 2; done`,
		`until [ -f out/report.md ]; do echo waiting; sleep 5; done; cat out/report.md`,
		`sleep 60 && ls out/`,
		`sleep 20 2>/dev/null`,
	}
	for _, c := range waits {
		if !sleepPoll(c) {
			t.Errorf("only waits, not recognised: %s", c)
		}
	}
	work := []string{
		``, `sleep 2`, `sleep 0.5 && cat log.txt`, `ls out/`, `go test ./...`,
		`for i in $(seq 1 40); do ls out/ > list.txt; sleep 3; done`,
		`while true; do curl -s localhost:8080; sleep 2; done`,
		`sleep 30; go test ./...`, `sleep 30 &`, `X=1 sleep 30`, `timeout 30 sleep 30`,
		`for i in 1 2 3; do ./poll.sh; sleep 5; done`, `echo "unterminated`,
	}
	for _, c := range work {
		if sleepPoll(c) {
			t.Errorf("does more than wait, recognised as a poll: %s", c)
		}
	}
}
