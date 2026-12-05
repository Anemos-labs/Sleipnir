package web

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// The shipped page is wired to the live API: the test hooks of the node tests stay under internal/web/uidev (outside the embed), and no
// file of a page made of sample data or a simulation (the retired reference page) may come back into it. This test fails when one of
// those files is embedded, when index.html loads one, or when a shipped script touches a sample pack, a simulation or the test hooks.

// mockOnly are the files of a page made of sample data and a simulation, and the test hooks: none of them is shipped.
var mockOnly = []string{"data.js", "outputs.js", "cli-spec.js", "10-fixtures.js", "11-data-adapter.js", "40-scripts.js", "95-kit.js", "zz-test-hooks.js", "hooks-real.js"}

func TestSampleDataAndTheSimulationAreNotShipped(t *testing.T) {
	files := embeddedFiles(t)
	html := files["index.html"]
	if html == "" {
		t.Fatal("no index.html is embedded")
	}
	for name := range files {
		for _, m := range mockOnly {
			if path.Base(name) == m {
				t.Errorf("%s is embedded: the files of the reference page that only exist for its simulation and sample data"+
					" live in internal/web/uidev", name)
			}
		}
	}
	scripts := regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=\s*["']([^"']+)["']`).FindAllStringSubmatch(html, -1)
	if len(scripts) == 0 {
		t.Fatal("index.html loads no script")
	}
	loaded := map[string]bool{}
	for _, s := range scripts {
		loaded[path.Base(s[1])] = true
		for _, m := range mockOnly {
			if path.Base(s[1]) == m {
				t.Errorf("index.html loads %s", s[1])
			}
		}
	}
	for _, need := range []string{"api.js", "11-data-live.js", "live.js", "99-app.js"} {
		if !loaded[need] {
			t.Errorf("index.html does not load %s: the page would not reach the server", need)
		}
	}
	if strings.Contains(html, "mockchip") || strings.Contains(html, "MOCK · sample data") {
		t.Error("index.html still shows the chip that marks sample data")
	}
	reach := regexp.MustCompile(`\bSL\.FX\b|\bSLDATA\b|\bSLCLISPEC\b|\bSL\.scripts\b|window\.__SL\b|\bSL\.test\s*=`)
	for name, src := range files {
		if path.Ext(name) != ".js" && path.Ext(name) != ".html" {
			continue
		}
		if loc := reach.FindStringIndex(src); loc != nil {
			t.Errorf("%s:%d reaches the sample pack, the simulation or the test hooks: %q", name, strings.Count(src[:loc[0]], "\n")+1, src[loc[0]:loc[1]])
		}
	}
}
