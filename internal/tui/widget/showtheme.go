// The palette of the signature widgets (the prompt stack, the cache sparkline, the TTL clock, the fold animation) and of the
// full-screen views. It is deliberately small and local to these widgets: the maintainer unifies it with the
// text widgets' Theme later, so nothing here is referenced by name outside the files of these widgets.

package widget

import "github.com/anemos-labs/sleipnir/internal/tui/cell"

// Palette is the colours the signature widgets draw with. A widget never decides state by colour alone: glyphs, words and
// the Bold and Dim attributes carry the same information, so MonoPalette (no colours at all) stays fully readable and draws
// the same characters as DefaultPalette.
//
// The zero Palette is the same as MonoPalette.
type Palette struct {
	// LayerColors are the colours of prompt layers G0..G6, from cold (stable) to hot (volatile): indigo, blue, teal, green,
	// yellow, orange, red.
	LayerColors [7]cell.Color
	// Good is a hit or a pass, Bad a miss, a stuck agent or an error, Warn a wait or a warning, Info a neutral highlight,
	// Accent the harness itself (violet).
	Good, Bad, Warn, Info, Accent cell.Color
	// Dim is secondary text, Faint borders and empty tracks.
	Dim, Faint cell.Color
	// WorkColors colour agents by the kind of work they do (WorkMain to WorkDocs; WorkColor maps a kind's name to its index).
	WorkColors [7]cell.Color
	// Mono says that the terminal shows no colours. It is also implied when every colour
	// is the default one.
	Mono bool
}

// DefaultPalette is the palette of the design sketches (docs/design/ux/sketchlib.py PAL and LAYER), for a dark terminal.
func DefaultPalette() Palette {
	h := cell.Hex
	return Palette{
		LayerColors: [7]cell.Color{h("#4c6fd0"), h("#7aa2f7"), h("#2ac3de"), h("#9ece6a"), h("#e0af68"), h("#ff9e64"), h("#f7768e")},
		Good:        h("#9ece6a"),
		Bad:         h("#f7768e"),
		Warn:        h("#e0af68"),
		Info:        h("#7dcfff"),
		Accent:      h("#bb9af7"),
		Dim:         h("#565f89"),
		Faint:       h("#3b4261"),
		WorkColors: [7]cell.Color{
			h("#bb9af7"), h("#e0af68"), h("#7aa2f7"), h("#9ece6a"), h("#ff9e64"), h("#73daca"), h("#7dcfff"),
		},
	}
}

// MonoPalette has no colours: every colour is the terminal's own. What colour would say is said by glyphs, words, Bold and
// Dim instead.
func MonoPalette() Palette { return Palette{Mono: true} }

// noColour reports whether p draws without colours.
func (p Palette) noColour() bool { return p.Mono || p == (Palette{}) }

// showFG creates a style that sets only the foreground color.
func showFG(c cell.Color) cell.Style { return cell.Style{FG: c} }

// dimSt is secondary text: the Dim colour, or the Dim attribute when there is no colour to be dim in.
func (p Palette) dimSt() cell.Style {
	if p.Dim == (cell.Color{}) {
		return cell.Style{Attr: cell.Dim}
	}
	return showFG(p.Dim)
}

// faintSt is for borders and empty tracks.
func (p Palette) faintSt() cell.Style {
	if p.Faint == (cell.Color{}) {
		return cell.Style{Attr: cell.Dim}
	}
	return showFG(p.Faint)
}

// goodSt returns the palette's success foreground style.
func (p Palette) goodSt() cell.Style { return showFG(p.Good) }

// badSt returns the palette's error foreground style with bold emphasis.
func (p Palette) badSt() cell.Style { return showFG(p.Bad).With(cell.Bold) }

// warnSt returns the palette's warning foreground style.
func (p Palette) warnSt() cell.Style { return showFG(p.Warn) }

// infoSt returns the palette's informational foreground style.
func (p Palette) infoSt() cell.Style { return showFG(p.Info) }

// accentSt returns the palette's accent foreground style.
func (p Palette) accentSt() cell.Style { return showFG(p.Accent) }

// layerCol is the colour of prompt layer i; an index outside G0..G6 is clamped.
func (p Palette) layerCol(i int) cell.Color {
	return p.LayerColors[showClamp(i, 0, len(p.LayerColors)-1)]
}

// layerSt is the style of a bright (cached) cell of layer i.
func (p Palette) layerSt(i int) cell.Style { return showFG(p.layerCol(i)) }

// The kinds of work an agent does, as indexes into Palette.WorkColors: the main agent the person talks to, and the kinds of work
// a child agent is started for (internal/tree).
const (
	WorkMain = iota
	WorkPlan
	WorkCode
	WorkTest
	WorkReview
	WorkResearch
	WorkDocs
)

// WorkColor is the index into Palette.WorkColors of a kind of work by its name ("main", "plan", "code", "test", "review",
// "research", "docs"); a name it does not know is code's.
func WorkColor(work string) int {
	switch work {
	case "main":
		return WorkMain
	case "plan":
		return WorkPlan
	case "test":
		return WorkTest
	case "review":
		return WorkReview
	case "research":
		return WorkResearch
	case "docs":
		return WorkDocs
	}
	return WorkCode
}

// WorkStyle is the style of the name of an agent that does the kind of work: its colour, bold.
func (p Palette) WorkStyle(work string) cell.Style {
	return showFG(p.WorkColors[WorkColor(work)]).With(cell.Bold)
}

// fade mixes colour c towards the Faint colour by t percent (0 keeps c). Only 24-bit colours can be mixed; any other colour
// comes back as it is and the caller adds the Dim attribute instead (fadeSt does both).
func (p Palette) fade(c cell.Color, t int) cell.Color {
	if c.Kind != cell.KindRGB || p.Faint.Kind != cell.KindRGB || t <= 0 {
		return c
	}
	t = showClamp(t, 0, 100)
	mix := func(a, b uint8) uint8 { return uint8((int(a)*(100-t) + int(b)*t + 50) / 100) }
	return cell.RGB(mix(c.R, p.Faint.R), mix(c.G, p.Faint.G), mix(c.B, p.Faint.B))
}

// fadeSt is the style of colour c faded by t percent. Where fading cannot be done in colour (a palette of 16 colours, or none)
// the Dim attribute stands in for it, from 30 percent on: a slight cooling is not worth dimming for.
func (p Palette) fadeSt(c cell.Color, t int) cell.Style {
	if t <= 0 {
		return showFG(c)
	}
	if f := p.fade(c, t); f != c {
		return showFG(f)
	}
	if t >= 30 {
		return showFG(c).With(cell.Dim)
	}
	return showFG(c)
}
