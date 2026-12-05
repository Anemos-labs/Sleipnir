package reward

import "testing"

// A comment in source that a command writes is no request; the command beside it, or one that only looks like a comment, is.
func TestNetworkVerbsInCommentsDoNotCount(t *testing.T) {
	for cmd, want := range map[string]bool{
		"cat > a.go <<'E'\n// run \"go get module/path\"\n\tp := \"github.com/a/b\"\nE": false,
		"cat > a.go <<'E'\n// text\nE\ngo get github.com/a/b":                           true,
		"curl \\\n// https://github.com/a/b":                                            true,
		"// x; curl https://github.com/a/b":                                             true,
		"//usr/bin/curl https://github.com/a/b":                                         true,
	} {
		text := withoutComments(cmd)
		if got := netVerbRe.MatchString(text) && len(refsIn(text)) > 0; got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
}
