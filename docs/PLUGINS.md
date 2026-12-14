# Plugins

Everything Sleipnir does beyond a small core is a plugin you can switch on and off: each tool family, skills, custom
commands, hooks, instruction files, child agents, standing goals, GitHub delivery, the project survey,
the update check, and every view of the web page. The core (the agent loop, the session log, the configuration, the
providers, the page's shell and the checkpoints every edit is recorded through) is listed too, with the reason it stays on.

A plugin is a manifest that says what it is, what it needs and what it
adds; a small kernel turns plugins on in dependency order and turns them off again by undoing exactly what each added.
Nothing outside the kernel decides whether a feature exists.

## Switching plugins

Three ways, all writing the same configuration key:

| Where | How |
|---|---|
| Terminal | `sleipnir plugins` lists them; `sleipnir plugins disable web`, `enable scan`, `reset web`, `info goal` |
| Any chat | `/plugins` lists what is off, pending or changed; `/plugins disable web` |
| Web page | the **Plugins** view: a switch per plugin, a profile picker, and *Just me* or *This project* |

A running session keeps the plugins it started with. A change applies when the session starts again (`/restart`, or *Apply*
on the Plugins page); until then the page shows the row as *applies on restart*.

```json
// ~/.sleipnir/config.json, .sleipnir/config.json or .sleipnir/config.local.json
{
  "plugins": {
    "profile": "standard",
    "enabled": {"web": false, "scan": true},
    "settings": {"hello": {"greeting": "Hi"}}
  }
}
```

Writes are minimal: a choice equal to what the profile already gives removes the row instead of writing it, so the file
holds only what you changed. Switching a plugin on in the project's file needs the project to be trusted
(`--trust-project`). Without trust the project's file may switch a built-in plugin off, except `hooks`; it cannot switch off
`hooks` or an installed plugin, either of which may run your own guards.

### Layers

Each plugin's state is decided by the highest layer that has a say, lowest first:

`default` < `profile` < `user` < `project` < `local` < `env` < `flag`

`sleipnir plugins info ID` and the Plugins page say which layer decided. Older settings keep working as layers of the
plugin that now owns them:

| Older setting or flag | Plugin |
|---|---|
| `tools.builtin_skills` | `builtin-skills` |
| `--no-web` | `web` |
| `--no-mcp` | `mcp` |
| `--no-recon` | `recon` |
| `--no-memory` | `lessons` (the `memory` tool stays in the list and answers that the memory is off) |

Writing a plugin's row removes the older setting from the same file, so the file holds one answer.

### Profiles

A profile is a starting point; your own choices sit on top of it.

| Profile | What it is |
|---|---|
| `standard` | everything Sleipnir does by default |
| `minimal` | one agent with the file, shell and plan tools, and the Workspace, Sessions, Tools and Plugins views: nothing else in the prompt |
| `headless` | standard without the web views, for scripts and CI |

`sleipnir plugins profile minimal`, or the picker on the Plugins page.

### States

| State | Meaning |
|---|---|
| `on` | running |
| `off` | switched off, or off by default |
| `pending` | switched on, but something it needs is off (`needs goal, which is off`) |
| `error` | it failed to start; plugins that need it are pending. The session goes on without it |
| `restart` | the configuration changed and the running session has not taken it yet |

A slash command that belongs to a plugin that is off answers with the plugin and how to turn it on, instead of running.

## The built-in plugins

| Category | Plugins |
|---|---|
| Tools | `fs`, `shell`, `web`, `browser`, `recall`, `skill`, `memory`, `plan`, `harness`, `mcp` |
| Extensions | `skills`, `builtin-skills`, `commands`, `hooks`, `instructions` |
| Agents | `agents` (child agents: the `agent` tool, agent definitions and `/agents`), `goal`, `lessons`, `delivery`, `recon`, `research`, `scan`, `pentest`, `update-check` |
| Interface | `view:workspace`, `view:cache`, `view:sessions`, `view:tools`, `view:plugins`, `view:memory`, `view:pentest` |
| Core | `core:kernel`, `core:config`, `core:session-log`, `core:agent-loop`, `core:providers`, `core:web-shell`, `checkpoints` |

Installed plugins are listed under External, after Interface.

`sleipnir plugins list` prints each with its one-line description; `--json` gives the full catalogue (the same rows
`GET /api/plugins` returns, docs/WEB-API.md).

Turning `view:plugins` off hides the view from the rail, but a view that is off still opens a note with *Turn it on*, so
the page cannot lock you out. Turning `agents` off makes every session a single agent: the `agent` tool refuses to start
children.

**Prompt bytes.** Tool plugins change the tool list sent to the model, and `skills`, `instructions`, `recon` and
`research` change the shared prompt layer. Both are part of the cache key, so switching one costs one cache write on the next turn; that
is why a change waits for the session to start again rather than landing mid-conversation.

## Programs a plugin needs

Some plugins use programs or tool servers that are not part of Sleipnir: the built-in skills use Blender, uv, Node.js,
REA and the Blender and REA tool servers, GitHub delivery uses the GitHub CLI, and the browser uses Chrome or Chromium. A plugin declares each one (a *need*)
with the program's name, where its installers usually put it, and the commands that install it. A need is found, in this
order, at a file you located, on `PATH`, or in one of its usual places; a tool server is found when your configuration
lists it. Nothing is run to find one.

For a need that is not found there are two ways out, on the Plugins page (under the plugin, *Programs it uses*) and in a
terminal:

```
sleipnir plugins needs                     # every need of the plugins that are on, found or not, with its install commands
sleipnir plugins locate blender /opt/blender-4.5/blender
sleipnir plugins setup blender-mcp addon   # shows the command and asks before it runs
sleipnir plugins forget blender
```

- **Locate** takes a program you installed yourself. The file must be an executable (on macOS an `.app` bundle is
  followed to its program) and its version command must succeed. It is remembered in `~/.sleipnir/needs.json`.
- **Install** runs one of the need's declared install methods for this operating system (`brew`, `winget`, `flatpak`,
  `snap`, `npm`, `uvx` ...), as the exact command shown, never through a shell, and only when you ask for that method: the page
  shows the command and needs a confirmation, the terminal asks unless you pass `--yes`. A method whose own program is
  missing says which (`needs Node.js first`). A tool server's method then adds the server to `mcp` in your
  `~/.sleipnir/config.json`, pinned to the version it installed; it starts with your next session.

