package perm

import (
	"path"

	"github.com/anemos-labs/sleipnir/internal/shellparse"
)

// installSubcommands are, per program, the subcommands that install, remove or download packages.
var installSubcommands = map[string][]string{
	"npm": {"install", "i", "ci", "add", "update", "upgrade", "exec", "publish"}, "pnpm": {"install", "i", "add", "update", "dlx", "publish"},
	"yarn": {"install", "add", "upgrade", "dlx", "publish"}, "bun": {"install", "i", "add", "update", "x"},
	"pip": {"install", "download", "uninstall"}, "pip3": {"install", "download", "uninstall"}, "uv": {"pip", "add", "sync", "tool", "run"}, "poetry": {"install", "add", "update"},
	"go": {"get", "install"}, "cargo": {"install", "add", "update", "fetch", "publish"}, "gem": {"install", "update"},
	"bundle": {"install", "update"}, "composer": {"install", "require", "update"}, "dotnet": {"add", "restore", "tool"},
	"mvn": {"install", "deploy", "dependency:get"}, "python": {"-m"}, "python3": {"-m"},
}

// programBase is the name a command word runs a program of: its last path element (.venv/bin/pip is pip), or "" for a word the
// shell builds when it runs.
func programBase(prog string) string {
	if prog == "" || dynamicProgram(prog) {
		return ""
	}
	return path.Base(prog)
}

// installs reports whether a command installs, removes or downloads packages: a subcommand of installSubcommands, and for python -m the
// module pip. prog is the program's base name (programBase); python3.12 and pip3.12 are python and pip3.
func installs(prog string, args []string) bool {
	if shellparse.InterpreterName(prog) == "python" {
		prog = "python"
	} else if pipName(prog) {
		prog = "pip3"
	}
	subs, ok := installSubcommands[prog]
	if !ok || len(args) == 0 {
		return false
	}
	for i, arg := range args {
		if prog == "python" || prog == "python3" {
			if arg == "-m" && i+1 < len(args) && (args[i+1] == "pip" || args[i+1] == "ensurepip") {
				return true
			}
			continue
		}
		for _, s := range subs {
			if arg == s {
				return true
			}
		}
	}
	return false
}
