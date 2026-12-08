package agent

import "testing"

// TestColdWorthReporting pins the line below which a "free rewrite" note is noise: a 2% cache hit has nothing worth rewriting.
// A provider that reports no usage (-1) and a meaningful hit keep the note; a warm moment is never suppressed here.
func TestColdWorthReporting(t *testing.T) {
	for _, c := range []struct {
		name  string
		ratio float64
		want  bool
	}{
		{"two percent hit is noise", 0.02, false},
		{"just below the five percent floor", 0.049, false},
		{"at the five percent floor", 0.05, true},
		{"a strong hit", 0.8, true},
		{"no reported usage keeps the note", -1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := coldWorthReporting(c.ratio); got != c.want {
				t.Errorf("coldWorthReporting(%v) = %v, want %v", c.ratio, got, c.want)
			}
		})
	}
}
