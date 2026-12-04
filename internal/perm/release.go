package perm

import (
	"regexp"
	"slices"
	"strings"
)

// releaseTools are programs that publish packages, images, sites or merge requests, with the subcommands that do (nil: every use).
var releaseTools = map[string][]string{
	"npm": {"publish", "unpublish"}, "pnpm": {"publish"}, "yarn": {"publish", "npm publish"}, "bun": {"publish"}, "lerna": {"publish"},
	"changeset": {"publish"}, "semantic-release": nil, "release-it": nil, "gh-pages": nil,
	"cargo": {"publish", "yank"}, "twine": {"upload"}, "uv": {"publish"}, "poetry": {"publish"}, "flit": {"publish"}, "hatch": {"publish"}, "pdm": {"publish"},
	"gem": {"push"}, "mvn": {"deploy"}, "mvnw": {"deploy"}, "gradle": {"publish"}, "gradlew": {"publish"}, "dotnet": {"nuget push"},
	"docker": {"push", "image push", "compose push"}, "podman": {"push", "image push"}, "helm": {"push"}, "goreleaser": {"release"},
	"vercel": nil, "netlify": {"deploy"}, "wrangler": {"deploy", "publish"}, "firebase": {"deploy"}, "fly": {"deploy"}, "flyctl": {"deploy"},
	"glab": {"mr create", "mr merge", "mr note", "mr update", "mr close", "issue create", "issue note", "issue close", "issue update", "release create", "repo create", "repo fork", "snippet create"},
	"hub":  {"push", "pull-request", "fork", "create", "release create", "issue create", "merge", "gist create"},
}

var (
	rehearsalRE = regexp.MustCompile(`^(--dry-run(=true)?|--snapshot|--help|-h|--version|--skip=publish)$`)
	hostAPIRE   = regexp.MustCompile(`(?i)^(https?://)?([^/@]*@)?((api|uploads)\.github\.com|[^/]*gitlab[^/]*/api/|codeberg\.org/api/)`)
	methodRE    = regexp.MustCompile(`(?i)^(POST|PUT|PATCH|DELETE)$`)
)

// releases reports whether a command publishes with a release tool, or writes to a code host's API with curl, and says what it is. A
// dry run and a registry on this machine do not publish.
func releases(prog string, args []string) (string, bool) {
	prog, args = runnerTarget(prog, args)
	if slices.ContainsFunc(args, func(a string) bool {
		return rehearsalRE.MatchString(a) || strings.Contains(a, "localhost") || strings.Contains(a, "127.0.0.1")
	}) {
		return "", false
	}
	if prog == "curl" || prog == "wget" {
		// a configuration file may name the address and the data, out of sight: it counts as a write
		hidden := slices.ContainsFunc(args, func(a string) bool {
			return a == "-K" || strings.HasPrefix(a, "--config") || prog == "curl" && len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsRune(a, 'K') ||
				prog == "wget" && (a == "-e" || strings.HasPrefix(a, "--execute"))
		})
		return "a write to a code host's API", hidden || slices.ContainsFunc(args, hostAPIRE.MatchString) && sendsData(args)
	}
	subs, ok := releaseTools[prog]
	if !ok {
		return "", false
	}
	if subs == nil {
		return prog, true
	}
	line := strings.Join(operands(args), " ") + " "
	for _, s := range subs {
		if strings.HasPrefix(line, s+" ") || (strings.HasPrefix(prog, "mvn") || strings.HasPrefix(prog, "gradle")) && slices.Contains(args, s) {
			return prog + " " + s, true
		}
	}
	return prog + " --push", (prog == "docker" || prog == "podman") && slices.Contains(args, "--push")
}

// runnerTarget is the program that a package runner starts (npx, npm exec, pnpm dlx, python -m), with its arguments.
func runnerTarget(prog string, args []string) (string, []string) {
	switch {
	case prog == "npx" || prog == "bunx" || prog == "pnpx" || prog == "uvx":
	case (prog == "npm" || prog == "pnpm" || prog == "yarn" || prog == "bun") && len(args) > 0 && (args[0] == "exec" || args[0] == "dlx" || args[0] == "x"):
		args = args[1:]
	case strings.HasPrefix(prog, "python") && len(args) > 1 && args[0] == "-m":
		return args[1], args[2:]
	default:
		return prog, args
	}
	w := words(args, map[string]bool{"-p": true, "--package": true})
	if len(w) == 0 {
		return prog, args
	}
	name := w[0]
	if i := strings.LastIndexByte(name, '@'); i > 0 {
		name = name[:i]
	}
	if name == "@changesets/cli" {
		name = "changeset"
	}
	return name, w[1:]
}

// sendsData reports whether a curl or wget command line sends a body or names a writing method.
func sendsData(args []string) bool {
	for i, a := range args {
		name, val, has := strings.Cut(a, "=")
		if len(a) > 1 && a[0] == '-' && a[1] != '-' {
			name, val, has = shortOption(a, "XdFT")
		}
		switch name {
		case "-d", "-F", "-T", "--form", "--json", "--upload-file", "--post-data", "--post-file", "--body-data", "--body-file":
			return true
		case "-X", "--request", "--method":
			if !has && i+1 < len(args) {
				val = args[i+1]
			}
			if methodRE.MatchString(val) {
				return true
			}
		}
		if strings.HasPrefix(name, "--data") {
			return true
		}
	}
	return false
}

var (
	codeHostRE = regexp.MustCompile(`(?i)github|gitlab|bitbucket|gitea|forgejo|codeberg`)
	// hostWriteRE are tool names only a code host's server has, for changes there: they count whatever the server is called
	hostWriteRE = regexp.MustCompile(`(?i)pull_?request|merge_?request|push_?files|create_?or_?update_?file|fork_?repo|create_?repo|create_?branch|gist`)
	readToolRE  = regexp.MustCompile(`^(get|list|search|read|view|fetch|download|find|show)([_A-Z-]|$)|[_-](get|list|search|read)$`)
)

// mcpPublishes reports whether a tool of an MCP server for a code host may change something there: one whose name does not say that
// it only reads.
func mcpPublishes(tool string) (string, bool) {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	server, name, found := strings.Cut(rest, "__")
	if !ok || !found || !codeHostRE.MatchString(server) && !hostWriteRE.MatchString(name) {
		return "", false
	}
	return "the tool " + tool, !readToolRE.MatchString(name)
}
