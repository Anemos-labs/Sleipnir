package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strconv"
	"strings"
	"time"
)

// Area is what the person points at, in CSS pixels of the viewport: a point (W and H zero) or a box.
type Area struct {
	X, Y, W, H float64
}

// Element describes the element under a pointed spot.
type Element struct {
	Role     string `json:"role,omitempty"`
	Name     string `json:"name,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Text     string `json:"text,omitempty"`
	Selector string `json:"selector,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Box      Box    `json:"box"`
}

// Pointing is what the person pointed at in a tab: where, the element there, the page, and a crop of the picture with the
// spot marked.
type Pointing struct {
	Tab      string
	Agent    string
	URL      string
	Title    string
	Area     Area
	Viewport Viewport
	Element  Element
	Crop     []byte // PNG
	Note     string
}

// describeFn runs on the element under the spot and returns its tag, its text and a CSS selector that finds it.
const describeFn = `function(){
	const el = this.nodeType === 1 ? this : this.parentElement; if (!el) return '{}';
	const ok = s => /^[A-Za-z_][\w-]*$/.test(s), parts = [];
	for (let e = el; e && e.nodeType === 1 && parts.length < 6; e = e.parentElement) {
		if (e.id && ok(e.id)) { parts.unshift('#' + e.id); break; }
		let p = e.tagName.toLowerCase(); const cls = [...e.classList].filter(ok).slice(0, 2); if (cls.length) p += '.' + cls.join('.');
		const par = e.parentElement; if (par) { const same = [...par.children].filter(c => c.tagName === e.tagName); if (same.length > 1) p += ':nth-of-type(' + (same.indexOf(e) + 1) + ')'; }
		parts.unshift(p);
	}
	const r = el.getBoundingClientRect();
	return JSON.stringify({tag: el.tagName.toLowerCase(), text: (el.innerText || el.textContent || el.value || el.alt || '').trim().replace(/\s+/g, ' ').slice(0, 300),
		selector: parts.join(' > '), box: {X: r.x, Y: r.y, W: r.width, H: r.height}});
}`

// Point describes what the person points at in tab id (the tab acted in last when id is "") and crops the picture around it.
func (m *Manager) Point(ctx context.Context, id string, a Area, note string) (Pointing, error) {
	m.mu.Lock()
	if id == "" {
		id = m.focus
	}
	t := m.tabs[id]
	m.mu.Unlock()
	if t == nil {
		return Pointing{}, errors.New("no page is open in the browser")
	}
	info := t.Info()
	v := Viewport{Width: info.Width, Height: info.Height, Mobile: info.Mobile}
	if a.X < 0 || a.Y < 0 || a.X >= float64(v.Width) || a.Y >= float64(v.Height) || a.W < 0 || a.H < 0 {
		return Pointing{}, fmt.Errorf("(%.0f, %.0f) is outside the %d×%d page", a.X, a.Y, v.Width, v.Height)
	}
	a.W, a.H = min(a.W, float64(v.Width)-a.X), min(a.H, float64(v.Height)-a.Y)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p := Pointing{Tab: t.id, Agent: info.Agent, URL: info.URL, Title: info.Title, Area: a, Viewport: v, Note: strings.TrimSpace(note)}
	cx, cy := a.X+a.W/2, a.Y+a.H/2
	var loc struct {
		Backend int64 `json:"backendNodeId"`
	}
	if t.call(ctx, "DOM.getNodeForLocation", map[string]any{"x": int(cx), "y": int(cy), "includeUserAgentShadowDOM": false, "ignorePointerEventsNone": true}, &loc) == nil && loc.Backend > 0 {
		p.Element.Ref = "e" + strconv.FormatInt(loc.Backend, 10)
		if s, err := t.callOn(ctx, loc.Backend, describeFn, nil); err == nil {
			_ = json.Unmarshal([]byte(s), &p.Element)
		}
		var ax struct {
			Nodes []axNode `json:"nodes"`
		}
		if t.call(ctx, "Accessibility.getPartialAXTree", map[string]any{"backendNodeId": loc.Backend, "fetchRelatives": false}, &ax) == nil {
			for _, n := range ax.Nodes {
				if n.Backend == loc.Backend {
					p.Element.Role, p.Element.Name = n.Role.str(), clip(strings.Join(strings.Fields(n.Name.str()), " "), 200)
				}
			}
		}
	}
	shot, err := t.capture(ctx, map[string]any{"format": "png"})
	if err != nil {
		return Pointing{}, fmt.Errorf("the page could not be pictured: %w", err)
	}
	if p.Crop, err = cropMark(shot, a); err != nil {
		return Pointing{}, err
	}
	return p, nil
}

