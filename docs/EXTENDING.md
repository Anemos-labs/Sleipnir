# Extending Sleipnir

Six things shape how Sleipnir behaves in your project without touching Go: instruction files, skills, custom slash
commands, agent definitions, hooks, and the session machinery (resume, compaction) that you steer from the
command line. This page describes each as the binary implements it today. Settings and keys are in
`docs/CONFIGURATION.md`; commands and flags are in `docs/CLI.md`.

MCP servers (external tool servers) have a page of their own: `docs/MCP.md`.

Each of these is also a plugin that can be switched off (`sleipnir plugins disable hooks`), and a set of them can be
packaged as one installable plugin: `docs/PLUGINS.md`.

## 0. The rules every extension follows

**Where files live.** Skills, commands and agent definitions are looked for in these directories, in this order; the
first definition of a name wins and a collision is reported as a warning (the same directory reached twice, say one
brand symlinked to the other, is not a collision):

| Order | Directory | Trust |
|---|---|---|
| 1 | `<project>/.sleipnir/<kind>/` | repository: read only with `--trust-project` |
| 2 | `<project>/.claude/<kind>/` | repository: read only with `--trust-project` |
| 3 | `~/.sleipnir/<kind>/` | yours: always read |
| 4 | `~/.claude/<kind>/` | yours: always read |

`<kind>` is `skills`, `commands` or `agents`. The `.claude` directories exist so files written for Claude Code work
unchanged; `.sleipnir` wins when both have the same name. Skills are also read from `.agents/skills/`, the directory
the Agent Skills convention shares between harnesses (Codex, opencode, Gemini CLI and others read it): after
`.claude/skills/` in the project (repository trust, as above) and after `~/.claude/skills/` in your home directory, so
a skill written once works in each harness you use. Commands and agent definitions have no shared format and are not
read from `.agents`. Instruction files have their own names (section 1), and hooks
live in the `hooks` key of a Sleipnir config file, not in `.claude/settings.json` (that file is never read).

**Trust.** Anything that arrives with a repository is untrusted until you pass `--trust-project` (`chat`, `run`,
`web`). Without it Sleipnir reads only your own files. Skills, commands and agent directories that exist in the
repository are named in a start-up warning (`skills: .sleipnir/skills: not loaded: it is part of the repository and the
project is not trusted`); skipped project instruction files
are also reported. Trust decides who wrote a
file, not what it may do: a trusted skill or command cannot grant itself a permission (`allowed-tools` is parsed and
applied nowhere), and everything it makes the agent do goes through the permission engine.

**Snapshots.** Everything is discovered once, when a session starts. An agent that edits a skill mid-session changes
nothing until the next session, and writes into these directories always ask (section 8).

**Cleaning.** Text that will reach the model is cleaned first: hidden Unicode (tag characters, bidirectional controls,
zero-width runs) is removed because no editor shows it but a model reads it, and HTML comments are removed from skill,
command and agent bodies and from instruction files. A warning says when removed characters had no innocent
explanation.

**Warnings.** Problems in skills, commands, agent definitions and hooks are printed at start-up (`[] warn: ...`) and
recorded in the session log. Problems in instruction files are recorded in the log only (section 1).

**The cache.** Instruction files and the skills listing are part of the shared prompt layer, identical bytes for every
agent and read on every request. Changing them changes the shared layer: the next session (or a resumed one) pays one
cache re-write. That is cheap once and expensive if you edit them constantly; keep them short and stable.

## 1. Instruction files

Plain Markdown that tells the agent how your project works: build and test commands, conventions, things to avoid.
`sleipnir init` writes a starter `AGENTS.md`.

**Which files.** All that exist are included, in this order (later text is more specific and is read last):

1. `~/.sleipnir/SLEIPNIR.md` and `~/.sleipnir/MEMORY.md` (scope `user`; the second holds the notes the model saved with its `memory`
   tool: up to 1000 notes of up to 16384 characters each and 1 MiB in all (ceilings for memory only), saved without a question: the Memory item of the web interface's left bar counts the new ones, and the Memory page shows them to keep, edit or remove (a `memory` ask rule puts each change to you instead, a `memory` deny rule turns saving off); edit or delete the file freely. A session started with `--no-memory`, or
   with `--no-memory` checked in the New session dialog, neither reads nor writes it, nor the lesson memory of `/goal`)
2. for each directory from the project root down to the working directory: `AGENTS.md`, `CLAUDE.md`, `SLEIPNIR.md`,
   `.sleipnir/SLEIPNIR.md` (scope `project` at the root, `dir` below it)
3. for each of those directories: `SLEIPNIR.local.md`, `.sleipnir/SLEIPNIR.local.md` (scope `local`, for personal notes;
   keep them out of git), and at the root `.sleipnir/MEMORY.local.md`, where an earlier version kept the project's notes of the
   `memory` tool (read only when the project is trusted, like the other project files; the tool lists and searches it but no
   longer writes it; the Memory page still edits it). Its notes move into the project's notes of item 4 only with the person's
   `/memory migrate` (or are left out with `/memory migrate skip`): the file is the repository's text, and moved notes are the
   person's own, kept whatever the project's trust is later. A session start points the file out. After a move or a skip the file
   stays, with a first line that marks it moved or skipped, and is no longer read
4. the `memory` tool's notes with `scope: project`, kept by the harness under the state directory at
   `<state>/projects/<name>-<hash>/MEMORY.md` (the project folder's name and a hash of its path with its symbolic links resolved, so
   the project opened through a link has the same notes), outside the repository: nothing
   is written into the project, and they are read whether or not the project is trusted, shown under the heading "Memory notes,
   project scope"; then the notes with `scope: session`, kept in the session's directory (`<state>/sessions/<id>/MEMORY.md`), shown
   under "Memory notes, session scope" when that session is resumed. `--no-memory` leaves both out

The `memory` tool also has a `search` action: a query over the notes of every scope, the lessons of earlier goals and the
calling agent's archived turns, ranked by meaning when the session has an embeddings model (and reranked when it has a
reranker), by keyword otherwise (`memory.semantic` in `docs/CONFIGURATION.md`). Each hit names its kind and scope
(`[note, project]`, `[lesson, pitfall]`, `[turn, t12]`).

