package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// browserUsage says what /browser takes.
const browserUsage = "usage: /browser (its tabs and the newest screenshot, saved to a file) | /browser shot [TAB] | /browser open URL | " +
	"/browser back|forward|reload | /browser tab ID | /browser point X Y [W H] NOTE (sends the agent what is there, with a picture)"

// browserSlash answers /browser: the session's browser in text, as the web page's Browser tab shows it in pictures. A pointing
// returns the message to send to the main agent.
func browserSlash(ctx context.Context, w io.Writer, s *session.Session, args []string) (send string) {
	m := s.Browser()
	if m == nil {
		fmt.Fprintln(w, "browser: off in this session (the Browser plugin)")
		return ""
	}
	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	switch sub {
	case "":
		printBrowser(w, s, m)
	case "shot":
		tab := ""
		if len(args) > 1 {
			tab = args[1]
		}
		shot, err := m.Watch(ctx, tab)
		if err != nil {
			fmt.Fprintln(w, "browser:", tools.SanitizeForTerminal(err.Error()))
			return ""
		}
		if p, err := saveShot(s, shot, "shot"); err != nil {
			fmt.Fprintln(w, "browser:", err)
		} else {
			fmt.Fprintf(w, "tab %s, %s: saved to %s\n", shot.Tab, tools.SanitizeForTerminal(shot.URL), p)
		}
	case "open":
		if len(args) < 2 {
			fmt.Fprintln(w, browserUsage)
			return ""
		}
		info, err := m.PersonOpen(ctx, "", args[1])
		if err != nil {
			fmt.Fprintln(w, "browser:", tools.SanitizeForTerminal(err.Error()))
			return ""
		}
		fmt.Fprintf(w, "tab %s: %s %q\n", info.ID, tools.SanitizeForTerminal(info.URL), tools.SanitizeForTerminal(info.Title))
	case "back", "forward", "reload":
		info, err := m.PersonHistory(ctx, "", map[string]int{"back": -1, "forward": 1, "reload": 0}[sub])
		if err != nil {
			fmt.Fprintln(w, "browser:", tools.SanitizeForTerminal(err.Error()))
			return ""
		}
		fmt.Fprintf(w, "tab %s: %s\n", info.ID, tools.SanitizeForTerminal(info.URL))
	case "tab":
		if len(args) < 2 {
			fmt.Fprintln(w, browserUsage)
			return ""
		}
		if err := m.Focus(args[1]); err != nil {
			fmt.Fprintln(w, "browser:", err)
			return ""
		}
		fmt.Fprintln(w, "showing tab", args[1])
	case "point":
		a, note, err := parsePoint(args[1:])
		if err != nil {
			fmt.Fprintln(w, "browser:", err)
			fmt.Fprintln(w, browserUsage)
			return ""
		}
		text, err := s.PointBrowser(ctx, "", a, note)
		if err != nil {
			fmt.Fprintln(w, "browser:", tools.SanitizeForTerminal(err.Error()))
			return ""
		}
		return text
	default:
		fmt.Fprintln(w, browserUsage)
	}
	return ""
}

// parsePoint reads X Y [W H] NOTE.
func parsePoint(args []string) (browser.Area, string, error) {
	nums := []float64{}
	i := 0
	for ; i < len(args) && i < 4; i++ {
		f, err := strconv.ParseFloat(args[i], 64)
		if err != nil {
			break
		}
		nums = append(nums, f)
	}
	if len(nums) != 2 && len(nums) != 4 {
		return browser.Area{}, "", fmt.Errorf("give a point (X Y) or a box (X Y W H) in CSS pixels of the page")
	}
	a := browser.Area{X: nums[0], Y: nums[1]}
	if len(nums) == 4 {
		a.W, a.H = nums[2], nums[3]
	}
	return a, strings.Join(args[i:], " "), nil
}

// printBrowser writes the browser's state: whether it runs, each tab with its page, its size and who acted in it last, and
// the newest screenshot an agent took, saved to a file that can be opened.
func printBrowser(w io.Writer, s *session.Session, m *browser.Manager) {
	st := m.State()
	if !st.Running {
		fmt.Fprintln(w, "browser: not running (an agent's first page starts it); /browser open URL opens one")
		return
	}
	fmt.Fprintf(w, "browser: %s, headless, %d tab(s)", st.Program, len(st.Tabs))
	if st.Offline {
		fmt.Fprint(w, ", the project's files only (the sandbox has no network)")
	}
	fmt.Fprintln(w)
	for _, t := range st.Tabs {
		mark := " "
		if t.ID == st.Focus {
			mark = "*"
		}
		fmt.Fprintf(w, "%s %s  %s %q  %dx%d  by %s", mark, t.ID, tools.SanitizeForTerminal(t.URL), tools.SanitizeForTerminal(firstText(t.Title, 60)), t.Width, t.Height, tools.SanitizeForTerminal(t.Agent))
		if t.Action != "" {
			fmt.Fprintf(w, " (%s, %s ago)", tools.SanitizeForTerminal(firstText(t.Action, 50)), time.Since(t.ActedAt).Round(time.Second))
		}
		fmt.Fprintln(w)
	}
	if shot := m.LastShot(); len(shot.Data) > 0 {
		if p, err := saveShot(s, shot, "last"); err == nil {
			fmt.Fprintf(w, "newest screenshot (%s, tab %s, %s ago): %s\n", tools.SanitizeForTerminal(shot.Agent), shot.Tab, time.Since(shot.At).Round(time.Second), p)
		}
	}
	fmt.Fprintln(w, "/browser shot saves a picture of the page now; /browser point X Y NOTE shows the agent a spot")
}

// saveShot writes a picture into the session's directory (browser/NAME.png or .jpg) and returns its path.
func saveShot(s *session.Session, shot browser.Shot, name string) (string, error) {
	dir := filepath.Join(s.Dir, "browser")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ext := ".png"
	if shot.Type == "image/jpeg" {
		ext = ".jpg"
	}
	p := filepath.Join(dir, name+ext)
	if err := os.WriteFile(p, shot.Data, 0o600); err != nil {
		return "", err
	}
	return p, nil
}
