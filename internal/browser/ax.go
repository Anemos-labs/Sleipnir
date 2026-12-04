package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// axNode is a node of the accessibility tree as the protocol gives it.
type axNode struct {
	NodeID   string   `json:"nodeId"`
	Ignored  bool     `json:"ignored"`
	Role     *axValue `json:"role"`
	Name     *axValue `json:"name"`
	Value    *axValue `json:"value"`
	Props    []axProp `json:"properties"`
	Children []string `json:"childIds"`
	Backend  int64    `json:"backendDOMNodeId"`
}

// axValue is a value of the tree: a string, a number or a boolean.
type axValue struct {
	Value json.RawMessage `json:"value"`
}

// str is the value as text.
func (v *axValue) str() string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(v.Value, &s) == nil {
		return s
	}
	return string(v.Value)
}

// axProp is a property of a node (focusable, checked, level...).
type axProp struct {
	Name  string   `json:"name"`
	Value *axValue `json:"value"`
}

// actionable are the roles a person acts on; each gets a ref.
var actionable = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true, "checkbox": true, "radio": true,
	"switch": true, "slider": true, "spinbutton": true, "tab": true, "menuitem": true, "menuitemcheckbox": true,
	"menuitemradio": true, "option": true, "listbox": true, "treeitem": true, "textarea": true, "ComboBoxMenuButton": true,
	"PopUpButton": true, "ToggleButton": true, "DisclosureTriangle": true,
}

// structural are roles that only group what they hold: they are not printed unless they have a name.
var structural = map[string]bool{
	"generic": true, "none": true, "presentation": true, "group": true, "Section": true, "LayoutTable": true,
	"LayoutTableRow": true, "LayoutTableCell": true, "Pre": true, "Div": true, "Ruby": true, "superscript": true,
	"subscript": true, "emphasis": true, "paragraph": true, "LabelText": true, "blockquote": true, "strong": true, "time": true, "mark": true, "Abbr": true,
}

// Tree returns the page's accessibility tree as indented lines, an actionable element marked with its ref ([e42]), at most
// limit bytes; cut says it was cut.
func (t *Tab) Tree(ctx context.Context, agent string, limit int) (text string, cut bool, err error) {
	t.begin(agent, "read")
	defer t.end()
	var r struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := t.call(ctx, "Accessibility.getFullAXTree", map[string]any{}, &r); err != nil {
		return "", false, err
	}
	if len(r.Nodes) == 0 {
		return "(the page is empty)", false, nil
	}
	nodes := make(map[string]*axNode, len(r.Nodes))
	for i := range r.Nodes {
		nodes[r.Nodes[i].NodeID] = &r.Nodes[i]
	}
	w := &treeWriter{nodes: nodes, limit: limit}
	w.walk(&r.Nodes[0], 0, "")
	w.flush()
	return strings.TrimRight(w.b.String(), "\n"), w.cut, nil
}

// treeWriter prints a tree within a byte limit.
type treeWriter struct {
	nodes  map[string]*axNode
	b      strings.Builder
	limit  int
	cut    bool
	text   []string // text waiting to be printed as one line
	tdepth int
}

// line prints one line at depth, unless the limit is reached.
func (w *treeWriter) line(depth int, s string) {
	if w.cut {
		return
	}
	s = strings.Repeat("  ", min(depth, 12)) + s + "\n"
	if w.b.Len()+len(s) > w.limit {
		w.cut = true
		return
	}
	w.b.WriteString(s)
}

// flush prints the waiting text.
func (w *treeWriter) flush() {
	if len(w.text) > 0 {
		w.line(w.tdepth, "text: "+clip(strings.Join(w.text, " "), 600))
		w.text = nil
	}
}

// walk prints a node and what it holds. parentName is the name of the nearest printed node, which a text child repeating it
// does not print again.
func (w *treeWriter) walk(n *axNode, depth int, parentName string) {
	if w.cut || depth > 60 {
		return
	}
	role := n.Role.str()
	name := strings.Join(strings.Fields(n.Name.str()), " ")
	kids := func(d int, pn string) {
		for _, id := range n.Children {
			if c := w.nodes[id]; c != nil {
				w.walk(c, d, pn)
			}
		}
	}
	switch {
	case n.Ignored || role == "InlineTextBox" || role == "LineBreak":
		kids(depth, parentName)
		return
	case role == "StaticText":
		if name != "" && name != parentName {
			if len(w.text) == 0 {
				w.tdepth = depth
			}
			w.text = append(w.text, name)
		}
		return
	case role == "RootWebArea" || role == "WebArea":
		kids(depth, name)
		return
	case structural[role] && name == "":
		kids(depth, parentName)
		return
	}
	w.flush()
	s := role
	if name != "" {
		s += " " + strconv.Quote(clip(name, 200))
	}
	if v := strings.TrimSpace(n.Value.str()); v != "" && v != name {
		s += " value=" + strconv.Quote(clip(v, 200))
	}
	focusable := false
	for _, p := range n.Props {
		v := p.Value.str()
		switch p.Name {
		case "focusable":
			focusable = v == "true"
		case "checked", "pressed", "selected", "expanded":
			if v != "" && v != "false" {
				s += " " + p.Name
				if v != "true" {
					s += "=" + v
				}
			}
		case "disabled", "required", "invalid", "readonly":
			if v == "true" {
				s += " " + p.Name
			}
		case "level":
			s += " level=" + v
		case "url":
			if role == "link" && v != "" {
				s += " → " + clip(v, 200)
			}
		}
	}
	if n.Backend > 0 && (actionable[role] || focusable && name != "") {
		s += fmt.Sprintf(" [e%d]", n.Backend)
	}
	w.line(depth, s)
	kids(depth+1, name)
	w.flush()
}