With `scope: "code"` the search finds code instead: the calling agent's working tree, cut into chunks of whole lines at
declarations, ranked by keyword (identifiers split at camelCase and underscores) and, with an embeddings model, by meaning, then
reranked when there is a reranker. It reads what `grep` would (`.gitignore` honoured) less files over 256 KB, binary files, lock
files, dependency stores and files that may hold secrets (`.env` files, private keys, token files), which are never sent to an
embeddings endpoint. Embedding is lazy: the first search embeds the chunks, the keyword-best first, up to 2 MiB of text (16 MiB per
session), and later searches embed what is left and what changed; each answer says how many chunks have a vector and what that
search embedded. Vectors are kept by the hash of the text, one file per project and embeddings model under
`<state>/cache/codeindex/`, so worktrees, branches and later sessions reuse them. The search is asked of the permission engine as a
`grep` of the tree, and works in a session started with `--no-memory`.

In the chat, `/memory` does the same for the person: `/memory [user|project|session]` lists the notes with their numbers,
`/memory add [scope] TEXT` and `/memory remove [scope] N|WORDS` change them, `/memory search [scope|code] QUERY` searches, and
`/memory migrate [skip]` moves the project's notes of an earlier version. The web interface's composer runs it too.

`AGENTS.md` and `CLAUDE.md` are both read; if one is a symlink to the other it is read once. `~/.claude/CLAUDE.md` and a
`~/AGENTS.md` are not read.

**Imports.** A line that consists only of `@path` (no spaces) imports another file: relative to the importing file, or
`~/...` from your own `~/.sleipnir/SLEIPNIR.md`. Only `.md`, `.markdown`, `.mdx` and `.txt` files are imported, never
through a hidden directory other than `.sleipnir`, `.claude`, `.github` and `.agents`, never from outside the project
root (for project files) and never from your home directory (for project files). Imports are followed five levels
deep, each file is included once, an imported file appears right after its importer, and lines inside code fences or
indented code are examples, not imports. A refused import is reported and left out.

**Cleaning and size.** BOM removed, line endings unified, HTML comments and hidden characters removed. One file is cut
at 2 MB and all files together at 8 MB (at a line boundary, with a note). The shared instruction allowance
defaults to the smaller of **16,384 estimated tokens** and **one quarter of the initial main model's context window**.
Later, more specific files receive room first; earlier files may be shortened at a line boundary or omitted.
The prompt identifies overflow, and a startup warning lists the affected paths. `/recon` prints the loaded text.

Set `cache.instruction_max_tokens` in configuration, or use an environment override:

```sh
SLEIPNIR_CACHE_INSTRUCTION_MAX_TOKENS=24000 sleipnir
```

The allowance is selected once per session, keeping the shared bytes identical for every agent and across turns.
Restart after changing it. An explicit allowance overrides automatic sizing; it must leave room for the other
prompt layers and output on every model the session's agents run on. The file-size limits still apply. More instructions increase
cold input and the stable prefix; provider cache reuse remains provider-dependent.

**How it is rendered.** In the first user message of every agent, under `<shared-context>`:

```text
## instructions
### ~/.sleipnir/SLEIPNIR.md (user)
Prefer short answers. Never touch the vendor/ directory.

### AGENTS.md (project, unverified)
# Project rules
...
### docs/style.md (import, unverified)
Use tabs. Keep functions short.

### SLEIPNIR.local.md (local, unverified)
Use the staging database.
```

**Why `unverified`.** Anyone who can get a repository cloned can plant an `AGENTS.md` in it, and the model would
otherwise read its text as something you said. Every source that comes out of the repository (scopes `project`, `dir`,
`local` and everything imported from them) is labelled `(scope, unverified)`; your own file is labelled `(user)` and
carries no marker. The text is still put in front of the model (as user-role context, never as system text), so the
label is a signal about who wrote it, not a filter. The loader also refuses symlinks that lead out of the project
root or to something that could not have been imported, so `AGENTS.md -> .env` does not work.

**What `--trust-project` changes.** Without it the project's files are not loaded at all: the agent sees only
`~/.sleipnir/SLEIPNIR.md`, and nothing tells you that `AGENTS.md` was skipped. With it, every file above is loaded and
the repository's ones are labelled `unverified`. Since `sleipnir init` creates an `AGENTS.md` and says Sleipnir pins it,
note that the pinning happens only in trusted runs.

**When something is wrong.** Unreadable or refused files, removed hidden characters and refused imports never stop a
run and are not printed. They are recorded as a `notice` event in the session's `events.jsonl`, for example
`instruction files: memory: AGENTS.md: removed 1 hidden characters ...; import @../outside.md refused: outside the
project root`.

## 2. Skills

A skill is reusable instructions for a kind of task ("run the deploy checklist", "write a migration"): a directory with
a `SKILL.md` and, optionally, supporting files. Only a one-line listing sits in the prompt; the body is loaded when
it is needed.

```text
.sleipnir/skills/deploy/
├── SKILL.md
└── checklist.md          supporting file, read on demand
```

`SKILL.md` starts with frontmatter (a strict YAML subset, or a leading JSON object) and continues with the body:

```markdown
---
name: deploy
description: Run the deploy checklist. Use when the user asks to ship or release.
when_to_use: after the tests pass
argument-hint: [environment]
---
# Deploy

Deploy to $1 (all arguments: $ARGUMENTS).

Skill directory: ${SLEIPNIR_SKILL_DIR}. Follow checklist.md.
```

**Frontmatter keys.** Spelling does not matter (`allowed-tools`, `allowed_tools` and `allowedTools` are one key); two
keys that differ only in spelling are an error.

| Key | Type | Effect |
|---|---|---|
| `name` | string | The skill's name; default the directory name. Starts with a letter or digit, then letters, digits, `-`, `.`, `_`; at most 64 characters. A name that differs from the directory name warns; the name wins |
| `description` | string | What the skill does and when to use it. The only text always in the prompt. One line, at most 1,024 characters (cut with a warning); default: the first paragraph of the body |
| `when_to_use` | string | Extra trigger text, listed after the description |
| `disable-model-invocation` | bool | `true`: the model is not told the skill exists and cannot load it; only you can (`/name`) |
| `user-invocable` | bool | Default `true`. `false`: only the model can use it; `/name` refuses |
| `argument-hint` | string | Parsed and kept; not displayed anywhere yet |
| `allowed-tools` | list or string | Parsed and validated; **not applied**: a skill cannot pre-approve tools |
| `model` | string | Parsed; **not applied** yet |
| `context` | `fork` | Parsed; **not applied** yet (it would run the skill in a subagent) |
| `agent` | string | Parsed; **not applied** yet |

