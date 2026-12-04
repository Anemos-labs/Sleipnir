package widget_test

// The palette: the default one is the sketches' (docs/design/ux/sketchlib.py PAL and LAYER), the mono one has no colour at all, and
// the zero Palette is the mono one.

import (
	"reflect"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

func TestShowDefaultPaletteIsTheSketches(t *testing.T) {
	p := widget.DefaultPalette()
	h := cell.Hex
	for i, hex := range []string{"#4c6fd0", "#7aa2f7", "#2ac3de", "#9ece6a", "#e0af68", "#ff9e64", "#f7768e"} { // LAYER G0..G6
		if p.LayerColors[i] != h(hex) {
			t.Errorf("G%d is %+v, the sketches have %s", i, p.LayerColors[i], hex)
		}
	}
	for name, c := range map[string][2]cell.Color{ // PAL: green, red, yellow, cyan, magenta, dim, faint
		"good": {p.Good, h("#9ece6a")}, "bad": {p.Bad, h("#f7768e")}, "warn": {p.Warn, h("#e0af68")}, "info": {p.Info, h("#7dcfff")},
		"accent": {p.Accent, h("#bb9af7")}, "dim": {p.Dim, h("#565f89")}, "faint": {p.Faint, h("#3b4261")},
	} {
		if c[0] != c[1] || c[0].Kind != cell.KindRGB {
			t.Errorf("%s is %+v, want %+v", name, c[0], c[1])
		}
	}
	// the kinds of work: each has a colour of its own, and the main agent has the accent's
	if p.WorkColors[widget.WorkMain] != p.Accent {
		t.Errorf("the main agent is %+v, the accent is %+v", p.WorkColors[widget.WorkMain], p.Accent)
	}
	seen := map[cell.Color]int{}
	for i, c := range p.WorkColors {
		if c.Kind != cell.KindRGB {
			t.Errorf("work %d has no colour", i)
		}
		if j, ok := seen[c]; ok {
			t.Errorf("kinds of work %d and %d have the same colour", j, i)
		}
		seen[c] = i
	}
	if p.Mono {
		t.Error("the default palette is not mono")
	}
}

func TestShowMonoPaletteHasNoColour(t *testing.T) {
	m := widget.MonoPalette()
	if !m.Mono {
		t.Error("MonoPalette says it is not mono")
	}
	if m != (widget.Palette{Mono: true}) {
		t.Errorf("MonoPalette has colours in it: %+v", m)
	}
	// the zero Palette is the same as MonoPalette: what every widget draws with it is the same, styles included
	layers := []widget.Layer{{Name: "G0", Tokens: 4000}, {Name: "G1", Tokens: 1200}, {Name: "G5", Tokens: 300}}
	for _, w := range []int{20, 60, 120} {
		o := widget.NewStackOpts(w, 4500)
		if a, b := widget.StackTable(layers, o, widget.Palette{}), widget.StackTable(layers, o, m); !reflect.DeepEqual(a, b) {
			t.Errorf("the zero palette and MonoPalette draw the stack differently at %d", w)
		}
		showNoColour(t, "the stack without colours", widget.StackTable(layers, o, m))
	}
	if m.WorkStyle("code").FG != (cell.Color{}) {
		t.Error("a kind of work has a colour without a palette")
	}
}
