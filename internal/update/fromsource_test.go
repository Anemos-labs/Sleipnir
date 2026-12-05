package update

import "testing"

// A build that is not a release (a checkout's pseudo-version, a +dirty build, dev, one go run made) never replaces itself with a
// release, whichever interface asks: the terminal's command and the web page decide alike.
func TestFromSourceKnowsEveryBuildThatIsNotARelease(t *testing.T) {
	for _, c := range []struct {
		version, exe string
		want         bool
	}{
		{"v0.2.28", "/usr/local/bin/sleipnir", false},
		{"0.2.28", "/usr/local/bin/sleipnir", false},
		{"dev", "/usr/local/bin/sleipnir", true},
		{"v0.2.29-0.20261204101112-abcdef123456", "/home/u/go/bin/sleipnir", true},
		{"v0.2.28+dirty", "/home/u/src/sleipnir/bin/sleipnir", true},
		{"v0.2.28", "/tmp/go-build123/b001/exe/sleipnir", true},
	} {
		if got := FromSource(c.version, c.exe); got != c.want {
			t.Errorf("FromSource(%q, %q) = %v, want %v", c.version, c.exe, got, c.want)
		}
	}
}