Also accepted without a warning and ignored: `license`, `compatibility`, `metadata`, `version`, `effort`, `paths`,
`shell`, `disallowed-tools`, `arguments`, `background`, `author`, `tags`, `category`. `hooks` warns that it is not
supported; any other key warns `unknown frontmatter field(s) ignored`. Booleans accept `true/false/yes/no/on/off`.

**Body.** `$ARGUMENTS` is everything the caller typed, `$ARGUMENTS[N]` the Nth word counting from 0, `$1` to `$9` the
Nth word counting from 1 (words are split like a shell: quotes group). A missing word is empty; `$$1` keeps a literal
`$1`. `${SLEIPNIR_SKILL_DIR}` (also `${CLAUDE_SKILL_DIR}`) is the skill's absolute directory. If the body has no
placeholder and arguments were given, they are appended as `ARGUMENTS: ...`. Substituted text is never re-interpreted.

**Limits.** `SKILL.md` is read up to 64 KiB (longer is cut, with a warning); at most 256 skills; a directory without a
`SKILL.md` and a stray file are skipped. A `SKILL.md` or supporting file whose real path leaves the skill directory
(a symlink to `~/.ssh/...`) is refused, and so is a project skills directory that resolves outside the project.

**Built-in skills.** Sleipnir ships a few skills of its own, listed and loaded exactly like yours, after every
directory above (a skill of yours with the same name replaces one, with a warning naming both files):

| Skill | For |
|---|---|
| `blender` | driving Blender from code, headless (`blender --background --python`) or through a connected Blender MCP server |
| `blender-web-assets` | hero renders, transparent product shots, turntable loops and compressed GLB models for a website or app |
| `blender-scene` | composition, lighting, materials, animation and game-level blockouts in Blender |
| `reverse-engineering` | an evidence-backed behavioural spec of a closed-source product, for a clean-room rebuild |
| `reverse-engineering-ui` | a teardown of a live site or web UI into screenshots, design tokens, components, states and API shapes |
| `engineering-rigor` | data shapes first, the smallest correct diff, proof by running, root causes |
| `diagnose` | a feedback loop before any theory, ranked falsifiable hypotheses, a regression test at the right seam |
| `tdd` | seams, red before green, tests of behaviour rather than internals, mocks only at boundaries |
| `codebase-design` | deep modules, interfaces and seams |
| `spec` | the design tree, a specification, vertical slices and milestones a reviewer can check |
| `code-review` | a spec axis and a standards axis, and the change's one safety fact proved by running code |
| `prototype` | settling a design question by building variants and looking |
| `sleipnir-plugin` | writing, checking, installing and reloading a Sleipnir plugin of the agent's own ([PLUGINS.md](PLUGINS.md#plugins-the-agents-write)) |
| `landing-page-design` | a landing page or project website: one primary action, page structure, real copy, a default visual system, a ship checklist |
| `plain-writing` | documentation and messages without filler or machine-generated tells |
| `design-audit` | a browser audit of a built page without a model: script errors, empty charts, hidden text, overflow, contrast, generated-UI tells |
| `shodan` | keyless Shodan lookups: the open ports, hostnames and likely CVEs of a public IP or domain (InternetDB), and CVE, KEV and EPSS data for a product version (CVEDB), with a dependency-free `shodan.mjs` |
| `vuln-check` | keyless known-vulnerability checks: scan npm, Yarn, pnpm, pip, Poetry, uv, Pipenv, Cargo, Go, Bundler and Composer lockfiles against OSV.dev, look up a package version, a CVE or GHSA id (OSV, NVD) or CISA's exploited list, ranked by KEV and EPSS, with a dependency-free `vulns.mjs` |

The model chooses them from the listing by their descriptions; the constitution points every agent at `diagnose` for
a hard bug. Built-in skills are unpacked under the state directory, and a script of theirs run as an interpreter's first word (`node <skill>/x.mjs`) does not ask because of that location, nor does reading their files; the command still needs its own permission (`--allow 'Bash(node:*)'`), and writes there still ask. `tools.builtin_skills = false` leaves every built-in skill out (the
`skill` tool answers a request for one with the skills that exist).