**Configured** means the tool server has a configuration entry, not that Blender is running. If the add-on is
installed but disabled, close Blender and choose **Enable installed add-on and save Blender preferences** or run
`sleipnir plugins setup blender-mcp enable`. This saves Blender preferences without replacing the MCP entry.
Reopen Blender and ask for `get_addon_status` to check the connection.

A program found outside `PATH` (located, or in its usual place) gets a small launcher in `~/.sleipnir/bin`, which every
shell command of a session has at the front of its `PATH`, so agents call it by name (`blender --background ...`); a
program located or installed while a session runs is on that session's `PATH` at once. A
plugin whose *required* need is missing says so on its row; optional ones only limit what it can do.

A plugin that a flag of the running session decided (`--no-web`, `--no-mcp`) shows the session's state and the `flag`
layer on the Plugins page: a restart parses the same flags again, so a file's row alone does not change it.

## Writing a plugin

An external plugin is a directory. Install one with `sleipnir plugins add <dir or git URL>` (it goes to
`~/.sleipnir/plugins/<id>/`) and turn it on: installed plugins are off until you do. A trusted project may also carry
plugins in `<project>/.sleipnir/plugins/<id>/`.

```
hello/
  plugin.json             the manifest (or .claude-plugin/plugin.json, the Claude Code layout)
  skills/<name>/SKILL.md  skills, as in docs/EXTENDING.md
  commands/<name>.md      custom slash commands
  agents/<name>.md        agent definitions
  hooks.json              hooks, in the shape of the "hooks" key (or hooks/hooks.json)
  mcp.json                MCP servers: {"mcpServers": {...}} (or .mcp.json)
  web/                    the files of a web part (plugin API 2): a script and a style sheet the web page runs (below)
```

`plugin.json`:

```json
{
  "id": "hello",
  "title": "Hello",
  "description": "an example plugin: a skill, a command and a hook",
  "version": "1.0.0",
  "api": 1,
  "requires": ["skills"],
  "config": {
    "type": "object",
    "properties": {
      "greeting": {"type": "string", "title": "Greeting", "description": "what the session-start hook says", "default": "Hello"}
    }
  }
}
```

- `id` (or `name`): lower-case letters, digits and `- _ . :`, at most 64 characters. `core:` and `view:` are
  reserved, and a built-in id cannot be taken.
