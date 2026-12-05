package wire

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The optional fields of the Workspace bodies (the scope of a confirmation) are omitted when empty, and a body that has them round-trips.
func TestWorkspaceOptionalFieldsAreOmittedAndRoundTrip(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{RestoreRequest{ID: "c01"}, `{"id":"c01","dryRun":false}`},
		{RevertRequest{Path: "a", Key: "1:1", From: "base", To: "live"}, `{"path":"a","key":"1:1","from":"base","to":"live"}`},
		{Hunk{OldStart: 1, Lines: []HunkLine{}}, `{"oldStart":1,"oldLines":0,"newStart":0,"newLines":0,"lines":[]}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil || string(b) != c.want {
			t.Errorf("%T = %s (%v), want %s", c.v, b, err, c.want)
		}
	}
	plan := RestorePlan{ID: "c01", Files: []RestoreFile{{Path: "a"}}, Scope: "restore:t:c01:0123456789abcdef"}
	rreq := RestoreRequest{ID: "c01", Scope: plan.Scope}
	vreq := RevertRequest{Path: "a", Key: "1:1", Scope: "revert:t:0123456789abcdef"}
	diff := WsDiff{Path: "a", Hunks: []Hunk{{OldStart: 1, Lines: []HunkLine{{T: " ", S: "x"}}, Scope: vreq.Scope}}}
	for _, v := range []any{&plan, &rreq, &vreq, &diff} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		back := reflect.New(reflect.TypeOf(v).Elem()).Interface()
		if err := json.Unmarshal(b, back); err != nil || !reflect.DeepEqual(back, v) {
			t.Errorf("%T round trip: %s -> %+v (%v)", v, b, back, err)
		}
	}
}