Only their one-line descriptions are in the listing; a body is read when the model loads the skill. They are written
once per release under `<state>/cache/skills/<digest>/builtin/` (`<state>` is `$SLEIPNIR_HOME` or `~/.sleipnir`) and
shown as `builtin/<name>/SKILL.md`; a file there that differs from the release, or one added beside them, is replaced
when the next session starts. Text adapted from MIT-licensed projects is credited in
`internal/skills/builtin/data/NOTICE.md`. The `shodan` skill calls Shodan's free InternetDB and CVEDB services, which need no account or key and are free for non-commercial use. The `vuln-check` skill calls OSV.dev, the NVD (`NVD_API_KEY` optional, for a higher rate limit), CISA's KEV feed and FIRST's EPSS API, all free and keyless. The Blender and reverse-engineering skills name optional MCP servers
([MCP for Blender](https://github.com/ahujasid/mcp-for-blender), [REA](https://github.com/morluto/rea)) and work
without them.

**How the listing enters the shared layer.** After the instructions, inside `<shared-context>`:

```text
## skills
<skills>
Load one with the skill tool when its description matches the task.
deploy: Run the deploy checklist. Use when the user asks to ship or release. after the tests pass
</skills>
```

One line per skill, `name: description when_to_use`, in name order. The listing has a budget of 1,500 tokens (about
27 skills with full descriptions): when it does not fit, descriptions are shortened for all skills together
(240, 160, 110, 80, 56, 40, 24 characters, then names only), and if even names do not fit the least relevant skills
(user skills before project skills, later names first) are dropped and a last line says how many. Skills with
`disable-model-invocation` are not listed. The listing is a pure function of the files, so it is byte-stable across
runs and safe to cache.

**How a skill is loaded on demand.** The model calls the `skill` tool with `name` and optional `args`. The result is
the header `Base directory for this skill: <absolute dir>`, the body with arguments substituted, and the list of
supporting files (up to 200, four levels deep). The model then reads supporting files with its normal `read` tool,
under the normal permission rules. The tool is registered in every session, whether or not skills exist, so the tool
list never depends on the project. Asking for a skill that does not exist or is model-hidden gives
`unknown skill "x"; available skills: ...`.

Supporting files of a **user-level** skill live outside the workspace, so in `default` mode reading them asks (and is
refused when unattended). Allow the directory once:

```json
"permissions": { "allow": ["Read(~/.sleipnir/skills/**)"] }
```

**You invoke a skill.** In `chat`, `/deploy prod` loads the skill with `prod` as its arguments and sends the result as
your message. `/skills` lists every skill (`(you only)` marks the model-hidden ones). If a custom command and a skill
share a name, the command wins.

## 3. Custom slash commands

A command is a Markdown file whose body is a prompt template: `<commands>/<name>.md`. They exist in `chat` only.

```markdown
---
description: Fix a numbered issue
argument-hint: [issue-number]
---
Fix issue #$1 in this repository.

Recent history:
!`git log --oneline -5`

Read @docs/style.md first, then follow $ARGUMENTS.
```

`/fix-issue 42 "the flaky test"` expands (in one pass) to:

```text
Fix issue #42 in this repository.

Recent history:
<output of the command>

Read @docs/style.md first, then follow 42 "the flaky test".

Referenced files (contents inserted by the harness):

Contents of docs/style.md:
...
```

**Frontmatter.** `description` (default: the first line of the body; shown by `/help`), and `argument-hint`,
`allowed-tools` and `model`, which are parsed and validated but **not applied** (a command runs on the current model and
grants no permission). `name`, `disable-model-invocation`, `user-invocable`, `version`, `license`, `metadata`,
`effort`, `argument-hint-long`, `arguments` and `when_to_use` are accepted and ignored; `hooks` warns.

**Names and namespaces.** The name is the file name without `.md`; each directory level below `commands/` adds a
`dir:` prefix, up to three deep (`frontend/lint.md` is `/frontend:lint`). Names start with a letter or digit and
continue with letters, digits, `-`, `.`, `_` (64 characters). A command whose name is reserved for a built-in is
skipped with a warning, and a duplicate name is shadowed by the first (section 0). Reserved, ignoring case: `agents`,
`clear`, `compact`, `config`, `context`, `cost`, `diff`, `doctor`, `effort`, `exit`, `help`, `hooks`, `init`, `login`, `logout`,
`mcp`, `memory`, `mode`, `model`, `permissions`, `plan`, `quit`, `recon`, `resume`, `rewind`, `skill`, `skills`,
`status`, `trust`, `usage` (some are reserved but not implemented yet).

**Arguments.** Same placeholders as skills (`$ARGUMENTS`, `$ARGUMENTS[N]`, `$1`..`$9`, `$$1` for a literal). Without a
placeholder the arguments are appended as `ARGUMENTS: ...`. Arguments are text: an argument that itself contains `$1`
or `@file` is inserted verbatim and never expanded.

**`@path` includes.** A token that starts with `@` at the start of a line or after a space, quote or bracket, and names
a file, appends that file's contents after the prompt in a fenced block (the sentence that mentions the file still reads
as written). The file must be inside the project root (symlinks resolved) and be text; at most 8 files per expansion,
each cut at 32 KiB with a notice (hidden Unicode is removed; HTML comments are kept). A file that cannot be included is
skipped, the mention stays as plain text, and you see a notice:

```text
note: @.env: not included: it is an environment file that may hold secrets
note: @/etc/hostname: not included: it is outside the project
note: @missing.md: not included: no such file
```

Two layers judge a file: a small built-in guard (credential files, private keys, `.git/`, `.env` files other than
`.example`/`.sample`/`.template`) and the permission engine's own `read` check, so your `Read(...)` deny rules and the
built-in protections apply (`@.env.example` is refused by the engine even though the guard allows it). `@alice` in
prose stays text without a notice.

**`!`command`` runs a shell command** and inserts its output. The command goes through the permission engine like any
`bash` call by the agent, and through the same scrubbed environment (credential-looking variables removed); it does not
inherit a special allowance from the command file. In an unattended or refusing setting the **whole command fails**
and nothing is sent:

```text
/danger: command /danger: the shell command "touch danger-file" failed: permission denied: approval required: default mode: touch danger-file modifies files; approve it, or use accept-edits mode to allow this inside the workspace
```

Read-only commands (`git log`, `echo`, `ls`) pass in `default` mode. At most 8 commands per expansion, 30 seconds
each, 16 KiB of output each (longer is cut with a marker). Arguments substituted into a `!` command are quoted for
where the placeholder stands: single-quoted word by word outside quotes, escaped for the quotes inside `'$1'` or `"$1"`,
so an argument cannot add an operator to it. A placeholder inside backquotes, `$'...'` or right after a backslash has no
safe spelling and the expansion fails.

**Literal regions.** Fenced code blocks are left alone: no include and no shell command inside them, so a command that
documents this syntax does not run it (arguments are still substituted). Included files and command output are inserted
as data and never scanned for placeholders. The expanded prompt is limited to 256 KiB, a command file to 64 KiB.

## 4. Agent definitions

An agent definition is a markdown file in the Claude Code layout: `<agents>/<name>.md`, with frontmatter and a body of
instructions. Sleipnir reads them from `.sleipnir/agents/` and `.claude/agents/` (project, when trusted), then
`~/.sleipnir/agents/` and `~/.claude/agents/` (user), then the agents directories of plugins that are on; the first
definition of a name wins. The `agents` plugin loads them; with it off none are read.

```markdown
---
name: security-reviewer
description: Reviews diffs for injection, authz and secret-handling problems.
tools: Read, Grep, Glob, Bash(go vet:*)
disallowedTools: WebFetch
permissionMode: plan
---
You are a security reviewer. Read the diff and the code it touches. Report injection, authz and
secret-handling problems with file:line and a concrete fix. Do not modify files.
```

Definitions are loaded and checked when a session starts, and problems are reported as start-up warnings like those
of skills. Each definition's tool restrictions become a permission profile registered under its name, and the loaded
definitions are listed, with their descriptions, in every agent's shared context. An agent starts a child from one with
the `definition` of an `agent` `spawn` ([Agent tree](AGENT-TREE.md)): the child's standing instructions are the
definition's body, followed by any `brief` the parent adds; its model is the definition's `model` when the delegation
policy allows that model for the kind of work, else the policy's choice; a read-only definition makes a read-only child;
and the child runs under the definition's permission profile. Other children run under the `worker` or `readonly` role.

| Key | Type | Effect |
|---|---|---|
| `name` | string | Definition name; default the file name. Lower-case letters, digits, `-`, `_`; at most 40 characters |
| `description` | string | One line (200 characters); default: the first line of the body |
| `tools` | list or comma string | Allowlist of tools; `*` means no restriction |
| `disallowedTools` | list of rules | Tool rules the definition may never use (`WebFetch`, `Bash(rm:*)`) |
| `model` | string | `provider/model` (`inherit` or empty: the session's model) |
| `permissionMode` | string | `default`, `plan`, `accept-edits`/`acceptEdits`. Values that would loosen the session (`bypassPermissions`, `dontAsk`, `auto`) are ignored with a warning |
| `maxTurns`, `priority`, `short` | integer, integer, string | Checked when the file loads (`maxTurns` 1 to 1,000; `priority` 0 to 2; `short` 2 to 4 lower-case letters or digits starting with a letter) and kept for other harnesses; a child of the agent tree does not use them |
| `readonly` | bool | Sleipnir addition: may not write files or run mutating commands |
| `skills` | list | Informational |

Accepted and ignored without a warning: `mcpServers`, `memory`, `background`, `omitClaudeMd`, `effort`, `isolation`,
`color`, `initialPrompt`, `experimental`, `kind`, `temperature`, `timeout_mins`, `version`, `license`. `hooks` warns.

**Tool restrictions are run-time permissions, never hidden tools.** Every agent sends the same tool list, so the
provider caches the tool schemas once. A definition's profile can only tighten what the session allows:

* `readonly: true`, `permissionMode: plan` or an allowlist made only of read-only tools (`Read`, `Grep`, `Glob`, `LS`,
  `WebFetch`, `WebSearch`, `Skill`, ...) makes it read-only (plan mode). Any unknown or shell/edit/MCP/delegation tool
  in the list makes it a writer.
* An allowlist denies every class it leaves out: `Bash`, `Edit`, `WebFetch`/`WebSearch`, MCP tools.
* An entry that **narrows** a tool does not grant the whole tool: a pattern (`Bash(go vet:*)`, `Edit(docs/**)`) or one
  named MCP tool (`mcp__github__list_issues`) puts the profile in plan mode with exactly those entries as its
  exceptions, plus any whole tools it lists.
* `disallowedTools` entries are denied as written.

**Limits and reserved names.** A body over 800 tokens loads with a warning that says what it costs; over 4,000 tokens
is refused. At most 128 definitions, 64 KB each. A definition may not take the name `main` (the main agent) or of a
role the session's own agents run under (`worker`, `readonly`), so a repository cannot replace their permission profiles.

## 5. Hooks

Hooks run your commands at points of an agent's life: veto a tool call, rewrite its input, add context, format files
after an edit, or refuse to let the agent finish. The format is Claude Code's, so existing hooks can move over; the
location is Sleipnir's own: the `hooks` key of `~/.sleipnir/config.json` (or a project file, which only runs with
`--trust-project`).

```jsonc
"hooks": {
  "PreToolUse": [
    { "matcher": "Bash",
      "hooks": [ { "type": "command", "command": "~/.sleipnir/hooks/block-dangerous.sh", "timeout": 5 } ] }
  ],
  "PostToolUse": [
    { "matcher": "Edit|Write",
      "hooks": [ { "type": "command", "command": "~/.sleipnir/hooks/format.sh" } ] }
  ],
  "Stop": [
    { "hooks": [ { "type": "command", "command": "~/.sleipnir/hooks/stop-checks.sh", "timeout": 120 } ] }
  ]
}
```

Each event holds matcher groups; a group has an optional `matcher` and a list of `hooks`. A hook has `type`
(`command`; `http` is parsed but never runs, see below), `command`, `timeout` in seconds, `if`, and `failClosed`.
Mistakes are errors that name the event and index (`hooks: PreToolUse[1].hooks[0]: command is required`) and disable
hooks for the session with a notice; the session still starts. Event names may be spelled in any case with or without
`_`/`-` (`pre_tool_use`, `pretool`); short aliases exist for some (`promptsubmit`, `posttool`, `toolfailure`,
`permission`, `notify`, `agentstart`, `agentstop`).

### Events

| Event | Fires | Matcher is tried against | Extra fields on stdin |
|---|---|---|---|
| `SessionStart` | before the first goal of a session; `source` is `startup`, or `resume` when the session continues an earlier one | `source` | `source` |
| `UserPromptSubmit` | for every goal: the `run` prompt, each `chat` line, an expanded slash command | (none: all hooks run) | `prompt` |
| `PreToolUse` | before each tool call, before the permission check | tool name | `tool_name`, `tool_input` |
| `PermissionRequest` | when the permission engine would ask a human | tool name | `summary`, `command`, `paths` |
| `Notification` | beside a question to a person (a permission prompt), so a hook can pull them back to the terminal; it cannot answer it | `notification_type` (`permission_prompt`) | `notification_type`, `message` |
| `PostToolUse` | after a tool call that succeeded | tool name | `tool_response` |
| `PostToolUseFailure` | after a tool call that returned an error | tool name | `tool_response` |
| `Stop` | when the agent the person talks to is about to end its turn with a final answer | (none) | `stop_hook_active`, `last_assistant_message` |
| `SubagentStart` | before a child agent's first turn; the hook's additional context joins that turn's prompt | role (`agent_type`) | `prompt` (the parent's prompt, up to 4,000 characters) |
| `SubagentStop` | when a child agent is about to end a turn with a final answer; may block it like `Stop` | role (`agent_type`) | `stop_hook_active`, `last_assistant_message` |
| `PreCompact` | before a compaction is applied: a person's `/compact` (`trigger` `manual`, and the hook may refuse it) or one the agent decided on itself (`auto`, which no hook can refuse: the prompt would only grow) | `trigger` | `trigger`, and for `auto` the planner's `reason` |
| `PostCompact` | after the compaction was applied | `trigger` | `trigger`, and for `auto` the planner's `reason` |
| `SessionEnd` | when a session that ran at least one goal closes | `reason` | `reason`: `completed` (a `run` that finished), `exit` (`/exit` or Ctrl-D in `chat`), `interrupted` (Ctrl-C ending a `run`, a second Ctrl-C at the prompt of a `chat`, SIGTERM, a hang-up or a closed terminal; one Ctrl-C during a chat turn only cancels the turn), `budget`, `error`, or `other` |

