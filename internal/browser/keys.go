package browser

import (
	"context"
	"fmt"
	"strings"
)

// keyDef is a key as the protocol sends it: its key value, its physical code, its Windows key code and the text it types.
type keyDef struct {
	key, code string
	vk        int
	text      string
}

// namedKeys are the keys press takes by name (case does not matter).
var namedKeys = map[string]keyDef{
	"enter": {"Enter", "Enter", 13, "\r"}, "tab": {"Tab", "Tab", 9, ""}, "escape": {"Escape", "Escape", 27, ""},
	"esc": {"Escape", "Escape", 27, ""}, "backspace": {"Backspace", "Backspace", 8, ""}, "delete": {"Delete", "Delete", 46, ""},
	"space": {" ", "Space", 32, " "}, "arrowup": {"ArrowUp", "ArrowUp", 38, ""}, "arrowdown": {"ArrowDown", "ArrowDown", 40, ""},
	"arrowleft": {"ArrowLeft", "ArrowLeft", 37, ""}, "arrowright": {"ArrowRight", "ArrowRight", 39, ""},
	"home": {"Home", "Home", 36, ""}, "end": {"End", "End", 35, ""}, "pageup": {"PageUp", "PageUp", 33, ""},
	"pagedown": {"PageDown", "PageDown", 34, ""},
}

// modifierBits are the protocol's modifier flags.
var modifierBits = map[string]int{"alt": 1, "control": 2, "ctrl": 2, "meta": 4, "cmd": 4, "command": 4, "shift": 8}

// parseKeys reads "Control+Shift+k" as its modifiers and its key.
func parseKeys(s string) (keyDef, int, error) {
	parts := strings.Split(strings.TrimSpace(s), "+")
	mods := 0
	for _, p := range parts[:len(parts)-1] {
		b, ok := modifierBits[strings.ToLower(strings.TrimSpace(p))]
		if !ok {
			return keyDef{}, 0, fmt.Errorf("%q is not a modifier (Alt, Control, Meta, Shift)", p)
		}
		mods |= b
	}
	last := parts[len(parts)-1]
	if k, ok := namedKeys[strings.ToLower(strings.TrimSpace(last))]; ok {
		return k, mods, nil
	}
	if r := []rune(last); len(r) == 1 {
		c := r[0]
		k := keyDef{key: string(c), text: string(c)}
		switch {
		case c >= 'a' && c <= 'z':
			k.code, k.vk = "Key"+strings.ToUpper(string(c)), int(c-'a'+'A')
		case c >= 'A' && c <= 'Z':
			k.code, k.vk = "Key"+string(c), int(c)
		case c >= '0' && c <= '9':
			k.code, k.vk = "Digit"+string(c), int(c)
		}
		return k, mods, nil
	}
	return keyDef{}, 0, fmt.Errorf("%q is not a key: one character, or Enter, Tab, Escape, Backspace, Delete, Space, ArrowUp, ArrowDown, ArrowLeft, ArrowRight, Home, End, PageUp, PageDown, with Control+, Shift+, Alt+ or Meta+ before it", last)
}

// key presses and releases a key combination.
func (t *Tab) key(ctx context.Context, keys string) error {
	k, mods, err := parseKeys(keys)
	if err != nil {
		return err
	}
	down := map[string]any{"type": "keyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}
	if k.text != "" && mods&^8 == 0 { // a shortcut (Control, Alt, Meta) types nothing
		down["text"] = k.text
	} else {
		down["type"] = "rawKeyDown"
	}
	if err := t.call(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return t.call(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "modifiers": mods}, nil)
}
