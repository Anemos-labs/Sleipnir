package plugin

import "github.com/anemos-labs/sleipnir/internal/browser"

// The needs of the built-in plugins (needs.go): what each program is, where
// its installers usually put it, and the package-manager commands that install
// it. Versions of tool servers are pinned, so a later session runs the same
// server the person installed.

const (
	blenderMCPVersion = "mcp-for-blender@2.2.0"
	reaVersion        = "rea-agents@6.7.0"
	playwrightVersion = "playwright@1.65.1"
)

var (
	needBlender = Need{ID: "blender", Title: "Blender", Homepage: "https://www.blender.org",
		Description: "the 3D suite the Blender skills drive (renders, models, GLB exports)",
		Commands:    []string{"blender"}, VersionArgs: []string{"--version"},
		Paths: map[string][]string{
			"darwin":  {"/Applications/Blender.app/Contents/MacOS/Blender", "~/Applications/Blender.app/Contents/MacOS/Blender"},
			"linux":   {"/snap/bin/blender", "/opt/blender*/blender", "~/blender*/blender", "~/.local/opt/blender*/blender", "~/.local/share/flatpak/exports/bin/org.blender.Blender", "/var/lib/flatpak/exports/bin/org.blender.Blender"},
			"windows": {"${ProgramFiles}/Blender Foundation/Blender*/blender.exe"},
		},
		Install: []InstallMethod{
			{ID: "brew", Title: "Homebrew", OS: []string{"darwin"}, Run: []string{"brew", "install", "--cask", "blender"}},
			{ID: "winget", Title: "winget", OS: []string{"windows"}, Run: []string{"winget", "install", "--id", "BlenderFoundation.Blender", "-e"}},
			// A user install needs Flathub as a user remote; many systems only add it system-wide.
			{ID: "flatpak", Title: "Flatpak (Flathub)", OS: []string{"linux"},
				Setup: [][]string{{"flatpak", "remote-add", "--user", "--if-not-exists", "flathub", "https://dl.flathub.org/repo/flathub.flatpakrepo"}},
				Run:   []string{"flatpak", "install", "--user", "-y", "--noninteractive", "flathub", "org.blender.Blender"}},
			{ID: "snap", Title: "Snap", OS: []string{"linux"}, Run: []string{"snap", "install", "blender", "--classic"},
				Note: "snap installs system-wide: your system asks for your password, and without a way to ask it fails with \"access denied\"; then run it with sudo in a terminal and use Locate"},
		}}
	needUV = Need{ID: "uv", Title: "uv", Homepage: "https://docs.astral.sh/uv/",
		Description: "the Python tool runner that starts the Blender tool server (uvx)",
		Commands:    []string{"uv", "uvx"}, VersionArgs: []string{"--version"},
		Paths: map[string][]string{
			"unix":    {"~/.local/bin/uv", "~/.cargo/bin/uv", "/opt/homebrew/bin/uv"},
			"windows": {"${USERPROFILE}/.local/bin/uv.exe"},
		},
		Install: []InstallMethod{
			{ID: "brew", Title: "Homebrew", OS: []string{"darwin"}, Run: []string{"brew", "install", "uv"}},
			{ID: "winget", Title: "winget", OS: []string{"windows"}, Run: []string{"winget", "install", "--id", "astral-sh.uv", "-e"}},
			{ID: "pipx", Title: "pipx", Run: []string{"pipx", "install", "uv"}},
		}}
	needBlenderMCP = Need{ID: "blender-mcp", Title: "Blender tool server", Homepage: "https://github.com/ahujasid/mcp-for-blender",
		Description: "Configuration does not check the connection. Open Blender with the MCP add-on enabled, then ask for get_addon_status to verify it.",
		MCP:         &NeedMCP{Name: "blender", Command: "uvx", Args: []string{blenderMCPVersion}},
		Install: []InstallMethod{
			// The add-on's installer only looks in ~/.config/blender (and the macOS and Windows
			// equivalents) and fails before Blender's first start; Blender itself knows its
			// folder, which for a Flatpak or Snap Blender is inside the sandbox's own home.
			{ID: "addon", Title: "Install the Blender add-on and connect", Connect: true,
				Env: map[string][]string{"BLENDERMCP_ADDONS_DIR": {"blender", "--background", "--factory-startup", "--python-expr",
					"import bpy; print('BLENDERMCP_ADDONS_DIR=' + bpy.utils.user_resource('SCRIPTS', path='addons', create=True))"}},
				Run:  []string{"uvx", blenderMCPVersion, "install-addon"},
				Note: "then in Blender enable the add-on (Edit > Preferences > Add-ons), open the BlenderMCP tab of the 3D view's sidebar and click Connect"},
			{ID: "connect", Title: "Connect only (the add-on is already installed)", Connect: true},
			{ID: "enable", Title: "Enable installed add-on and save Blender preferences",
				Run: []string{"blender", "--background", "--python-exit-code", "1", "--python-expr",
					`import bpy, addon_utils; bpy.ops.preferences.addon_enable(module='blender_mcp'); addon_utils.check('blender_mcp') == (True, True) or exit(1); 'FINISHED' in bpy.ops.wm.save_userpref() or exit(1)`},
				Note: "Close Blender before running this. Reopen it afterward and verify with get_addon_status."},
		}}
	needNode = Need{ID: "node", Title: "Node.js", Homepage: "https://nodejs.org",
		Description: "runs REA and the npx-based tools the reverse-engineering skills use",
		Commands:    []string{"node", "npm", "npx"}, VersionArgs: []string{"--version"},
		Paths: map[string][]string{
			"unix":    {"/opt/homebrew/bin/node", "/usr/local/bin/node"},
			"windows": {"${ProgramFiles}/nodejs/node.exe"},
		},
		Install: []InstallMethod{
			{ID: "brew", Title: "Homebrew", OS: []string{"darwin"}, Run: []string{"brew", "install", "node"}},
			{ID: "winget", Title: "winget", OS: []string{"windows"}, Run: []string{"winget", "install", "--id", "OpenJS.NodeJS.LTS", "-e"}},
		}}
	needREA = Need{ID: "rea", Title: "REA", Homepage: "https://github.com/morluto/rea",
		Description: "the reverse-engineering workbench's command line (rea), for binaries, packages and app bundles",
		Commands:    []string{"rea"},
		Install: []InstallMethod{
			{ID: "npm", Title: "npm (global)", Run: []string{"npm", "install", "-g", reaVersion},
				Note: "with a Node.js from the system's packages a global install fails with EACCES; set an npm prefix you own (npm config set prefix ~/.local) and run it again"},
		}}
	needREAMCP = Need{ID: "rea-mcp", Title: "REA tool server", Homepage: "https://github.com/morluto/rea",
		Description: "REA's evidence-recording tools for agents (MCP)",
		MCP:         &NeedMCP{Name: "rea", Command: "npx", Args: []string{"-y", reaVersion, "mcp"}},
		Install: []InstallMethod{
			{ID: "connect", Title: "Connect", Connect: true},
		}}
	needChrome = Need{ID: "chrome", Title: "Chrome or Chromium", Homepage: "https://www.chromium.org",
		Description: "the browser the browser tool runs headless, with a profile of its own (tools.browser_path names one installed elsewhere)",
		Commands:    browser.CommandNames, Paths: browser.InstallPaths,
		Install: []InstallMethod{
			{ID: "brew", Title: "Homebrew", OS: []string{"darwin"}, Run: []string{"brew", "install", "--cask", "google-chrome"}},
			{ID: "winget", Title: "winget", OS: []string{"windows"}, Run: []string{"winget", "install", "--id", "Google.Chrome", "-e"}},
			{ID: "playwright", Title: "Playwright's Chromium (no administrator rights)", Run: []string{"npx", "-y", playwrightVersion, "install", "chromium"}},
		}}
	needGH = Need{ID: "gh", Title: "GitHub CLI", Homepage: "https://cli.github.com", Required: true,
		Description: "opens pull requests, watches CI and merges for GitHub delivery; sign in with gh auth login",
		Commands:    []string{"gh"}, VersionArgs: []string{"--version"},
		Paths: map[string][]string{
			"unix":    {"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "/home/linuxbrew/.linuxbrew/bin/gh"},
			"windows": {"${ProgramFiles}/GitHub CLI/gh.exe"},
		},
		Install: []InstallMethod{
			{ID: "brew", Title: "Homebrew", OS: []string{"darwin", "linux"}, Run: []string{"brew", "install", "gh"}},
			{ID: "winget", Title: "winget", OS: []string{"windows"}, Run: []string{"winget", "install", "--id", "GitHub.cli", "-e"}},
		}}
)

// builtinNeeds are the needs of each built-in plugin.
var builtinNeeds = map[string][]Need{
	BuiltinSkills: {needBlender, needUV, needBlenderMCP, needNode, needREA, needREAMCP},
	Delivery:      {needGH},
	Browser:       {needChrome},
}