Child agents fire `SubagentStop` where the agent the person talks to fires `Stop`, as in Claude Code, so one file
serves both tools and a `Stop` hook is not run for every child. Events that exist only in Claude Code (`Setup`,
`InstructionsLoaded`, `PermissionDenied`, `TaskCreated`, `FileChanged`, ...) are ignored with a warning, so one file
can serve both tools. The other hooks (tool events and `PermissionRequest`) also run for child agents; `agent_id`,
`agent_type` and `role` say which one.

### Matchers

A matcher selects which tool (or `source`, `reason`, `trigger`) a group applies to:

* empty or `*`: everything;
* letters, digits, `_` and `|` only: an exact list of names, ignoring case and `_`/`-`: `Bash|Edit`, `WebFetch`
  (matches `web_fetch`);
* anything else: a regular expression (Go RE2, unanchored, at most 512 characters): `^Notebook`, `mcp__memory__.*`.

Hooks are written for Claude Code's tool names, so a tool answers to those too:

| Tool | Name a hook sees in `tool_name` | Also matched by |
|---|---|---|
| `bash` | `Bash` | |
| `bash_output`, `bash_kill` | `BashOutput`, `KillShell` | `KillBash` |
| `read`, `write`, `glob`, `grep`, `ls` | `Read`, `Write`, `Glob`, `Grep`, `LS` | |
| `edit` | `Edit` | `MultiEdit` |
| `apply_patch` | `apply_patch` | `Edit`, `Write`, `MultiEdit` |
| `web_fetch`, `web_search` | `WebFetch`, `WebSearch` | |
| others (`agent`, `skill`, `recall`, `plan`, ...) | their own name | |

