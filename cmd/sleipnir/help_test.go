package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
)

// -h is a success: the flag package has printed the usage, and there is nothing to
// complain about (commands built on flag.ContinueOnError return flag.ErrHelp).
func TestHelpIsNotAnError(t *testing.T) {
	var buf bytes.Buffer
	for _, err := range []error{nil, flag.ErrHelp, fmt.Errorf("mcp list: %w", flag.ErrHelp)} {
		if code := reportError(&buf, err); code != 0 {
			t.Errorf("reportError(%v) = %d, want 0", err, code)
		}
	}
	if buf.Len() != 0 {
		t.Errorf("a help request printed %q", buf.String())
	}
	if code := reportError(&buf, errors.New("boom \x1b[31mred")); code != 1 || !strings.HasPrefix(buf.String(), "sleipnir: boom ") || strings.Contains(buf.String(), "\x1b") {
		t.Errorf("an error must exit 1 and be printed without control characters: %d %q", code, buf.String())
	}
}

func runSelf(t *testing.T, test, child, arg string) (string, int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^"+test+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "SLEIPNIR_TEST_CHILD="+child, "SLEIPNIR_TEST_ARG="+arg, "HOME="+filepath.Join(t.TempDir(), "h"))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	code := 0
	if err != nil {
		var ee interface{ ExitCode() int }
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return out.String(), code
}

// The usage text names every provider that is built in, from the table itself (the plan and the local servers among them), so that a provider
// added to the table is one a person finds in `sleipnir` with no arguments.
func TestTheUsageNamesEveryBuiltInProvider(t *testing.T) {
	var buf bytes.Buffer
	usage(&buf)
	text := strings.Join(strings.Fields(buf.String()), " ")
	for _, name := range session.ProviderNames(nil) {
		if !strings.Contains(text, name) {
			t.Errorf("the usage text does not name %s", name)
		}
	}
	for _, want := range []string{"heimdallm (recommended)", "chatgpt: sleipnir login chatgpt, no key", "local servers"} {
		if !strings.Contains(text, want) {
			t.Errorf("the usage text lacks %q:\n%s", want, buf.String())
		}
	}
	// Most terminal windows open at 80 columns, and a longer line is broken in the middle of a word.
	for _, line := range strings.Split(buf.String(), "\n") {
		if n := len([]rune(line)); n > 79 {
			t.Errorf("a line of the usage text is %d characters: %q", n, line)
		}
	}
}
