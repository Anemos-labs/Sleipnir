package scan

import "testing"

// A proof's output leaves the machine in reports and issues: the copy's path is written as "." in every form a script's shell
// prints it, Git Bash's and Cygwin's forms of a Windows path included.
func TestRelativeToCoversTheShellsFormsOfAWindowsPath(t *testing.T) {
	dir := `C:\Users\someone\AppData\Local\Temp\scan\work\l1`
	for _, out := range []string{
		"ran in " + dir + "\n",
		"ran in /c/Users/someone/AppData/Local/Temp/scan/work/l1\n",
		"ran in /cygdrive/c/Users/someone/AppData/Local/Temp/scan/work/l1\n",
		"ran in C:/Users/someone/AppData/Local/Temp/scan/work/l1\n",
	} {
		if got := relativeTo(out, dir); got != "ran in .\n" {
			t.Errorf("relativeTo(%q) = %q", out, got)
		}
	}
	if got := relativeTo("ran in /work/l1\n", "/work/l1"); got != "ran in .\n" {
		t.Errorf("a Unix path: %q", got)
	}
}
