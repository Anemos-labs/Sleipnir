package app

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// The line under a question names the numbers that answer it: the pentest question has two answers and said "1 2 3", and a question
// that does not offer to remember anything (1 yes, 3 no) said a 2 that answers nothing.
func TestTheDialogHintNamesTheNumbersThatAnswer(t *testing.T) {
	k := newChatLook(Look{Theme: widget.DefaultTheme(), Palette: widget.DefaultPalette(), Unicode: true})
	for _, c := range []struct {
		name string
		opts []widget.DialogOption
		want string
	}{
		{"two answers", []widget.DialogOption{{Label: "Yes"}, {Label: "No"}}, "1 2 answers"},
		{"three", []widget.DialogOption{{Label: "Yes"}, {Label: "Yes, and don't ask again"}, {Label: "No"}}, "1 2 3 answers"},
		{"no remembering", []widget.DialogOption{{Label: "Yes", Num: 1}, {Label: "No", Num: 3}}, "1 3 answers"},
		{"builds and tests", []widget.DialogOption{{Label: "Yes"}, {Label: "Yes, and don't ask again"}, {Label: "Yes, builds and tests"}, {Label: "No"}}, "1 2 3 4 answers"},
	} {
		got := k.dialogHint(&dialogView{armed: true, options: c.opts, cancels: true}, 200).Plain()
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
