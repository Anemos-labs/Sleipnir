package shell

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/shellparse"
)

// pollPrograms are the programs a waiting loop is made of: sleep, and the commands that look at a file or print a line between
// sleeps.
var pollPrograms = map[string]bool{
	"sleep": true, "true": true, ":": true, "echo": true, "printf": true, "ls": true, "cat": true, "test": true, "[": true,
	"[[": true, "seq": true, "wc": true, "head": true, "tail": true, "date": true, "for": true,
}

// pollSeconds is how long a command must sleep in all, outside a loop, to count as waiting rather than pausing.
const pollSeconds = 10

// sleepPoll reports whether command only waits: every command it runs is one of pollPrograms, no redirection writes a file, and
// it sleeps inside a loop or for pollSeconds or more in all (a duration only known when it runs counts as long). A short pause
// (sleep 2 while a server comes up) is not one.
func sleepPoll(command string) bool {
	an := shellparse.Parse(command)
	if !an.Parsed || len(an.Commands) == 0 || an.HasProcessSubstitution || an.PipesToShell || an.Background {
		return false
	}
	slept, looped := 0.0, false
	for _, s := range an.Commands {
		for _, r := range s.Redirects {
			switch strings.TrimLeft(r.Op, "0123456789") {
			case ">", ">>", ">|", "&>", "&>>", "<>":
				if r.Target != "/dev/null" {
					return false
				}
			}
		}
		if s.Program == "" {
			continue
		}
		if !pollPrograms[s.Program] || len(s.Env) > 0 || len(s.Wrappers) > 0 {
			return false
		}
		if s.Program != "sleep" {
			continue
		}
		if s.Loop != 0 {
			looped = true
		}
		for _, a := range s.Args {
			slept += sleepArg(a)
		}
	}
	return looped && slept > 0 || slept >= pollSeconds
}

// sleepArg is the seconds one argument of sleep stands for (3, 0.5, 2m, 1h), or pollSeconds when it is not a literal duration.
func sleepArg(a string) float64 {
	mult := 1.0
	switch {
	case strings.HasSuffix(a, "s"):
		a = strings.TrimSuffix(a, "s")
	case strings.HasSuffix(a, "m"):
		a, mult = strings.TrimSuffix(a, "m"), 60
	case strings.HasSuffix(a, "h"):
		a, mult = strings.TrimSuffix(a, "h"), 3600
	case strings.HasSuffix(a, "d"):
		a, mult = strings.TrimSuffix(a, "d"), 86400
	}
	f, err := strconv.ParseFloat(a, 64)
	if err != nil || f < 0 {
		return pollSeconds
	}
	return f * mult
}

// pollNote is the answer to a waiting command from an agent with children at work: it is not run, and the agent tool's wait is
// named instead.
func pollNote(children int) string {
	return fmt.Sprintf("not run: this command only waits, and %d of your child agents are still working. Use the agent tool's "+
		"wait action, which blocks until they report (timeout_sec bounds it); a background job of your own is followed with "+
		"bash_output.", children)
}