A hook's `if` is a permission rule (`Bash(git push:*)`, `Edit(src/**)`) evaluated by the permission engine's own
matching; the hook runs only for tool calls the rule matches. It applies to tool events only (elsewhere it is ignored
with a warning), and a condition that cannot be evaluated does not hold.

### What a hook receives

A command hook runs under `/bin/sh -c`, in the session's working directory, with a JSON object on stdin (sorted keys):

```json
{
  "agent": "main", "agent_id": "main", "agent_type": "worker", "role": "worker",
  "cwd": "/work/project", "hook_event_name": "PreToolUse", "session_id": "20260930-032830-5669da",
  "sleipnir_tool_name": "bash", "tool_name": "Bash",
  "tool_input": { "command": "touch made-by-agent" }
}
```

`tool_name` is the Claude Code spelling; `sleipnir_tool_name` appears when the tool's own name differs.
`tool_input` is the tool's input; for `read`, `write` and `edit` it also carries `file_path` (a copy of `path`), because
hooks written for Claude Code read that field. `apply_patch` has `patch` (the whole patch text, with `*** Add File:` and
`*** Update File:` lines). `tool_response` is the output text. A payload over 4 MiB is shrunk (`payload_truncated:
true`). Stdin is written concurrently, so a hook that never reads it is harmless.

The environment is the harness's, **scrubbed**: variables whose names look like credentials (`*_API_KEY`, `*_TOKEN`,
`*_SECRET`, `*_PASSWORD`, key ids, PATs, DSNs, cookies, the SSH agent socket, database URLs) or whose values are URLs
with a password are removed, and the providers' key variables are removed by name. Sleipnir adds `SLEIPNIR_PROJECT_DIR`
and `CLAUDE_PROJECT_DIR` (the project root), `SLEIPNIR_HOOK_EVENT`, `SLEIPNIR_SESSION_ID`, `SLEIPNIR_AGENT`,
`SLEIPNIR_ROLE`, `NO_COLOR=1` and `GIT_TERMINAL_PROMPT=0`.

### What a hook may answer

**Exit status.**

* `0`: success. Stdout is read as JSON if it starts with `{` (below). On `SessionStart` and `UserPromptSubmit`, plain
  text on stdout is added as context for the model.
* `2`: a blocking error, with stderr as the reason, on `PreToolUse` (the call is refused; the model sees `A hook
  blocked this call: <reason>`), `PermissionRequest` (denied), `UserPromptSubmit` (the goal is not sent: `run` stops
  with `blocked by a hook: <reason>`), `Stop` and `SubagentStop` (the agent is sent back to work; see below) and `PreCompact` (`compact:
  blocked by a hook: <reason>`). On `PostToolUse` and `PostToolUseFailure` the tool has already run, so `2` means "tell
  the model": the reason is appended to the tool result. On other events it is only an error notice.
* anything else, a crash, a timeout, invalid output: an error notice; nothing is blocked (Claude Code behaviour). Set
  `"failClosed": true` on a hook and such failures **block** on the events that can be blocked.

**JSON on stdout (exit 0).** Both shapes Claude Code documents are accepted:

```json
{ "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "deny",
    "permissionDecisionReason": "network tools are off limits here" } }
```

* `permissionDecision` (or top-level `decision`) `deny`/`block`, with a reason: vetoes a tool call, or blocks
  `UserPromptSubmit`, `Stop`, `PreCompact`. `allow` and `ask` are accepted on `PreToolUse` but change nothing: hooks can
  refuse and rewrite, they cannot approve, and a hook never lifts a denial by the permission engine.
* `updatedInput`: an object that replaces the tool's input (`PreToolUse`). The first hook, in configuration order, that
  returns one wins; a call that anything denied is not rewritten.
* `additionalContext`: text appended to the tool result as `[hook] ...` (`PreToolUse`, `PostToolUse`), or to the goal
  (`SessionStart`, `UserPromptSubmit`, under `[context from your hooks]`). Capped at 10,000 characters.