// cropMark cuts the part of a PNG around the area (a margin around a box, 480×320 around a point) and draws the area on it:
// the box's outline, or a ring around the point.
func cropMark(pngData []byte, a Area) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, fmt.Errorf("the picture of the page cannot be read: %w", err)
	}
	b := img.Bounds()
	var r image.Rectangle
	if a.W > 0 || a.H > 0 {
		r = image.Rect(int(a.X)-32, int(a.Y)-32, int(a.X+a.W)+32, int(a.Y+a.H)+32)
	} else {
		r = image.Rect(int(a.X)-240, int(a.Y)-160, int(a.X)+240, int(a.Y)+160)
	}
	r = r.Intersect(b)
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	mark := color.RGBA{R: 230, G: 30, B: 60, A: 255}
	off := r.Min
	if a.W > 0 || a.H > 0 {
		x0, y0, x1, y1 := int(a.X)-off.X, int(a.Y)-off.Y, int(a.X+a.W)-off.X, int(a.Y+a.H)-off.Y
		for w := 0; w < 3; w++ {
			for x := x0 - w; x <= x1+w; x++ {
				out.Set(x, y0-w, mark)
				out.Set(x, y1+w, mark)
			}
			for y := y0 - w; y <= y1+w; y++ {
				out.Set(x0-w, y, mark)
				out.Set(x1+w, y, mark)
			}
		}
	} else {
		cx, cy := int(a.X)-off.X, int(a.Y)-off.Y
		for y := cy - 22; y <= cy+22; y++ {
			for x := cx - 22; x <= cx+22; x++ {
				d := (x-cx)*(x-cx) + (y-cy)*(y-cy)
				if d >= 17*17 && d <= 21*21 || d <= 3*3 {
					out.Set(x, y, mark)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Message is the text of the message that carries a pointing to the agent; image is the token that attaches the crop.
func (p Pointing) Message(image string) string {
	var b strings.Builder
	b.WriteString("I am pointing at the page in the browser")
	fmt.Fprintf(&b, " (tab %s", p.Tab)
	switch p.Agent {
	case "":
	case Person: // the message is the person's own words: the person is "me" in it
		b.WriteString(", last driven by me")
	default:
		fmt.Fprintf(&b, ", last driven by %s", p.Agent)
	}
	fmt.Fprintf(&b, "): %s", p.URL)
	if p.Title != "" {
		fmt.Fprintf(&b, " %q", clip(p.Title, 120))
	}
	b.WriteString("\n")
	if p.Area.W > 0 || p.Area.H > 0 {
		fmt.Fprintf(&b, "Where: the box from (%.0f, %.0f), %.0f×%.0f CSS pixels", p.Area.X, p.Area.Y, p.Area.W, p.Area.H)
	} else {
		fmt.Fprintf(&b, "Where: the point (%.0f, %.0f)", p.Area.X, p.Area.Y)
	}
	fmt.Fprintf(&b, " of the %d×%d viewport (the picture marks it in red).\n", p.Viewport.Width, p.Viewport.Height)
	if e := p.Element; e.Tag != "" || e.Role != "" {
		b.WriteString("The element there:")
		if e.Role != "" {
			fmt.Fprintf(&b, " %s", e.Role)
		}
		if e.Name != "" {
			fmt.Fprintf(&b, " %q", e.Name)
		}
		if e.Tag != "" {
			fmt.Fprintf(&b, " <%s>", e.Tag)
		}
		if e.Selector != "" {
			fmt.Fprintf(&b, ", selector %s", e.Selector)
		}
		if e.Ref != "" {
			fmt.Fprintf(&b, ", ref %s", e.Ref)
		}
		if e.Text != "" && e.Text != e.Name {
			fmt.Fprintf(&b, ", text %q", clip(e.Text, 200))
		}
		b.WriteString(".\n")
	}
	if p.Note != "" {
		b.WriteString("\n" + p.Note + "\n")
	}
	if image != "" {
		b.WriteString(image)
	}
	return strings.TrimRight(b.String(), "\n")
}
