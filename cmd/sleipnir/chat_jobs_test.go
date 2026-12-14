//go:build unix

package main

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

func TestJobsStopNamesTheSelectedCommand(t *testing.T) {
	s := chatSession(t, false, nil)
	bash, ok := s.Registry.Get("bash")
	if !ok {
		t.Fatal("missing bash tool")
	}
	for _, tc := range []struct{ input, want string }{
		{`{"command":"sleep 30","run_in_background":true,"description":"Watch the build"}`, "stopped Bash · Watch the build"},
		{`{"command":"sleep 31","run_in_background":true}`, "stopped Bash · sleep 31"},
	} {
		env := &tools.Env{Agent: "main", Cwd: s.Cwd(), Root: s.Cwd(), Perm: perm.AllowAll{}}
		res, err := bash.Run(t.Context(), &tools.Call{Name: "bash", Input: []byte(tc.input), Env: env})
		if err != nil || res.IsError {
			t.Fatalf("start: %+v, %v", res, err)
		}
		var out strings.Builder
		jobsSlash(&out, s, []string{"stop", res.Meta["job"].(string)})
		if got := strings.TrimSpace(out.String()); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	var out strings.Builder
	jobsSlash(&out, s, []string{"stop", "job_missing"})
	if !strings.HasPrefix(out.String(), "jobs:") || !strings.Contains(out.String(), "job_missing") {
		t.Errorf("unknown job: %q", out.String())
	}
}