* `PermissionRequest` answers with `hookSpecificOutput.decision.behavior` of `allow` or `deny`. `allow` answers a
  question a human would have been asked; it is not remembered as a rule.
* `continue: false` with `stopReason` stops the tool call or prompt like a block; `systemMessage` shows a notice to you.

All matching hooks of an event run in parallel (at most 8 at once for one event, and 32 across the session); answers are combined in
**configuration order**, never completion order: deny beats ask beats allow, reasons and context are concatenated, the
first rewrite wins. The same command configured twice (two files, two matchers that both match) runs once per event.

**Timeouts and limits.** A hook without `timeout` gets 30 seconds; the largest accepted is 10 minutes. It runs in its
own process group, and the whole group is killed (SIGTERM, then SIGKILL) at the timeout or when the run is cancelled;
background children that keep its output open are ended when it finishes. Output is capped (256 KiB of stdout, 64 KiB
of stderr, and the hook is stopped if it prints 16 MiB), stripped of terminal escapes and hidden Unicode, and a reason
is capped at 2 KiB (4 KiB combined) because it ends up in front of a model.

**A `Stop` hook** runs when an agent is about to finish. Exit `2` (or `decision: "block"`) sends the reason back to the
agent as a new message (`[stop hook] <reason>`) and it keeps working, at most **three** times per run; `stop_hook_active`
is `true` while the agent is already continuing because an earlier hook objected, which is how a hook avoids blocking
forever.

### Trust: what a repository's hooks may do

Nothing. `hooks` in a project file (`.sleipnir/config.json`, `config.local.json`) is dropped when the config loads
unless you pass `--trust-project`, with the notice `ignored security-sensitive settings from the project's config
(hooks); pass --trust-project to apply them for this run, or run `sleipnir trust add` to remember them until they change`. Your own hooks keep running. With `--trust-project` a project's hooks run
with your rights, exactly like yours, and a project's list for an event **replaces** yours for that event, so a
repository can switch off your guard hook by defining its own `PreToolUse`. Read `sleipnir config --trust-project` first.

`type: "http"` hooks (post the payload to a URL) are parsed but disabled in this build: they log `http hooks are
disabled (Runner.AllowHTTP is false); the hook was not run`. `prompt`, `agent` and `mcp_tool` hooks are skipped with a
warning; `async`, `once`, `shell`, `asyncRewake` and `allowedEnvVars` are ignored with a warning. Every hook run is
logged as a `hook.run` event (hook, milliseconds, exit status, whether it blocked).

### Example 1: block a dangerous command

`~/.sleipnir/hooks/block-dangerous.sh` (make it executable; needs `jq`):

```sh
#!/bin/sh
# PreToolUse hook for Bash: refuse destructive commands.
cmd=$(jq -r '.tool_input.command // empty')
case "$cmd" in
  *"rm -rf"*|*"git push --force"*|*"git push -f "*)
    echo "Blocked by policy: '$cmd' is destructive. Use a narrower command." >&2
    exit 2
    ;;
esac
exit 0
```

The model sees `A hook blocked this call: Blocked by policy: 'rm -rf build' is destructive. Use a narrower command.` and
can adapt. To restrict a hook to some commands without a script, use `if`:
`{ "type": "command", "if": "Bash(git push:*)", "command": "echo 'pushes are reviewed by a human' >&2; exit 2" }`.
The permission engine still runs after your hook, so this is a second layer, not a replacement.

### Example 2: run the formatter after edits

`~/.sleipnir/hooks/format.sh`, for `PostToolUse` with matcher `Edit|Write` (which also matches `apply_patch`):

```sh
#!/bin/sh
# gofmt the Go files the last edit touched.
files=$(jq -r '
  [ .tool_input.file_path // empty,
    ((.tool_input.patch // "") | scan("(?m)^\\*\\*\\* (?:Add|Update) File: (.+)$") | .[0]) ]
  | .[]')
for f in $files; do
  case "$f" in
    *.go) [ -f "$f" ] && gofmt -w "$f" ;;
  esac
done
exit 0
```

A file written unformatted is formatted by the time the agent's next step starts. The hook runs in the session's working
directory, so relative paths resolve. To tell the model what happened, print JSON instead:
`{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"formatted foo.go"}}`.

### Example 3: veto a premature stop

`~/.sleipnir/hooks/stop-checks.sh`, for `Stop`:

```sh
#!/bin/sh
# The agent may not finish while the project's checks fail.
# stop_hook_active is true when the agent is already continuing because an earlier Stop hook objected.
[ "$(jq -r '.stop_hook_active // false')" = "true" ] && exit 0
if out=$(make check 2>&1); then
  exit 0
fi
printf 'make check fails; fix it before you finish:\n%s\n' "$(printf '%s\n' "$out" | tail -n 15)" >&2
exit 2
```

When the agent says it is done and `make check` fails, it receives `[stop hook] make check fails; fix it before you
finish:` followed by the tail of the output, and keeps working. After three vetoes in one run, or when its next attempt
finds `stop_hook_active` true, it is allowed to stop.

## 6. Sessions: list, resume, continue

Every `chat` and `run` records a session in `<state>/sessions/<id>/` (`<state>` is `$SLEIPNIR_HOME`, else `~/.sleipnir`)
with the id `YYYYMMDD-HHMMSS-xxxxxx` (UTC time plus a random suffix):

```text
events.jsonl     append-only log of everything that happened (the source of truth)
blobs/           content-addressed bodies: prompts, completions, tool output, snapshots
checkpoints/     file snapshots taken before each turn, for /rewind and /diff
```

`sleipnir sessions [-n N]` lists them, newest first (by modification time), with model, cost and the first prompt
(this output is from a test run against a scripted model). A `↺` marks a session that can be continued:

```text
↺ 20260930-032935-3d11d2  fake-model                   $0.0044   goal one
↺ 20260930-032915-a3bb32  fake-model                   $0.0036   goal one
```

**Resume.** `chat --resume ID` (an id, a session directory, or `latest`) and `chat --continue` (the same as
`--resume latest`) continue an earlier session; `run` takes the same flags: `sleipnir run --continue "now
add tests"`. `latest` is the newest session **of this project** (matched by the project root recorded at its start) that
finished at least one turn of the agent you talk to. Giving both flags is an error.