- `api`: the plugin API the plugin is written for ([below](#updates-and-the-plugin-api)); 1 when it is left out. Write 2 for a
  plugin with a web part.
- `requires`: plugin ids that must be on; otherwise the plugin is pending.
- `config`: the settings the Plugins page shows a form for (`string`, `number`, `integer` or `boolean`; a setting with an
  `enum` list is a choice of its values). `sleipnir plugins set hello greeting=Hi` writes one from the terminal.
- `needs`: the programs and tool servers the plugin uses ([above](#programs-a-plugin-needs)), each
  `{"id", "title", "description", "homepage", "required", "commands": ["prog", "sibling"], "paths": {"darwin"|"linux"|"windows"|"unix": ["~/bin/prog", "/opt/prog-*/prog"]},
  "version_args": ["--version"], "mcp": {"name", "command", "args"}, "install": [{"id", "title", "os": ["darwin"], "env": {"NAME": ["cmd", "arg"]}, "setup": [["cmd", "arg"]], "run": ["brew", "install", "prog"], "connect": bool, "note"}]}`. `setup` are commands run in order before `run`, such as adding the package source it installs from; each must be safe to run again (`flatpak remote-add --if-not-exists`). `env` gives the method's commands environment variables, each read from the last `NAME=value` line its command prints; one already set in the environment is kept and its command not run.
  A need has `commands` (a program) or `mcp` (a tool server); `paths` expand `~` and `${VAR}` and match `*`; a method
  with `connect` adds the need's `mcp` entry to the user's configuration after its `run` (which may be empty). Pin versions
  in `run` and `args`.

In `hooks.json` and `mcp.json`, `${SLEIPNIR_PLUGIN_ROOT}` (or `${CLAUDE_PLUGIN_ROOT}`) is the plugin's directory and
`${setting:NAME}` is the value of the setting (or its default). A plugin's MCP servers are named `<id>-<server>`, and
its skills, commands and agents join yours with your own files winning a name collision.

- `web` (plugin API 2): the plugin's web part, [below](#web-parts).

A complete example is in [docs/examples/plugins/hello](examples/plugins/hello/).

## Web parts

A plugin of plugin API 2 may add to the web page of `sleipnir web`: a script and a style sheet that the page runs in a slot, fed
with the events of the open session. A face that speaks while the assistant writes, a panel that charts what the agents do, a band
that shows a build's state: anything drawn from what the conversation shows.

```json
"web": {"script": "web/avatar.js", "style": "web/avatar.css", "slot": "avatar", "title": "Talking avatar", "height": 150}
```

| Field | Meaning |
|---|---|
| `script` | the part's script, a `.js` file of the plugin (at most 512 KiB) |
| `style` | its style sheet, a `.css` file of the plugin (optional) |
| `slot` | `panel` (a frame in the **Panels** tab of the side panel, which shows while a plugin has a panel), `band` (across the top of the conversation, at most a third of the window high) or `avatar` (a square at the lower right corner of the conversation); `panel` when left out |
| `title` | the name its slot shows (the plugin's title when left out) |
| `height` | the side of the avatar's square, or the starting height of a panel or band, in pixels (24 to 800; an avatar is 48 to 320) |

The page shows the web parts of the installed plugins that are on in a session of the server, and those an agent loads (below). A
web part is web only: a terminal cannot run it, and the parity contract lists it (`workspace/panels` in
`internal/parity/contract/views.json`); the plugin's other parts work in both interfaces.

### What a part can do

Each part runs in a frame of its own (`GET /api/plugweb/frame`): a sandboxed document of no origin, with a policy that loads nothing
from any address and connects nowhere. A part can draw (HTML, SVG, canvas, `data:` and `blob:` pictures), animate, and speak with the
browser's speech synthesis after a click in its frame. It cannot read or change the page, its cookie or storage, call the API, fetch
anything, open a window, navigate, or submit a form. The page reads from a frame its height, its console lines and errors, and its
answer to an inspection, and nothing else. A part sees what the conversation of the open session shows, never more: a tool call's
name and outcome, without its argument or output.

The script finds a `sleipnir` object:

| | |
|---|---|
| `sleipnir.root` | the element to draw into; the page's colours are CSS variables of the frame (`--fg`, `--bright`, `--dim`, `--accent`, `--panel`, `--line`, `--ok`, `--warm`, `--err`, `--f-ui`, ...), so a part follows the theme |
| `sleipnir.on(type, fn)` | subscribes to an event and returns a function that unsubscribes: `text` `{text, mid}` (the main agent's text as it streams, each piece once), `speaking` `{on}` (that text is being written out, at the pace the conversation types it), `busy` `{on}` (a turn runs), `tool` `{name, agent, phase, ok}` (`phase` is `start` or `end`), `session` `{id, name, busy}` (the page shows another session), `theme` (the colours changed) |
| `sleipnir.state` | `{speaking, busy, session}`, what is true now |
| `sleipnir.plugin` | `{id, title, slot, version}` |
| `sleipnir.report(value)` | a JSON value of the part's own state (at most 8 KB), which an inspection shows |

The page swaps a part in place when its files change: the new version starts in a frame of its own beside the old one, which goes
once the new one has run. Nothing else on the page moves or reloads, and no session starts again. A part that cannot run (its
manifest does not load, a file is missing) shows why in its slot. The person can hide a part with its ×; it shows again when the page
is opened again.

### Building one live

The agent the person talks to builds a web part on the open page with the `sleipnir` tool's `ui` action:

| Op | What it does |
|---|---|
| `load` | `source`, the plugin's directory: shows its web part on every open page at once, and follows its files: each save is pushed to the page and swapped in place within a second. A loaded part takes the place of an installed plugin of the same id while it is loaded. The answer says what the part did when it first ran |
| `inspect` | `id`: asks the open pages what the part drew and answers with its slot and version, whether its frame is mounted and on screen and its size, the state it reported, the text it shows and the markup of its root, and the console lines and errors of its current version |
| `unload` | `id`: takes a loaded part off the page |
| `list` | the parts the page shows |

So "add a talking avatar that speaks when you do" is: write the plugin in the project, `ui op load`, look with `ui op inspect`, fix,
look again; then install it (`plugins op install`, enable) to keep it after the server stops. Showing and unloading a part is a change
of state that lasts the server's run: it asks in the default mode, passes in bypass, and is refused in plan mode; inspecting only
looks. In the terminal chat the action answers that web parts run in `sleipnir web`.

[docs/examples/plugins/talking-avatar](examples/plugins/talking-avatar/) is a complete web part: a face whose mouth follows the
assistant's text as it is written out (open on vowels, half open on consonants, shut on spaces), whose outline turns warm while a
turn runs, which names the tool an agent runs, and whose voice button reads each finished sentence aloud. `sleipnir web --fixture
avatar` (with `SLEIPNIR_HOME` set to a scratch directory) runs a scripted agent that writes it, loads it, changes its style and
inspects it; `internal/web/uidev/test/plugweb.browser.mjs` drives that end to end in headless Chromium.

## Updates and the plugin API

The plugin API is everything above: the manifest's fields, the directory's layout, the placeholders and the built-in plugin ids
a plugin may require. It has a version, and a plugin says which one it was written for with `"api"`. Sleipnir reads every
version from `plugin.MinAPIVersion` to `plugin.APIVersion` (today, 1 to 2) the same way in every release. API 2 adds the web
part (`"web"`); a plugin of API 1 that has a `"web"` field loads without it, as it always did, and check says why:

- A change that would make a plugin of a supported version load differently gets a new API version; the older one keeps its
  behaviour. `internal/plugin/testdata/contract/v<N>/` holds plugins that use every part of version N with golden files of what
  Sleipnir reads from them, and `TestPluginContract` (with a session-level twin in `internal/session`) fails such a change. The
  documented example plugin is held to the contract too.
- A built-in plugin that is renamed keeps its old id working in `requires` (`plugin.RenamedPlugins`).
- A plugin written for a newer API than the installed Sleipnir does not start: it is in error with "written for plugin API N;
  this Sleipnir reads API M and older: update Sleipnir", and the plugins that need it are pending, rather than half working.
- Fields the API does not know are ignored when a plugin loads, so a plugin may carry the fields of a newer API.

Before installing, `plugins check` of the `sleipnir` tool (below) reads a plugin the way Sleipnir will and reports errors (a
manifest that does not load, an API this Sleipnir does not read, a `requires` that names no plugin, a setting of an unknown type,
a hooks or MCP file that does not parse, a skill without a description) and warnings (unknown fields, no `api`).

## Plugins the agents write

The `sleipnir` tool (plugin `harness`, on by default) lets the agent the person talks to do what the person would do with slash commands, the Plugins page and the schedule, when the person asks for it:

| Action | What it does |
|---|---|
| `help` | what the harness can do in this session, and the plugin changes a reload would apply |
| `run` | a slash command: `/scan`, `/research`, `/goal`, `/delivery`, `/jobs stop ID` run when the agent's turn ends, as a line the person typed ahead; `/status`, `/cost`, `/skills`, `/mcp`, `/jobs`, `/agents` answer at once |
| `schedule` | `list`, `add` (cron, goal, and optionally model, mode, budget and folder), `pause`, `resume`, `remove`: the jobs of `sleipnir schedule` |
| `plugins` | `list`, `check`, `install` (a directory or git URL; `replace` installs a new version over the old), `enable`, `disable`, `reset`, `remove` |
| `reload` | the session starts again when the turn ends, with its conversation, so plugin and configuration changes apply |
| `sessions` | the other sessions running beside this one (the tabs of `sleipnir web`): `list`, `read` (`id`, `n` rows), `send` (`id`, `text`), `wait` (`id`, `timeout_sec`), `spawn` (`text` and/or `goal`, and `dir`, `name`, `model`) |
| `ui` | a plugin's web part on the page of `sleipnir web`, live: `load` (`source`), `inspect` (`id`), `unload` (`id`), `list` ([Building one live](#building-one-live)) |

The built-in skill `sleipnir-plugin` gives the agent the loop: write the plugin in its own directory, check it, install it,
reload, try it. On the web page and in the terminal chat the reload starts the session again and sends the agent on, naming any
plugin that did not start. Every change is a change of state to the permission
engine: it asks in the default mode and is refused in plan mode. A change that outlives the session (installing, enabling,
disabling, setting or removing a plugin, adding or resuming a scheduled job) is a write to the state directory: it asks in
every mode, and bypass, which asks nothing, refuses it, as it refuses installing a cron job; the person makes it with
`/plugins`, `sleipnir plugins` or `sleipnir schedule`. The other changes pass in bypass and yolo. The permission mode and rules,
models, the delegation policy, the budget, sign-in, project trust and starting the conversation over stay the person's. A
scheduled job the tool adds runs in `default`, `accept-edits` or `plan` mode, never bypass or yolo. A headless run has no chat,
so `run` and `reload` are refused there.

### Sessions that talk to each other

The sessions of one `sleipnir web` server see each other through the `sessions` action, each through the agent the person talks
to in it, so the agents of several sessions can coordinate.

- `list` names every session of the server with its folder, model, mode, state (`starting`, `working`, `waiting` on
  a question for the person, `idle`, `failed`), its standing goal, the session that started it, and the start of what it said
  last. `read` returns the newest rows of a session's transcript: the person's messages and steers, its agent's answers, the
  messages of other sessions and the host's status lines.
- `send` delivers a message to a session. Its agent reads it as mail from a peer (it starts with `[mail from session `), never
  as the person's words: it is not kept as the person's instructions through a compaction, runs no prompt hook, does not lift a
  stop the person asked for. The receiver's page shows
  it as a `✉` row. A session that is idle runs a turn on the message, and the final answer of that turn goes back to the sender
  as mail; an answer asks for none, so two sessions cannot keep each other busy by answering answers. A session that is working
  reads the message with its next step, and answers with `send` if it does. A session writes to one other session at most 25
  times between two messages of its person. The receiver is told that the message is a colleague's request: it answers what is
  asked, and does work the message asks for only when that work is part of what its own person asked of it; otherwise it says in
  its answer what the work would take, for its person to decide.
- `wait` is for an agent that cannot go on without the answer: one call that returns the answer of the session it wrote to when
  it comes (at most `timeout_sec`, default 300 and at most 600 seconds), or says that none came and what that session is doing.
  An answer a wait returns starts no turn of its own. An agent that can go on does not wait: the answer reaches it with its next
  step, or starts a turn of its own after its turn has ended.
- `spawn` opens a new tab and sends it a first message (whose answer comes back the same way) or a standing goal. The new
  session has the spawning session's permission mode and allow rules, its model unless `model` names another, and the
  spawning session's delegation policy. It works in the spawning session's project or a folder in it, or in another of the server's projects; it trusts
  the project's own files only in the folder where the spawning session does. A new session that would need more than that is
  refused: the person starts it from the New session dialog.

`send` and `spawn` are changes of state to the permission engine, as the other actions' changes are; `list` and `read` only
look. The terminal chat runs one session, so the action says there that sessions that talk run in the web interface.

Built-in plugins are Go: a manifest in `internal/plugin/builtin.go` and an activator registered with the kernel
(`plugin.NewKernel`), which adds what the plugin contributes and registers, with `Scope.OnDispose`, how to undo it.
