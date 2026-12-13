package session

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tools"
)

func TestCompactTool(t *testing.T) {
	tool := compactTool{}
	spec := tool.Spec()
	var schema struct {
		Type                 string
		Properties           map[string]any
		AdditionalProperties *bool
		Required             []string
	}
	if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Type != "object" || schema.Properties == nil || len(schema.Properties) != 0 || schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(schema.Required) != 0 {
		t.Errorf("expected a no-argument schema, got %s", spec.InputSchema)
	}
	if spec.ReadOnly || !spec.NoTreeWrites {
		t.Errorf("compact changes agent state but not the worktree: %+v", spec)
	}
	requested := false
	env := &tools.Env{RequestCompact: func() error { requested = true; return nil }}
	for _, input := range []string{`{"force":true}`, `null`, `[]`, `{`} {
		r, err := tool.Run(t.Context(), &tools.Call{Env: env, Input: json.RawMessage(input)})
		if err != nil || !r.IsError || requested {
			t.Fatalf("invalid compact(%s): %+v, %v, requested=%v", input, r, err, requested)
		}
	}
	r, err := tool.Run(t.Context(), &tools.Call{Env: env, Input: json.RawMessage(`{}`)})
	if err != nil || r.IsError || !requested || !strings.Contains(r.Text, "queued") {
		t.Fatalf("compact: %+v, %v, requested=%v", r, err, requested)
	}
	for _, e := range []*tools.Env{nil, {}, {RequestCompact: func() error { return errors.New("too little history") }}} {
		r, err := tool.Run(t.Context(), &tools.Call{Env: e, Input: json.RawMessage(`{}`)})
		if err != nil || !r.IsError || (e != nil && e.RequestCompact != nil && !strings.Contains(r.Text, "too little history")) {
			t.Errorf("compact refusal: %+v, %v", r, err)
		}
	}
}