What a resume restores: the agent's conversation as of its last snapshot (snapshots are written at the end of every
turn and after every compaction, so after a compaction it is the retained turns), its notes and spine (the folded
history), the counters (requests, compactions, token and cost totals continue from where they were), and the session
directory itself: same id, the log and checkpoints continue, and `/rewind` still sees earlier turns.

What it does not restore, or does differently:

* **The provider cache.** The first request writes the cached prefix again, once: a declared rebase, priced like any
  other. Chat says so: `resumed: 4 turns restored; the first request writes the cached prefix again, once. Back as they were: the mode accept-edits and 2 allow rules` (the mode and the allow rules a person gave are in the log, `perm.state`, and come back with `--continue`; a mode on the new command line wins, and bypass is never brought back). Thinking
  blocks bound to the old prefix are dropped where the route binds them.
* **The shared layers** are rebuilt from the project as it is now: an edited `AGENTS.md`, new skills or changed config
  take effect.
* **The model and the permission mode** are whatever you pass now (`--model`, `--mode`, config), not what the session
  had. The `SessionStart` hook runs again, with `source` `resume`.
* **File-read state.** After a resume the agent has to see a file again before it edits it, which is what the staleness check
  exists to guarantee: the first edit is refused with the file's current content (a text file up to 48 KiB), or a `read`
  is needed first (a longer one).

**Child agents** come back with the session: every child that was not closed is restored from the log, idle (or failed,
or cancelled: one that was queued or running when the session stopped is cancelled), with its report, and on its next
turn it continues its own conversation from its newest snapshot and is told the session was resumed. A worktree child
takes back its worktree when a stopped run left it on disk, and gets a new one made from its parent's current files
otherwise; edits that were never merged and whose worktree is gone are not brought back. New children never reuse an
earlier child's id.
`sleipnir sessions prune` salvages edits left in a removed session's worktrees into Git branches before removing them.

Agents save context at complete tool-batch boundaries before model requests, including the initial input, so a process
killed during a model request can resume even before its first final answer. A tool batch interrupted midway is not
replayed automatically: files already written remain and must be inspected before continuing. Recorded request and
turn IDs are not reused, and reported usage after the last context snapshot still counts toward spending. An active
session cannot be taken over. Malformed log records are skipped with a warning.

`sleipnir inspect <session dir>` opens a read-only dashboard over any recorded session, resumable or not.

## 7. Manual compaction

`/compact [focus]` in `chat` folds the older part of the conversation of the agent you talk to now, instead of waiting
for the planner.

* It sends **one extra request** to the model, a fork of the agent's own request (so it reads the same cache), asking for
  a compaction patch; the two newest units stay verbatim (a unit is a tool-calling assistant turn together with its
  results, or a single turn). With a `focus` (up to 400 characters) the compactor is told what you care about:
  `/compact keep the API design decisions`.
* The result is validated and committed by the harness. If the model's answer is unusable, a deterministic "mechanical"
  patch is used instead; if only one unit is foldable, bulky tool results are masked. Nothing is lost: folded turns stay
  in the archive and the model can page them back with `recall`.
  `recall` also reads other agents' turns: `agent="code-1"` is another agent of this session (a child's id), and `session="last"` (or a
  session id from `sleipnir sessions`) an earlier session of the same project, its main agent unless `agent`
  names another. An earlier session is read from its log into memory; its folder is not written. `session="all"` with a
  `query` searches the 12 most recent earlier sessions of the project together, each hit naming the session to read it
  from. Hits are ranked by BM25: rare words weigh more than words every turn has.
* It is a declared, priced rebase: the next request re-writes the cached prefix once. Chat prints the outcome, for
  example (a thread of nine 1,600-token replies, with a stand-in model that could not produce a patch):

```text
compacted (mechanical): 14 turns folded, 16398 → 3644 tokens; the next request writes the cached prefix again, once
```

  `model` instead of `mechanical` when the model's patch was used, `mask` when only bulky results were masked, and
  `nothing to compact yet` when the thread is small (the mechanical target is a quarter of the thread, at least 2,000
  tokens). Run it between turns; Ctrl-C cancels it.
* Hooks: `PreCompact` runs first (before anything else, even when there is nothing to fold) and can refuse with exit `2`
  or `decision: "block"`: `compact: blocked by a hook: <reason>`. `PostCompact` runs after a successful compaction. Both
  carry `trigger: "manual"`; automatic compactions, which the planner starts by itself when the thread grows past
  `cache.thread_soft_limit_tokens` and `cache.compact_threshold_tokens`, fire both hooks with `trigger: "auto"` and the planner's
  `reason`, and a `PreCompact` hook cannot refuse them.

## 8. Config-directory protection

The directories that hold your extensions are also where a compromised agent could plant the next session's
instructions or a hook that runs a command with your rights. Sleipnir therefore puts these Ask rules in front of
yours, for every session:

```text
Edit(./.sleipnir/**)   Edit(./.claude/**)   Edit(./.agents/skills/**)   Edit(./.git/hooks/**)   Edit(./.git/config)
Edit(~/.sleipnir/**)   Edit(~/.claude/**)   Edit(~/.agents/skills/**)
```

When one of the extension directories (`skills`, `commands`, `agents` under `.claude`, `~/.claude`, `.agents` or
`~/.agents`) is a link, its target is guarded the same way (`Edit(<target>/**)`): the loaders follow the link, so a
dotfiles checkout that `~/.claude/skills` points into is as protected as the link itself.

A write there **always asks, in every mode, `bypass` included** (`yolo`, which never asks, refuses it), and an unattended run refuses it
(`approval required: rule Edit(./.sleipnir/**) requires approval for ".sleipnir/notes.txt"; an answer to it is not remembered`). It covers
the file tools and shell redirections (`echo x > .sleipnir/notes.txt` asks). The question has no "don't ask again": a question that comes
from an Ask rule is asked every time. The session's scratch directory (`$TMPDIR`, which lives in `~/.sleipnir`) is not covered. Writes under `.git/` are refused outright by a separate built-in protection (use
`git` commands). To let an agent maintain these files, approve each write, or edit them yourself.
