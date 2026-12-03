# Configuring Sleipnir

This page is for people who installed the binary and want to point it at a model, tune permissions and limits, or
share settings through a repository. Extension files (instruction files, skills, slash commands, agent definitions,
hooks) are in `docs/EXTENDING.md`; every command and flag is in `docs/CLI.md`.

`sleipnir config` shows the configuration a session would use and which file each top-level key came from.
`sleipnir config --json` prints the merged result. Run it after every edit: it reports syntax errors with file, line
and column, and validates values.

Statements here were checked against the code and against the binary. Every key below is read by something. A key this
version does not know (a typo, or a setting of a newer version) is reported with a "did you mean" hint and has no
effect; provider options are checked the same way (section 7).

## 1. Where configuration comes from

Lowest precedence first:

| # | Source | Where | Notes |
|---|---|---|---|
| 1 | built-in defaults | the binary | listed per key in section 6 |
| 2 | user file | `~/.sleipnir/config.json` | trusted. `sleipnir init --user` writes a starter (mode 0600) |
| 3 | project file | `<project>/.sleipnir/config.json` | meant to be committed. `sleipnir init` writes a starter. Untrusted input (section 4) |
| 4 | local file | `<project>/.sleipnir/config.local.json` | same schema, for your own overrides of a shared project file. Keep it out of git (`sleipnir init` adds it to `.gitignore`). Untrusted like the project file |
| 5 | environment | `SLEIPNIR_*` variables | section 5 |
| 6 | flags | `--model`, `--mode`, `--budget-usd`, ... | not part of the file schema: each flag overrides one setting (section 2) |

The **project root** is the nearest directory, from the working directory upwards, that contains `.git` (a directory
or a file, as in worktrees) or a `.sleipnir/` directory. The `.sleipnir/` in your home directory does not make your
home a project. With no marker, the working directory is the root. `chat` and `run` take `--cwd DIR` to start the
search elsewhere; `config` and `doctor` always start from the directory you run them in.

`$HOME` decides where the user file lives. `SLEIPNIR_HOME` is a different thing: it moves the *state* directory
(recorded sessions, the model-catalogue cache, `rl-work`) and nothing else. The user's config, instruction file,
skills, commands and agent definitions are always under `$HOME/.sleipnir/`.

A file that does not exist is skipped. A file that cannot be read or parsed stops the run with an error; Sleipnir
never continues with part of a configuration, because silently dropping a layer could drop a `deny` rule.

Example output (example (a) in section 9; temp directory shortened to `~`):

```text
layers (lowest precedence first):
  defaults  defaults (active)
  user      ~/.sleipnir/config.json (found)
  project   ./.sleipnir/config.json (not found)
  local     ./.sleipnir/config.local.json (not found)
keys:
  models       ~/.sleipnir/config.json
  permissions  ~/.sleipnir/config.json
  providers    ~/.sleipnir/config.json
  swarm        ~/.sleipnir/config.json
configuration is valid
```

## 2. Precedence and merging

Layers are merged by presence, not by value:

* objects merge key by key, recursively (`providers`, `providers.<name>`, `permissions.roles.<role>`, every section);
* lists replace the list below them: a higher layer's `permissions.allow` does not add to a lower one, it replaces it.
  The exceptions are the guardrails, which a repository can only add to: `permissions.deny`, `permissions.ask`, the
  same per role (`permissions.roles.<role>.deny`, `.ask`) and the events under `hooks`. In a project file
  (`.sleipnir/config.json` or the local override) a longer list appends to yours, and a shorter one, an empty one or
  `null` changes nothing;
* a scalar is overridden only if the higher layer contains the key, so an explicit `false` or `0` beats a `true` or
  `5` below it;
* `null` deletes whatever the lower layers set for that key (except for the guardrails above, when it comes from a
  project file);
* each event under `hooks` (`hooks.PreToolUse`, ...) adds the project's hook groups after yours when the project is
  trusted (yours run first, so a guard hook of yours cannot be switched off by a repository); between two of your own
  layers a later one replaces the event as a whole;
* unknown top-level keys are kept but do nothing, and produce a warning with a "did you mean" hint. Unknown keys
  inside a section are ignored with a warning. `$schema` and other `$`-prefixed top-level keys are editor metadata and
  never warn.

Worked example. The user file sets nothing about the swarm; the project file has `"swarm": {"max_workers": 12}`; the
local file has `"swarm": {"max_workers": 6}` and `"models": {"default": null}`; the shell exports
`SLEIPNIR_SWARM_MAX_WORKERS=30`:

| Source | `swarm.max_workers` |
|---|---|
| project file | 12 |
| + local file | 6 (and `models.default` from lower layers is removed) |
| + `SLEIPNIR_SWARM_MAX_WORKERS=30` | 30 |

Flags are applied by the commands themselves, after the merge, and always win over every layer:

| Flag | Overrides | Commands |
|---|---|---|
| `--model M` | `models.default` (and `SLEIPNIR_MODEL`) | `chat`, `run`, `swarm`, `doctor`, `rl rollout`, `rl eval` |
| `--mode M` | `permissions.mode` (role profiles under `permissions.roles` still apply) | `chat`, `run`, `swarm` |
| `--budget-usd N` | `swarm.budget_usd` (and, with `--swarm`, the built-in cap), and it also caps a single agent. Zero, negative and NaN are not budgets: `0` is the same as leaving the flag out, and the others are refused. To run a swarm without a cap set `swarm.budget_usd` to 0 in your own file or `SLEIPNIR_SWARM_BUDGET_USD=0` | `chat`, `run`, `swarm` |
| `--swarm N` | the team size: a manager and N workers (the manager is not counted). `0` is a single agent; a team has at least 8 workers, and the default team is one slot of each role. `swarm.max_workers` is the ceiling: a request for more workers than it allows is refused before anything starts | `chat`, `run` |
| `--role-model role=M` | the model of one role (repeatable). A role the session does not have is an error (`no role named "backnd"`, with the roles it has); without `--swarm` there is only one agent and the flag draws a warning. Given more than once for a worker role, or as a bare role (`--role-model backend`), the values are the team instead: one worker slot each, on its model or the role's, and only the listed roles have slots (`--role-model backend --role-model backend --role-model frontend …`, at least 8). `compactor` and `mailman` only take a model | `chat`, `run`, `swarm`, `web`, `rl rollout`, `rl eval` |
| `--team NAME` | a saved team: `.sleipnir/teams/NAME.json` in the project (found from the directory `sleipnir` runs in), else `~/.sleipnir/teams/NAME.json`, or a path to such a file. `{"description": "…", "slots": ["backend=provider/model", "backend", "frontend", …], "models": {"manager": "provider/model", "judge": "…"}}`: every slot is a worker of the team, in order (a bare role runs on the role's model; at least 8 slots, as with `--role-model`), and `models` names the models of the roles that are not workers (manager, compactor, judge, mailman, embedder, reranker, vision). Unknown fields are refused. `--role-model` values given with it add to the team. A missing name lists the teams that exist. `/team save NAME` in the chat, and Saved teams in the web interface, write these files from a running team or the New session dialog; `/team show NAME`, Copy and Download share one, and Import in the web interface reads one back | `chat`, `run`, `swarm`, `web` (for new sessions) |
| `--auto-docs` | `swarm.auto_docs` | `chat`, `run`, `swarm`, `web` |
| `--manager-approves` | `permissions.manager_approves` | `chat`, `run`, `swarm`, `web` |
| `--manager-answers-after D`, `--manager-answers-up-to LEVEL` | `permissions.manager_answers_after`, `permissions.manager_answers_up_to` | `chat`, `web` |
| `--compact-at N` | `cache.compact_at_percent`, for that session: 10 to 90; `0` is the same as leaving the flag out. A session restarted from the chat or the page keeps it | `chat`, `web` |
| `--no-web` | removes `web_fetch` and `web_search` | `run`, `swarm` |
| `--trust-project` | the trust gate of section 4 | `chat`, `run`, `swarm`, `config`, `doctor` |
| `--delegated` | another program chose the run's goal, `--verify` and `--resume`: `--verify` is judged as a shell command of the run, and a resume brings back no recorded allow rules and no wider mode. `sleipnir mcp serve` sets it ([MCP](MCP.md)) | `run`, `swarm` |

## 3. File format

Files are JSONC: JSON with `//` and `/* */` comments and trailing commas. A UTF-8 byte-order mark is skipped, an empty
file (or one with only comments) is an empty object, and a file is limited to 1 MiB and 64 levels of nesting. Strings
use double quotes. A number where an integer is expected must be an integer.

Every problem in every layer is reported in one run, with file, line, column and field path, for example:

```text
sleipnir: ~/.sleipnir/config.json:7:28: swarm.max_workers: expected an integer, got a string
~/.sleipnir/config.json:3:26: providers.acme.dialect: unknown dialect "openai" (valid: anthropic, openai-chat, openai-responses)
~/.sleipnir/config.json:3:48: providers.acme.base_url: must be an absolute http(s) URL such as https://api.example.com/v1
~/.sleipnir/config.json:3:86: providers.acme.api_key_env: must be the NAME of an environment variable (letters, digits and underscores), not the key itself
~/.sleipnir/config.json:5:26: models.default: must look like "provider/model", got "gpt-5"
~/.sleipnir/config.json:6:28: permissions.mode: unknown permission mode "paranoid" (valid: default, accept-edits, plan, bypass, yolo)
~/.sleipnir/config.json:6:46: permissions.allow[0]: rule "Bash(git status": missing closing parenthesis
~/.sleipnir/config.json:7:49: swarm.budget_usd: must be zero (no limit) or a positive amount
```

**Never put a key in a file.** A provider names the environment variable that holds its key (`api_key_env`); the
variable is read when the session starts. A value in a file that looks like a credential (a well-known key prefix, or a
long token-like string under a key named `key`, `token`, `secret` or `password`) produces a warning, and a
`api_key_env` that is not a valid variable name is an error (the message does not echo the value).

## 4. Trust: project files are untrusted input

`<project>/.sleipnir/config.json` and `config.local.json` arrive with a repository, which may be someone else's.
Settings that could send your API key to another host, run commands or widen what the agent may do without asking are
**ignored unless you pass `--trust-project`**:

| Ignored key | Why |
|---|---|
| `providers.<name>.base_url` | redirects requests, and the key that signs them |
| `providers.<name>.api_key_env` | chooses which environment variable is sent |
| `providers.<name>.headers` | can add credentials or route requests |
| `providers.<name>.options` | provider-specific behaviour, may hold URLs |
| `providers.<name>.auth`, `.dialect` | choose which credential is sent and how; a ChatGPT sign-in is never sent on a project's choice, trusted or not |
| `providers.<name>.allow_hosts`, `.allow_insecure_http` | say where your key may go: dropped from **every** project layer, trusted or not (section 6) |
| `resources.*` | how much of your machine the agents' commands may take: dropped from **every** project layer, trusted or not (section 6) |
| `storage.*` | what the harness removes from your data directory by itself: dropped from **every** project layer, trusted or not (section 6) |
| `permissions.mode` | `bypass` and `yolo` turn off the prompts |
| `permissions.allow` | pre-approves actions |
| `permissions.roles.<role>.mode`, `.allow` | the same, per role |
| `hooks` | runs commands |
| `mcp` | starts servers |
| `tools.web_allow_private`, `tools.web_allow_hosts` | reaches internal networks |
| `swarm.budget_usd` | the built-in cap on what a swarm may spend (section 6): a repository must not be able to lift it |
| `permissions.manager_approves`, `permissions.manager_answers_after`, `.manager_answers_up_to` | let the manager answer for you (`manager_approves: false` is harmless) |
| `swarm.push_progress` | the older spelling of `plugins.enabled.push-progress`: pushes with your credentials (`false` is harmless) |
| `plugins.enabled.<id>` | turning a plugin on; turning a built-in one off applies without trust, except `hooks`, which runs your own hooks, and turning off an installed external plugin needs trust too, since its hooks may be your guards |
| `plugins.profile` | a profile that turns the hooks off (`minimal`); `standard`, `team` and `headless` apply without trust |
| `plugins.settings.<id>` | a plugin's settings are written into the commands of its hooks and servers |

A project file that replaces a section holding one of these keys with `null` or another value that is not an object
(`"swarm": null`, `"plugins": {"enabled": null}`) is ignored the same way: it would take your own setting with it.

Everything else in a project file applies without trust: `models`, `cache`, `swarm` (`isolation` and `mailman` reduce
what an agent can reach or change nothing about it, and a project cannot choose where anything is written), the tool
limits, and `permissions.ask` and `permissions.deny` (a project can add to your lists, never remove from them). Providers are gated as a whole: an untrusted project contributes no provider entry at all, not even one without
a URL.

In a session (`chat`, `run`, `swarm`) an untrusted project's sensitive settings are dropped with a notice such as
`ignored security-sensitive settings from the project's config (hooks); pass --trust-project to apply them for this run, or run `sleipnir trust add` to remember them until they change`.
`sleipnir config` lists them under "security-sensitive settings from project files" (with `--trust-project` it lists
the same settings as applied).

`--trust-project` is all or nothing and lasts for one command; nothing is remembered. It gates more than config: the
project's instruction files (`AGENTS.md`, ...), skills, slash commands and agent definitions are also read only with it
(`docs/EXTENDING.md`). `models` and every `rl` command never trust a project file: put the provider they need in your
user file, or pass `--base-url`/`--api-key-env` to `rl` and `doctor`.

What a repository cannot do, trusted or not: remove or shorten your `permissions.deny` and `permissions.ask` rules,
or switch off your hooks. Run `sleipnir config` in a repository you do not know: the layers and the origin of every
value are listed, and the security-sensitive settings the project made are named.

## 5. Environment variables

### Settings

Each `SLEIPNIR_*` variable that names a setting is one entry above the files and below the flags. An empty value counts
as unset, booleans accept `1/true/yes/on` and `0/false/no/off`, lists are comma-separated, and a value of the wrong
type is an error that names the variable (`env:SLEIPNIR_SWARM_MAX_WORKERS: swarm.max_workers: expected an integer, got
"lots"`). Other `SLEIPNIR_*` variables are ignored. Providers, hooks and MCP servers can only be set in files.

| Variable | Setting |
|---|---|
| `SLEIPNIR_MODEL` | `models.default` |
| `SLEIPNIR_MODEL_<ROLE>` | `models.roles.<role>` (the role name is lower-cased: `SLEIPNIR_MODEL_MANAGER`) |
| `SLEIPNIR_PERMISSION_MODE` | `permissions.mode` |
| `SLEIPNIR_<SECTION>_<FIELD>` | any scalar or list field of a section, named by its JSON path in upper case |

`SLEIPNIR_NO_UPDATE_CHECK` is not a setting but a switch: when it is set, the chat does not look (once a day, in the background) for a newer release to say so at
its start (`sleipnir update`, in `docs/CLI.md`).

The last form covers: `SLEIPNIR_MODELS_DEFAULT`, `SLEIPNIR_PERMISSIONS_MODE`, `SLEIPNIR_PERMISSIONS_ALLOW`,
`SLEIPNIR_PERMISSIONS_ASK`, `SLEIPNIR_PERMISSIONS_DENY`, `SLEIPNIR_CACHE_SHARED_TTL`,
`SLEIPNIR_CACHE_MIN_LAYER_FOR_BREAKPOINT`, `SLEIPNIR_CACHE_COMPACT_THRESHOLD_TOKENS`,
`SLEIPNIR_CACHE_THREAD_SOFT_LIMIT_TOKENS`, `SLEIPNIR_CACHE_HOT_MAX_TOKENS`, `SLEIPNIR_CACHE_AFFINITY_SHARDS`,
`SLEIPNIR_SWARM_MAX_WORKERS`, `SLEIPNIR_SWARM_REQUESTS_PER_MINUTE`, `SLEIPNIR_SWARM_MAX_CONCURRENT_REQUESTS`,
`SLEIPNIR_SWARM_ISOLATION`, `SLEIPNIR_SWARM_MAILMAN`, `SLEIPNIR_SWARM_BUDGET_USD`, `SLEIPNIR_TOOLS_MAX_OUTPUT_CHARS`,
`SLEIPNIR_TOOLS_DEFAULT_TIMEOUT_SEC`, `SLEIPNIR_TOOLS_MAX_TIMEOUT_SEC`, `SLEIPNIR_TOOLS_WEB_ALLOW_PRIVATE` and
`SLEIPNIR_TOOLS_WEB_ALLOW_HOSTS`. (A variable that sets a gated key is yours, not the repository's, so the trust gate
does not apply to it.)

### Other variables the binary reads

| Variable | Used for |
|---|---|
| the variable named by a provider's `api_key_env` | the API key. Built-in providers: `HEIMDALLM_API_KEY`, `OPENROUTER_API_KEY`, `OPENAI_API_KEY`. At start-up the harness moves every `*_API_KEY` variable (and any other variable a provider names) out of its own environment into memory, so nothing it starts (git, hooks, verifiers, MCP servers, the agent's shell) inherits it; name yours `..._API_KEY` |
| `<NAME>_BASE_URL` | overrides the `base_url` of provider `<NAME>` (upper-cased, `-` becomes `_`): `HEIMDALLM_BASE_URL`, `OPENROUTER_BASE_URL`, `OPENAI_BASE_URL`, `LOCAL_BASE_URL`. Applies to configured providers too. The environment is not your word (a `.envrc` or a CI job can set it), so the key follows an override only to the provider's own host, to loopback, or to a host in `allow_hosts`; anything else is refused with the line of configuration that would allow it |
| `SLEIPNIR_HOME` | the data directory (default `~/.sleipnir`): `sessions/` (with each session's scratch `tmp/`), `worktrees/`, `rl-work/`, `lore/`, `run/` and the rest (`docs/STORAGE.md`). Your user configuration, credentials, memory notes, teams and plugins stay in `~/.sleipnir` |
| `SLEIPNIR_INSPECT_TOKEN` | access token for `sleipnir inspect` on a non-loopback address |
| `BRAVE_API_KEY`, `TAVILY_API_KEY`, `SEARXNG_URL` | enable the `web_search` tool (the first one set wins, in this order); without one only `web_fetch` exists |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | honoured by the provider clients and the web tools |

The agent's own shell commands do not inherit variables whose names or values look like credentials (`*_API_KEY`,
`*_TOKEN`, `*_SECRET`, `GITHUB_TOKEN`, URLs with a password, well-known key formats), and there is no setting to pass
them through in `chat`/`run`. Hooks are scrubbed the same way (`docs/EXTENDING.md`).

## 6. Key reference

Types are JSON types. "Applied" says where the key has an effect: `yes` everywhere, `swarm` only in swarm sessions.

### `providers`

An object of named endpoints. A name may not be empty, contain whitespace or contain `/` (model references are
`provider/model`). These providers exist without being configured, each usable as soon as its key variable is set:

| Name | `base_url` | `api_key_env` | Options and headers |
|---|---|---|---|
| `heimdallm` | `https://api-staging.heimdallm.com/api/v1` | `HEIMDALLM_API_KEY` | `session_header`, `cache_key_body`; header `X-Title: Sleipnir` |
| `openrouter` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` | `session_header`; header `X-Title: Sleipnir` |
| `openai` | `https://api.openai.com/v1` | `OPENAI_API_KEY` | `cache_key_body` |
| `opencode-go` | `https://opencode.ai/zen/go/v1` | `OPENCODE_API_KEY` | `session_header_name: x-opencode-session` |

A configured entry with the same name and **its own `base_url`** replaces the built-in one entirely: it defines the provider outright and
inherits nothing, in particular not the built-in key variable. An entry with **no `base_url`** (typically one that only sets `allow_hosts`) extends
the built-in provider: its URL, dialect, key variable, options and headers stay.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `dialect` | string | `openai-chat` | yes | The wire protocol: `openai-chat` (OpenAI-style chat completions), `anthropic` (Messages API) or `openai-responses` (OpenAI's Responses API: `{"dialect": "openai-responses"}` on an `openai`-style provider with a key; options `reasoning_summary` (`auto`, `concise`, `detailed`: ask for the reasoning's summary), `extra_body`, `model_extra_body`, and the timeouts of the others) |
| `auth` | string | none (an API key) | yes | `chatgpt-plan`: the provider is a ChatGPT plan, signed in with `sleipnir login chatgpt` (the built-in provider `chatgpt` is one). There is no key; the dialect is `openai-responses`; where the token goes is the provider's own `base_url`, never an environment variable's or a project file's |
| `base_url` | string | none | yes | Absolute http(s) URL, required for every provider that is not built in. `openai-chat` posts to `<base_url>/chat/completions`. `anthropic` posts to `<base_url>/v1/messages`, or to `<base_url>/messages` when the URL already ends in `/v1`. A trailing `/` is ignored. Credentials inside the URL produce a warning. A key is sent over `https`, or over plain `http` to loopback only, unless `allow_insecure_http` says otherwise; a redirect is followed only within the original scheme, host and port |
| `allow_hosts` | list of strings | none | yes | **User file only.** Hosts, besides the provider's own, that may receive its key when the URL arrives through the environment (`<NAME>_BASE_URL`) or a project file: `"gateway.example.com"` or `"gateway.example.com:8443"`, case-insensitive. A refusal prints the exact snippet to add |
| `allow_insecure_http` | bool | `false` | yes | **User file only.** Lets the key travel over plain `http` to a host that is not this machine (a trusted LAN proxy). Warned about by `sleipnir config` |
| `api_key_env` | string | none | yes | The **name** of the environment variable holding the key. If set and the variable is empty when a session starts: `provider "x" needs NAME to be set`. If omitted, no credential header is sent (local servers). `openai-chat` sends `Authorization: Bearer <key>`; `anthropic` sends `x-api-key: <key>` unless `options.auth_style` is `bearer` |
| `suggested_model` | string | `meta-models/muse-spark` on `heimdallm`, else none | yes | The model a picker starts on while nothing chose one (no `models.default`): the first-run picker of `sleipnir` and the New session dialog of `sleipnir web`. A model id of this provider, or the start of one, so that a newer version is still found; a model the provider does not list is not offered. An entry that only tunes a built-in provider keeps the built-in suggestion |
| `headers` | object of strings | none | yes | Extra headers on every request. Names must be valid HTTP tokens, values may not contain CR, LF or NUL. On `anthropic`, an `anthropic-beta` header is merged with the betas the adapter needs instead of replacing them |
| `options` | object | none | yes | Dialect-specific request options, section 7. An option the dialect does not read is a warning (with a "did you mean" hint, or the dialect it belongs to), a value of the wrong kind or outside what the adapter takes is an error |

**Model references.** A model is written `provider/model`, and the model part may contain slashes
(`heimdallm/deepseek/deepseek-v4.1-flash` is provider `heimdallm`, model `deepseek/deepseek-v4.1-flash`). A **bare id**
(no known provider before the first slash) goes to the default provider, which is: the only provider under
`providers`, otherwise the first of `heimdallm`, `openrouter`, `openai` whose key variable is set. With two or more
configured providers and none of the built-in keys set there is no default and a bare id fails with `no provider
configured`. A provider of your own (`sleipnir init --user --local-url URL` writes one named `local`) makes it the only
configured provider: from then on a bare marketplace id such as `deepseek/deepseek-v4.1-flash` is sent to it. Write
`heimdallm/deepseek/...` or add the provider you use next to it.

### `models`

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `default` | string | none | yes | `provider/model` used when neither `--model` nor `SLEIPNIR_MODEL` is given. It must contain a `/`; a bare id such as `gpt-5` is a validation error here (it is fine after `--model`). A model chosen for a running session (`/model` in the chat, Use on the web page's Models) lasts as long as that session; `sleipnir models default provider/model` and Default on the Models page write it here in your user file, and `sleipnir models default` alone shows the value a start reads and the file or variable it comes from |
| `roles` | object | none | yes | Role name to `provider/model` for swarm roles (`manager`, `worker`-style roles, your own definitions, `mailman`). Lowest priority: `--role-model role=provider/model` and `model:` in an agent definition (`docs/EXTENDING.md`) come first. An entry for a role a session does not have is not an error: one file may serve projects with different roles. The role `compactor` is not an agent: it names the model that writes the compaction summaries for every agent (`qwen/qwen3.8-flash-next` is a cheap choice). It shares no cache with the agent, so it reads the thread at full input price, and it is used only while the thread fits three quarters of its context window; past that, and when no `compactor` is set, each agent compacts on its own model and its own cache. A compactor that writes 5 of its last 8 patches in a form that cannot be used (JSON that does not parse, a tool call in place of the patch) is benched for the session: every agent compacts on its own model, the compactor is asked again every 10th compaction, and it writes the summaries again once 3 of those probes in a row were usable. The chat and the log say when it is benched and when it is back. The role `vision` is not an agent: it names the model that writes the description that replaces an image in an agent's history once the image is no longer attached (docs/CACHE-DESIGN.md, Images), so an agent on a model that cannot see still works from the pictures it is given; without it each agent's own model describes. The role `judge` is not an agent either: it names the model that judges a standing goal (`/goal`). Without it the session's model judges; with it, when its model differs from the session's, a "done" from the judge is confirmed by a second judgment on the session's model, the goal is met only when both find it met, and the `goal.judge` record names the judge's model and the confirmation's verdict. The roles `embedder` and `reranker` are not agents: `embedder` optionally names an embeddings model (an OpenAI-compatible `POST /embeddings` on its provider) with which the lesson memory of standing goals, saved in `~/.sleipnir/lessons.json` (docs/UX.md), finds lessons by meaning as well as by keyword; `reranker` optionally names a model behind `POST /rerank` that orders what was found. Their costs, as their endpoints report them, count with the judge's. `--no-memory` turns both off for a session. In the chat, `/roles` shows what each role runs on, and `/roles ` opens a menu of the roles and then, after the `=` of one, of the models (the chat restarts with the choice) |
| `favorites` | list | none | yes | `provider/model` references that `sleipnir models` lists first, marked `*` (`sleipnir models fav add REF`, `rm`, `list` edit it in your user config) |

**Catalogue and price overrides: there are none.** No key sets a price. Prices come from, in order: a built-in table of
well-known models; the endpoint's own catalogue, fetched from `<base_url>/models` when the model is not in the table and
cached for six hours under `<state>/cache/`; a conservative fallback ($3 per million input tokens, $15 output). When an
endpoint reports the cost of a call (Heimdallm does, as `usage.cost`) the bill uses that figure and the table is only an
estimate.

**The context window is the provider's.** A session takes each model's window from what its provider reports: the
endpoint's catalogue entry (`context_length`, or vLLM's and SGLang's `max_model_len`), or for a ChatGPT plan the plan's own
model list (`context_window`), for a model the table knows as well as for one it does not; the table keeps its prices. A
catalogue entry that gives a window and no prices (vLLM's) gives the window only: prices it did not publish are not taken
as zero. Where the provider reports none, the table's window stands, else the fallback's 200k (8192 for a keyless server on
this machine). A model the table does not know on a server of this machine whose catalogue gives no window takes the window
the server says it serves the model with, never the model's maximum: llama.cpp's `/props` (the slot's `n_ctx`), the
instance LM Studio has loaded (`/api/v1/models`; a model it has not loaded says nothing), and Ollama's `num_ctx` for the
model (`/api/show`, at most the model's own context length) or else the context its running model was loaded with
(`/api/ps`). Those questions take three seconds at most, carry no key and are asked once per model in a session. The provider's
`options.context_window` overrides what the provider reports, and `--context-window N` on `run` overrides both for the main
model of one run. The window decides where compaction keeps the prompt. The plan's list is kept beside the catalogues
(`<state>/cache/chatgpt-models-*.json`: slugs, names and windows, never a token) for the same six hours. It is asked for
at most three seconds while a session starts and only with an access token that needs no renewal (a renewal cut off
midway could lose the rotated refresh token); while it cannot be asked, an older copy is used. A catalogue or list that
cannot be read is not asked again in the same session. A session that makes no network lookups (RL rollouts, `sleipnir
demo`) asks nobody: the table's windows stand, and the fallback's for a model the table does not know.

This holds for every model of a session: the main one, the models of roles (`--role-model`, `models.roles`, an agent
definition's `model:`, the mailman's), a team's slots, the `compactor` and the model `/model` switches to. `session.start` in
the event log records what each was described with: the numbers, where the prices came from (`source`: `catalogue`,
`table`, `given`, `fallback`) and where the window came from (`context_source`: the same values, plus `configured` for
`options.context_window`, `override` for `--context-window` and `server` for what a server of this machine said it serves). `sleipnir inspect` prices the run with those numbers, so
its dollar figures for a marketplace model are the gateway's, not the fallback's. `sleipnir models` prints a marketplace
catalogue with prices.

**Fallback model.** `--role-model fallback=provider/model` (or `models.roles.fallback`) names a model that takes over the
requests of any other model of the session, a team's included, whose endpoint has been out (a status of 500 or more, a
429, no answer) for a minute. The session says so in a notice. For ten minutes the requests go to the fallback; the next
request after that tries the model's own endpoint first, and goes on to the fallback while the endpoint is still out.
A shorter outage, and a failure that is not an outage (a bad request, a refused key), is the model's own answer, as
without a fallback. The fallback answers prompts shaped for the model it stands in for, with no prompt cache of theirs, and the run's
cost is counted at that model's prices: pick one with at least its context window.

The built-in table (`internal/cost/defaults.go`) holds Anthropic's Claude models and OpenAI's `gpt-6-astra`, `gpt-6.1-sol`,
`gpt-6-sol`, `gpt-6-luna`, `gpt-5.6-sol`, `gpt-5.6-terra` and `gpt-5.6-luna`. The OpenAI prices are the API's standard tier
for short context (at most 272k input tokens), per million tokens, from <https://developers.openai.com/api/docs/pricing>:
input, cached input, cache writes (the short-context cache-write rate, 1.25 times input) and output. A prompt longer than
272k tokens is billed at higher long-context rates that the table does not model, so its figure is a lower bound. The table prices `openai/<model>`
(the API with a key) and the same model on a marketplace (`openrouter/openai/gpt-6-luna`); the request still names the model
as the reference does. Their context window in the table is a cautious 200k, used where the provider reports none (OpenAI's
own `/models` lists ids only); a marketplace's catalogue or a ChatGPT plan's list gives the real one.

**A ChatGPT plan.** A plan (`auth: chatgpt-plan`, the built-in provider `chatgpt`) bills nothing per token. Its usage is
shown at the API list price of the same model from the table, marked as the plan's: `≈$0.12 plan` in the terminal and the
same figure with a `plan` tag in the browser, both explained as "at API list price; billed to your ChatGPT plan". In the
event log every `model.response` of a plan's model keeps `cost_usd` at 0 and adds `list_usd` (its usage at the list price;
0 when the table does not know the model), `session.start` records the list prices with `"plan": true`, and `session.end`
adds `list_usd` and `"plan": true`. Responses of every other model have no `list_usd`: their `cost_usd` is the figure shown.
Savings and the cost of cache misses of a plan's session are computed at the same list prices.

**Budgets count what is billed.** `--budget-usd`, `/budget`, a team's `swarm.budget_usd` (the $50 default), a scheduled job's
budget and the RL caps read `cost_usd` only. A plan's usage never fills them, whatever its list-price value. A budget gauge
fills with what is billed: a session that is all on a plan says "plan" and stays empty, and one that mixes a plan with billed
models fills with the billed part.

`sleipnir models --provider chatgpt` uses the saved ChatGPT sign-in. A plan's model is listed at the API list price of the
same model with its output price tagged `plan` (`?` when the table does not know the model), and a note on stderr says what
the tag means. `--max-price` filters a plan's models by that list price; one with no known list price is left out by any
limit. Settings › Models in the browser and the chat's `/model` menu show the same prices and tag. Each listing that asks the
plan keeps its answer where sessions read the windows. Tuning a built-in provider
without setting `base_url` preserves its authentication mode.
An explicit `models --base-url URL` lists that endpoint without borrowing the
ChatGPT sign-in token.

### `permissions`

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `mode` | string | `default` | yes | `default`, `accept-edits`, `plan`, `bypass` or `yolo`. `--mode` and `SLEIPNIR_PERMISSION_MODE` override it. `bypass` and `yolo` warn: neither asks; `bypass` refuses the very dangerous and says why, `yolo` allows it and belongs in a sandbox |
| `allow` | list of rules | `[]` | yes | Actions that need no question |
| `ask` | list of rules | `[]` | yes | Actions that always ask, whatever the mode or the allow list says |
| `deny` | list of rules | `[]` | yes | Actions that are refused, in every mode |
| `roles` | object | none | yes | Per-role overlay: `roles.<role>` with `mode`, `allow`, `ask`, `deny`. Section 8 |
| `manager_approves` | boolean | `true` | yes | In a team, a worker's routine permission question (one that stays inside the workspace, reaches no network but this machine, or only the package index for an install into a virtual environment of the workspace, and that no `ask` rule, protection or high-risk marker covers) goes to the manager first, which answers yes, no with an instruction, or passes it to the person; a question it leaves unanswered for a minute comes to the person. `--manager-approves=false` turns it off for one session (`docs/SWARM-PROTOCOL.md`, section 2) |
| `manager_answers_after` | duration | unset | yes | In a team, how long a worker's question may wait for the person before the manager answers it for them (`"10m"`). The person's question is withdrawn and shows that the manager answered and how. Unset or `"0"`: the question waits for the person however long that takes. `--manager-answers-after` overrides it for one session |
| `manager_answers_up_to` | string | `medium` | yes | The most dangerous question the manager answers after `manager_answers_after`: `low` (routine: inside the workspace, nothing guarded), `medium` (also the network, files outside the workspace, commands that cannot be checked beforehand) or `high` (also the high-risk class, guarded paths and your `ask` rules). Hard denies and `deny` rules are refusals, never questions. `--manager-answers-up-to` overrides it |

Rule syntax, precedence, modes and examples are in section 8. Every rule is parsed when the file loads, so a typo is
an error with a line number, not a rule that silently never matches. A rule that is in both `allow` and `deny` is a
warning.

### `cache`

Tuning of the prompt-cache engine. A `0` means "use the engine's default".

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `instruction_max_tokens` | integer | `0` (automatic) | yes | Instruction-file allowance in the shared layer. Automatic uses the smaller of 16,384 tokens and one quarter of the initial main model's context window. A positive value sets an explicit allowance; choose one that leaves room for tools, conversation, and output on every model in the team. Selected once per session; restart to apply changes |
| `shared_ttl` | string | `5m` | yes | `5m` or `1h`: the lifetime requested for the shared and role layers on a provider with explicit breakpoints (the Messages dialect). `1h` costs more per cache write and pays for a swarm or a session that is used over more than five minutes. Chat-completions providers cache by prefix and have no such setting |
| `min_layer_for_breakpoint` | integer | `1500` | yes | Do not place a cache breakpoint after a layer smaller than this many tokens. A `0` behaves like the default: a positive value is needed to change it. Single agents and every agent of a swarm |
| `compact_at_percent` | integer | `0` (25) | yes | Share of each model's context window, in percent from 10 to 90, that an agent's conversation may fill before the planner considers a compaction; it is forced halfway from there to 95% of the window, and the whole prompt counts as near the window no earlier. The window is the one the session recorded for the model (`session.start`). A higher share keeps more of what the agent read in view and costs more input tokens per request; a lower one compacts sooner. `--compact-at` sets it for one session, and the New session dialog of `sleipnir web` has a slider for it |
| `compact_threshold_tokens` | integer | `0` (60,000) | yes | Thread size at which compaction is forced whatever it costs: for a model whose window is not known, and for every model when it or `thread_soft_limit_tokens` is set and `compact_at_percent` is not |
| `thread_soft_limit_tokens` | integer | `0` (20,000) | yes | Thread size at which the planner starts considering a compaction, where `compact_threshold_tokens` applies |
| `compaction_mode` | string | `background` | yes | `background` overlaps an agent's compactor with its next request. `blocking` waits for compaction and considers its patch before that agent continues; other agents remain concurrent. Useful for endpoints whose independent request slots cannot share an active prefix. Restart to apply |
| `attached_images` | int | `1` (0) | yes | The most images one request carries: the newest of the current run. Older images, and every image of an earlier run, are replaced in the model's history by a description of each (docs/CACHE-DESIGN.md, Images); `-1` attaches none, for a model that cannot see. At most 20 |
| `describe_images` | bool | `true` | yes | `false` replaces a retired image by a short placeholder instead of a description written by a model (the `vision` role's, else the agent's), and so sends no request per image |
| `hot_max_tokens` | integer | `0` (900) | swarm | Cap on the always-fresh "hot" view a worker sees (the manager's is 2,200 and is not configurable) |
| `affinity_shards` | integer | `0` (one key) | swarm | Spread a large swarm over this many provider routing keys |

The swarm's warm gate is always on. It schedules requests using response signals and presumed prefix warmth;
it does not verify server cache writes. Reuse depends on server routing and cache placement, so independent slots
or replicas may still need cold prefills.

### `swarm`

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `max_workers` | integer | `0` (no ceiling) | yes | The ceiling on the workers of a session's swarm; the manager and the mailman are not counted. `--swarm N` asks for a manager and N workers and is refused when N is more than this (`swarm: 8 workers requested (and the manager) but swarm.max_workers caps a session at 4 workers`); a smaller request is honoured. It is how a user file keeps a stray `--swarm 50` from spending a budget. `0` sets no ceiling. The older key `max_agents` (and `SLEIPNIR_SWARM_MAX_AGENTS`), which counted the manager, is refused with the new key and its value, `max_agents` minus one |
| `requests_per_minute` | integer | `0` (500) | yes | Request budget of the whole swarm. Lower it if the endpoint answers 429 |
| `max_concurrent_requests` | integer | `0` (the team's workers + 4, at least 24) | yes | Requests in flight across the swarm |
| `model_concurrency` | object | `{}` | yes | Requests in flight to one model, by `provider/model` (`{"heimdallm/qwen/qwen3.8-27b": 4}`), for an endpoint that serves a model with less capacity than the swarm's cap. A 429 already pauses and slows only the model that answered it |
| `max_verifies` | integer | `0` (2) | yes | Verify commands the workers' gates run at once. The merge queue's own verification is not counted |
| `merge_batch` | integer | `0` (8) | yes | With `isolation = "worktree"`, how many waiting submissions the merge queue verifies together. A batch that fails is split and retried, so a bad submission never takes the others down; `1` verifies each on its own (`docs/SWARM-PROTOCOL.md`) |
| `isolation` | string | `none` | yes | `none` (all agents edit the one working tree, guarded by write leases; `shared` is the older spelling of the same thing) or `worktree`: each writer works in a git worktree of its own and finished work is integrated through a verifying merge queue (`docs/SWARM-PROTOCOL.md`). `--isolation` overrides it. The trees live in the data directory (`<state>/worktrees`, `docs/STORAGE.md`), whatever the configuration says |
| `auto_docs` | boolean | `true` | yes | The team's docs worker keeps README, `docs/` and `AGENTS.md` current without being asked: after accepted tasks and agreements the harness gives it a `docs: catch up` task with the changes, the first once an implementation task is accepted (`docs/SWARM-PROTOCOL.md`). It applies to a team with a docs slot; `--auto-docs=false` makes docs a role the manager assigns |
| `pool_max` | integer | `0` (4) | yes | The most members of one role that plan and work one parent task together. A role with more slots forms the pool of its next parent from the others at once, even while the first pool is still agreeing on its plan (`docs/SWARM-PROTOCOL.md`). A negative value sets no cap: every free member of the role joins |
| `push_progress` | boolean | `false` | yes | Off by default, because it publishes the work to everyone who can read the remote: the branch name comes from the goal, the commits carry task titles and reports, and the first one holds the uncommitted files the team started from. With `isolation = "worktree"`, push the integration branch to the checkout's push remote (else `origin`) as `sleipnir/<topic>-<session suffix>` (a slug of the goal's objective, else of the first merged commit's subject) after every merge, so verified work is off the machine before the run ends (`docs/SWARM-PROTOCOL.md`). It never writes any other branch; without a push remote it does nothing |
| `mailman` | boolean | `false` | yes | Route worker mail through a mailman agent that digests bursts (`docs/SWARM-PROTOCOL.md`); `--mailman` overrides it. It runs on the session's model unless `--role-model mailman=<model>` names one |
| `budget_usd` | number | `50` | swarm | Total spend cap for a swarm run, retired agents included; when spent, workers stop and no request is admitted. On by default, because a swarm can spend many times what one agent does; `0` (in your own file or `SLEIPNIR_SWARM_BUDGET_USD`) removes it. A project file cannot set it unless trusted (section 4). `--budget-usd` overrides it for one run and is the way to cap a single agent. The run's header line shows the cap, and the message when it is reached says how to raise it. `sleipnir web` does not apply the built-in cap to the sessions started in its page (the New session dialog starts at `off`), only a budget that `--budget-usd` or this key sets |

Writer admission scales with the requested team's worker slots. Shared-workspace
writers are also constrained by task scopes and leases; isolated worktrees have
separate admission rules. See [Team protocol](SWARM-PROTOCOL.md#6-spawning-and-reuse).

### `tools`

The `bash` tool runs commands in the session's detected shell: `bash` or `sh`
on POSIX systems, and `pwsh`, `powershell`, or `cmd` on Windows, in that order
of availability. Every agent receives the operating system and selected shell
in stable shared runtime context. Commands are executed directly in that shell;
its syntax and available utilities apply. Shell selection does not change the
tool list or permission rules.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `max_output_chars` | integer | `24000` | yes | Model-visible tool output is cut to this many characters (head and tail kept); the full text stays behind a `recall` handle |
| `default_timeout_sec` | integer | `120` | yes | Timeout of a shell command that names none. May not exceed `max_timeout_sec` |
| `max_timeout_sec` | integer | `600` | yes | The longest timeout a shell command may ask for. A command's `timeout` is in seconds; one of 10000 or more is read as milliseconds, and the result says so |
| `web_allow_private` | boolean | `false` | yes | Turns the private-address guard of `web_fetch` off: loopback, private, link-local and cloud-metadata addresses become reachable |
| `web_allow_hosts` | list of strings | `[]` | yes | Hosts `web_fetch` may reach even though the guard would block them: a name (`docs.internal`), an IP, `host:port`, `[::1]:8080`, or `*.corp.example` (subdomains only, not the apex) |
| `builtin_skills` | boolean | `true` | at start | Offers the skills that ship with Sleipnir to the `skill` tool; see [Skills](EXTENDING.md#2-skills). Older name of the `builtin-skills` plugin ([Plugins](PLUGINS.md)) |

`web_allow_hosts` is an exemption from the private-network guard, not a list of the only hosts the agent may fetch:
public hosts are reachable, subject to permissions. Whether a fetch is allowed at all is decided by `permissions`:
in `default` mode `web_fetch` asks; `WebFetch(domain:example.com)` in `allow` lets it through (host and subdomains), and
an allow rule also lifts the ban that `plan` mode puts on network access. A rule judges the `url` the tool will fetch,
read the way the tool reads it: surrounding white space is trimmed, a URL without a scheme is fetched over https, and an
internationalised host is put in its ASCII (punycode) form. A URL the tool would refuse (a scheme other than http and
https, a user name in it, a host with no ASCII form) matches no allow rule and every domain or URL deny or ask rule. A URL
pattern matches the URL as given, as fetched, without the `/` of an empty path, and without its scheme, so a pattern
without a scheme (`docs.example/*`) matches every scheme. A redirect that leaves the site (another host, another port, or
from https down to http) is a request of its own: it is decided by the same rules, asks when none applies, and is refused
when nobody can be asked. A redirect that stays on the site (adding `www.`, an upgrade to https, another path) is not asked
about, but a deny rule that covers it refuses it.

### `resources`

A team of agents runs many commands at once, and the compilers, test runners and bundlers they call each size
themselves for a machine of their own: one worker per core and whatever memory they find. Eight agents building at once
ask for eight times the machine. `resources` keeps every agent's commands, and those of every other Sleipnir process
that uses the same state directory (`~/.sleipnir`, or `$SLEIPNIR_HOME`), inside one share of the computer, so the person
using it keeps a machine that answers:

- **Heavy commands take turns.** A foreground `bash` command that runs a build, a test suite, an install or a bundler
  (`go test`, `cargo build`, `npm ci`, `npm run build`, `npx vitest`, `pytest`, `make`, `./scripts/test.sh`, ... a
  lexical guess that errs towards light; a command that runs a program rather than builds one, such as `go run`,
  `cargo run`, `dotnet run` or `docker compose up`, is light, while `docker compose build` is heavy) and every verification run (`swarm` done checks and the integration queue)
  takes one of `heavy_slots` slots before it starts. The slots are files under `<state>/run/slots/` locked by the
  operating system: a slot whose holder died is free again at once. A command that waits says so live
  (`[sleipnir: waiting for a free slot: ...]`) and in its result (`[waited 42s before starting: ...]`), naming what holds
  the slots: an agent's command and how long it has run (its tool and verb when they are well-known ones, such as `go test`, and nothing else the command wrote), or another
  process; the wait is not part of its timeout. Background jobs (`run_in_background`) take no slot: they are servers more often than builds.
- **Commands are told how many workers to start.** `SLEIPNIR_JOBS`, `CARGO_BUILD_JOBS`, `CMAKE_BUILD_PARALLEL_LEVEL`,
  `GOMAXPROCS`, `GOFLAGS=-p=N`, `PYTEST_XDIST_AUTO_NUM_WORKERS`, `OMP_NUM_THREADS`, `OPENBLAS_NUM_THREADS`,
  `MKL_NUM_THREADS`, `RAYON_NUM_THREADS`, `VITEST_MAX_THREADS`, `VITEST_MAX_FORKS`, `UV_CONCURRENT_BUILDS` and
  `BUNDLE_JOBS` are set to `cpus / heavy_slots` unless the environment sets them already. `MAKEFLAGS` is left alone (a
  `-j` there would run a serial Makefile in parallel); the runtime context asks agents to pass `$SLEIPNIR_JOBS` to tools
  that only take a flag (`make -j`, `ninja -j`, `playwright --workers`, `jest --maxWorkers`).
- **Commands run at low priority.** Nice 10 and the lowest best-effort I/O priority on Linux (inherited by everything
  the command starts, from its first instruction), nice 10 on other Unix systems, the below-normal priority class on
  Windows (verification runs on Windows keep the normal one).
- **Memory is guarded** (Linux, where `/proc/meminfo` and the cgroup's `memory.max` are read). A heavy command waits, at
  most two minutes, while free memory is below `memory_reserve_mb`. When free memory falls below half of it, the
  agents' command (or background job, or process a finished command left running) whose processes hold the most
  resident memory, at least 64 MiB, is stopped, one at a time with a pause of five seconds; its result says why
  (`[stopped by Sleipnir: the machine was running out of memory ...]`) and a job's status reads
  `killed (the machine was running out of memory)`.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `cpus` | integer | all but a quarter of the cores, at least two left free | at start | Cores the agents' commands may use together. The cores are those the harness may run on, within its cgroup's CPU limit |
| `heavy_slots` | integer | `cpus / 4`, at least 1 | at start | Builds, test runs, installs and verification runs at once on the machine |
| `memory_reserve_mb` | integer | 15% of the memory, between 1024 and 8192, at most half of it | at start | Memory kept free for the rest of the machine (MiB) |
| `priority` | `"low"` or `"normal"` | `"low"` | at start | Scheduling and I/O priority of the agents' commands |
| `unlimited` | boolean | `false` | at start | Turns every limit above off |

On a 24-core machine with 32 GiB the defaults are 18 CPUs, 4 slots of 4 workers and 4.8 GiB kept free; on an 8-core
laptop, 6 CPUs and one slot of 6 workers. Only your user file sets `resources`: a project file's is dropped, trusted or
not, and `SLEIPNIR_RESOURCES_CPUS` and the like work as for every section. A command run inside a container sandbox
(`--sandbox`) takes its slot and its worker counts, but its priority is the container's.

### `storage`

The housekeeping of the data directory (`$SLEIPNIR_HOME`, else `~/.sleipnir`; `docs/STORAGE.md`). `sleipnir web` reclaims room
by itself at most once a day, and never deletes a session or its history. It removes the worktrees of a session that no process holds
and that has been stopped for `worktree_idle`, when they hold nothing of their own (a tree with uncommitted changes or a branch with
unmerged commits is kept; a resumed session makes the others again); it empties the scratch directories of sessions nobody has
written to for a day; and it releases the worktrees of sessions that were deleted. `sleipnir storage` shows the room each area
takes, and `sleipnir storage clean` does the same on demand, whatever `clean` says; only `storage clean --sessions` deletes sessions.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `clean` | `"auto"` or `"off"` | `"auto"` | at the next check (hourly) | Whether `sleipnir web` reclaims room by itself |
| `worktree_idle` | string | `"3d"` | at the next check | How long a session must have been stopped before its team's empty worktrees are removed: `3d`, `36h`, `2w`; at least an hour |

Only your user file sets `storage`: a project file's is dropped, trusted or not. `SLEIPNIR_STORAGE_CLEAN=off` and the like work
as for every section.

### Recording and training data

There is no section for them. Every session writes its event log and blobs to `<state>/sessions/<id>/` (`events.jsonl`,
`blobs/`, `checkpoints/`; `<state>` is `$SLEIPNIR_HOME`, else `~/.sleipnir`, and `run --session-dir DIR` puts one run
elsewhere), and the RL pipeline (`sleipnir rl ...`, `docs/TRAINING-DATA.md`) reads those. Redaction is a flag of
`sleipnir rl export` (`--no-redact`, `--redact-salt`), and token capture is the `--capture` flag plus the provider
option `capture_tokens` (section 7). Keys that earlier drafts listed here (`ui`, `training`, `models.compactor`,
`cache.prewarm`, `cache.keepalive`) never did anything and are gone: a file that still has them gets an "unknown key"
warning.

### `hooks` and `mcp`

`hooks` is an object of events, each a list of matcher groups; the format, events and examples are in
`docs/EXTENDING.md`. Hooks from a project file run only with `--trust-project`. `mcp` is an object of named tool
servers (`docs/MCP.md`): entries in your own file are trusted, a project's arrive only with `--trust-project` and each
one still needs your approval (`sleipnir mcp approve`); the key is on the gated list of section 4.

### `plugins`

| Key | Type | Default | Applies | Meaning |
|---|---|---|---|---|
| `profile` | string | `standard` | at start | the starting set: `standard`, `minimal`, `team` or `headless` |
| `enabled` | object of booleans | `{}` | at start | a plugin id to on or off, over the profile; `true` from a project file needs `--trust-project` |
| `settings` | object of objects | `{}` | at start | a plugin id to its settings, as its schema declares them |

Plugins, their layers and the older keys that are layers of them are in `docs/PLUGINS.md`.

## 7. Provider options

`providers.<name>.options` passes dialect-specific switches to the adapter. Booleans must be JSON `true`/`false`,
strings must be strings, and numbers must be numbers; a value of the wrong kind, a negative number of seconds, or a
string the adapter does not take (`system_role`, `max_tokens_field`, `auth_style` and `thinking_display` have a fixed
set) is an error with file, line and column. A name the provider's dialect does not read is a warning that says what it
looks like (`unknown option "session_headr" for the openai-chat dialect; it is ignored (did you mean
"session_header"?)`) or which dialect it belongs to. A test keeps this list and the code that reads the options
together. If a setting seems to have no effect, look at the request itself (`sleipnir inspect <session dir>`) before
suspecting the endpoint.

### Options of `openai-chat`

| Option | Type | Default | Effect |
|---|---|---|---|
| `session_header` | bool | `false` | Send the session's routing key as an `X-Session-Id` header, so a gateway keeps a conversation on the engine that holds its cache |
| `session_header_name` | string | none | Send the routing key under this header instead of `X-Session-Id`, for an endpoint that routes and caches a conversation by a header of its own (OpenCode Go: `x-opencode-session`). Implies `session_header` |
| `cache_key_body` | bool | `false` | Send the same key as `prompt_cache_key` in the body (OpenAI, Heimdallm) |
| `system_role` | string | `system` | Role name of the system message; `developer` for OpenAI reasoning models |
| `max_tokens_field` | string | `max_tokens` | `max_tokens` or `max_completion_tokens`, the request member that carries the output limit (32000 for a model whose known window is 128k tokens or more, 16000 otherwise, or the model's maximum if smaller; each team member, the fallback model and a compactor model of its own by their own model). After a response is cut off at it, that agent's requests ask for the model's reported maximum, up to 64000 tokens and a quarter of its window |
| `reasoning_effort_field` | string | `reasoning_effort` | Any non-empty value lets the selected effort through as `reasoning_effort`; an explicit empty string disables it. No effort is sent until one is selected with `/effort`. The harness maps it to the closest level the model supports |
| `cache_control_parts` | bool | `false` | Add `cache_control` markers to content parts at breakpoints, for gateways that front Anthropic models |
| `extra_body` | object | none | Members merged into the top level of every request body. They replace members of the same name, so do not use it to change `model` or `messages` |
| `model_extra_body` | object | none | Per model id (the reference without the provider: `minimaxai/minimax-m3`), members put over `extra_body` in that model's requests only: a routing preference for one model of a gateway, while its other models keep the provider-wide members. Each value must be an object |
| `capture_tokens` | bool | `false` | Declares that the server can return prompt and completion token ids and logprobs (a self-hosted vLLM or SGLang policy server). It does not switch capture on: the request members `logprobs: true` and `return_token_ids: true` are sent only when `--capture` is given (`run`, `doctor`, `rl rollout`, `rl eval`) |
| `context_window` | int | model-dependent | The context window, in tokens, that the server really gives the model, for every model of the provider. It wins over the window the provider's catalogue reports. A model of a keyless server on this machine costs nothing and takes the window the server says it serves it with (vLLM's catalogue, llama.cpp's `/props`, the instance LM Studio has loaded, Ollama's `num_ctx` or its running model); where the server does not say (an Ollama model with no `num_ctx` that is not running, an LM Studio model not loaded), it is assumed to have **8192** tokens. Say the real window here when the server does not (`"providers": {"ollama": {"options": {"context_window": 32768}}}`, after raising `num_ctx` in Ollama itself, which cuts a longer prompt off without a word). Compaction keeps the prompt inside it |

Every dialect also takes the timeouts below. A silent server is cut off, so no request holds an agent for ever.

| Option | Type | Default | Effect |
|---|---|---|---|
| `first_byte_timeout_sec` | number | `120` (the idle value when only that is set) | How long a request may wait for the first byte of the response body. Headers alone do not count. A request that gets no response twice is not retried again |
| `stream_idle_timeout_sec` | number | `60` | The longest silence inside a stream. Keep-alive comments and pings count as activity |
| `stream_timeout_sec` | number | `1800` | The whole of one streamed response. Raise it for a slow self-hosted model that writes very long answers |
| `request_timeout_sec` | number | `600` | A call that is not streamed (at most a day) |

### Options of `anthropic`

| Option | Type | Default | Effect |
|---|---|---|---|
| `auth_style` | string | `x-api-key` | `x-api-key` or `bearer` (`Authorization: Bearer`) |
| `version` | string | `2023-06-01` | The `anthropic-version` header |
| `betas` | list of strings | none | `anthropic-beta` values sent on every request, in addition to the ones the adapter adds itself |
| `cache_control` | bool | `true` | `false` when the gateway drops cache markers: no breakpoints are planned or sent |
| `max_breakpoints` | integer | `4` | Cap on `cache_control` markers per request |
| `no_turn_scoped_system` | bool | `false` | The gateway has no system messages in the middle of a conversation; such text is folded into a user message instead |
| `no_thinking_replay` | bool | `false` | The gateway cannot take thinking blocks back; they are dropped from history instead of replayed |
| `no_zero_max_tokens` | bool | `false` | The gateway rejects `max_tokens: 0`; cache warm-ups use `1` |
| `session_header_name` | string | none | Header that carries the routing key (for example `X-Session-Id`); Anthropic itself ignores it |
| `default_max_tokens` | integer | `8192` | Used only when a request carries no `max_tokens`. The harness always sets one (32000 or 16000 by the model's window, or the model's maximum if smaller), so this rarely matters |
| `thinking_display` | string | none | Value of `thinking.display`, sent only when a request carries a `thinking` object. Replay binding can require such an object after compaction |
| `thinking_budget` | integer | `8192` | `budget_tokens` when thinking is requested on a model that uses a token budget instead of adaptive thinking. Clamped below the request's output limit; thinking is omitted when the limit cannot fit the minimum budget |
| `extra_body` | object | none | Members merged into the request body. Naming a member the adapter owns (`model`, `max_tokens`, `stream`, `thinking`, `output_config`, `temperature`, `stop_sequences`, `metadata`, `tool_choice`, `tools`, `system`, `messages`) is an error |
| `model_extra_body` | object | none | Per model id, members put over `extra_body` in that model's requests only, with the same restriction on the adapter's own members |

`capture_tokens` on an `anthropic` provider is refused at startup: the Messages API returns no token ids or logprobs,
and RL data capture needs a chat-completions server.

### Options of `openai-responses`

| Option | Type | Default | Effect |
|---|---|---|---|
| `reasoning_summary` | string | none | `auto`, `concise` or `detailed`: ask for the readable summary of the model's reasoning (some models need the organisation verified) |

The Responses dialect also takes `extra_body`, `model_extra_body`, `context_window` and the timeouts, as `openai-chat`
does. `capture_tokens` is refused at startup, as on an `anthropic` provider: the Responses API returns no token ids.

## 8. Permissions in detail

The engine decides every tool call before it runs. A request is settled by the first of these that applies:

1. **Hard denies**: built-in protections, and your `deny` rules. They beat everything, `bypass` included.
2. Your `ask` rules: the answer is a question, whatever `allow` or the mode says.
3. High-risk shell commands (`sudo`, `rm -rf` of the workspace or home, `dd` to devices, force-pushes to shared
   branches, `git reset --hard` on a shared branch, `shutdown`, ...): ask, and plan mode refuses. A blanket `Bash` or
   `Bash(*)` allow does not lift this; an exact rule, or one that names the risky flag, does.
4. Your `allow` rules.
5. The mode's defaults.

A file whose name is only known when the command runs (`cat "$F"`) cannot be matched against a `deny` rule. When one may
cover it (any `Read` rule for a read, any `Edit` rule for a write), the name is refused in every mode but `yolo`, in place
of what steps 4 and 5 would decide; see `docs/SECURITY.md`.

### Modes

| Mode | Behaviour |
|---|---|
| `default` | Reads inside the workspace and read-only shell commands are allowed; everything else asks. A read-only git command asks too in a repository whose own configuration names a program git would run (`core.fsmonitor`, a filter, a diff driver, a gpg program, or an include) |
| `accept-edits` | Also writes inside the workspace (file tools, redirections, `mkdir`, `touch`, `cp`, `mv`, `rm`, `rmdir`, `tee` on workspace paths) and the commands that build, check and test a project, a Python virtual environment of the workspace included (`go test`, `npm test`, `cargo build`, `pytest`, `make test`, `.venv/bin/pip install`… the `--allow tests` list), and reads of public websites with `web_fetch` and `web_search` (a host on this machine, the local network or a cloud metadata service still asks; the host is judged without DNS, see SECURITY.md); `ask` and `deny` rules still win |
| `plan` | Read-only. Writes, network access and commands that are not provably read-only are refused with a message that says to present a plan, except a write to the session's scratch directory (`$TMPDIR`), which is outside the project. An `allow` rule still carves an exception (say `Edit(docs/plan.md)`) |
| `bypass` | Full control, and it never asks: what would have been a question is refused with the reason it was flagged and a request to do it a safer way. That is the very dangerous (the high-risk class: `sudo`, a recursive delete of the workspace, home or `/`, or of a path only known when the command runs such as `rm -rf "$DIR"`, a forced push to a shared branch, disk tools, shutdown, and persistence: a write to a shell startup file, a user service or login item, `~/.local/bin`, `~/.gitconfig` or a package index configuration, a cron or `at` job, `systemctl enable`, a global git setting that runs a program, a command that prints a stored credential such as `gh auth token`; see SECURITY.md) and the paths an `ask` rule names (the built-in ones guard `.sleipnir/`, `.claude/`, `.agents/skills/` and git hooks, whose contents steer later sessions). Hard denies, `deny` rules and guarded paths without an `allow` rule refuse as always. A file whose name is only known when the command runs is allowed, or refused when a `deny` rule may cover it; it never asks (`cat "$F"`; see SECURITY.md) |
| `yolo` | Never asks anything, for runs with nobody there: what `bypass` allows, and the high-risk class too. Hard denies, `deny` rules and guarded paths still refuse, and so does a rule that would have asked (an `ask` rule): refusing is not a question. For sandboxes. `--continue` never brings `bypass` or `yolo` back |

Switch a running chat with `/mode <m>` or `/plan`. `/plan <prompt>` also submits
the prompt for read-only planning; bare `/plan` only changes the mode. Switch to
`/mode accept-edits` and send an implementation request when the plan is ready.

**When no human is available** (`run`/`swarm` with stdin not a terminal, or any unattended run) a question cannot be
asked. In the default mode with no `--mode` and no `--allow` rule (`permissions.mode: "default"`, as `init` writes it, does not
count as a choice) such a run uses `bypass`, and its first line (or, with `--json`, its first `notice`) says so: nothing waits for an answer, and the
built-in protections, `deny` rules and guarded paths hold as always. In a mode that was chosen, a question is refused
with `approval required: <why>` and a message explaining that approval is unavailable.
A run that was refused something says so at its end, with the commands and the edits and what would let them through (`--mode accept-edits` for edits, a rule for a command). Give the
run what it needs with `--allow` (repeatable, for this run only: `--allow 'Bash(go test:*)'`, or `--allow tests` for the build and
test commands of most projects), `permissions.allow` in the configuration, or `--mode`. `tests` stands for `go test|build|vet|fmt`,
`gofmt`, `cargo test|build|check|clippy|fmt`, `npm test` and `npm run test|build|lint|format`, `pnpm test`, `yarn test`, `node --test`,
`node --check`, `pytest`, `python -m pytest|unittest`, `mvn test`, `gradle test`, `dotnet test|build`, `make test|check|build|lint|fmt|vet`,
`ctest`; `python -m py_compile|compileall`, `ruff check`, `ruff format --check|--diff`, `mypy`, `pyright`, `tsc --noEmit` and `eslint` on
files of the workspace (`Bash(...:workspace)`, below), without the options that make them rewrite, write files of their own or
install (`--fix`, `mypy --install-types`, `pyright --createstub`, `tsc --build`, a report file: `eslint -o`, `ruff check
--output-file`, `mypy --junit-xml` and its other reports, `tsc --incremental`), and `py_compile` and `compileall` only when they name their files (given none,
`compileall` compiles every directory of `sys.path`; `-` and `-i` read a list the engine cannot see); a Python virtual environment of the workspace (`Bash(python:venv)`, below:
creating it, installing into it from the package index, running the tests with it); and `curl` or `wget` to this machine only
(`Bash(curl:loopback)`, `Bash(wget:loopback)`, below). They run the project's own code, as running its tests is meant to. The one install
they allow is into a virtual environment of the workspace; no other package install or download, and no interpreter given a program of its
own.

In a terminal (`run`, and the line chat) the question lists its answers with the numbers that the chat's dialog and the web page give them:
`1` yes; `2` yes, and don't ask again for the rest of the session, which adds the exact command or, for the runner commands of
`docs/SECURITY.md` (`go test`, `npm run`, `make`...), its prefix (it is not written to any file); `3` yes, and allow the builds and tests of
the `tests` set for the session, offered for a command of that set; and no, last (`3`, or `4` after the builds and tests). Answer `2` is
offered only when the rule it adds would let the same request through: not for a question an `ask` rule puts, a command with a variable in
it (the rule would allow whatever the variable holds), a program that reads its code from its standard input (`python3 - <<'PY'`), a path
only known when the command runs, or a role whose stricter mode leaves out the session's rules. The line prompter also takes the letters
`y`, `a`, `t` and `n`; any other text is a no, with that text as what to do instead. The chat program asks with a box of the same answers,
chosen by their numbers (`esc` and Ctrl-D refuse too).

### Rules

A rule is `Tool` or `Tool(pattern)` in `allow`, `ask` or `deny`.

| Rule | Matches |
|---|---|
| `Bash(go test:*)` | a shell command whose words start with `go test` (`:*` or a trailing ` *` allows any further arguments), except with an option that makes a build or test runner run a program of the caller's choosing: `go -exec`, `-toolexec`, `-vettool`, `-ldflags` naming `-extld` or `-extar`; `cargo --config`, `-Z`; `npm`, `pnpm`, `yarn --script-shell`, `--node-options`, `--userconfig`, `--globalconfig` (a configuration file, `/dev/stdin` included, sets the first two too); `node --require`, `-r`, `--import`, `--loader`, `--experimental-loader`, `--env-file`, `--test-reporter` other than a built-in reporter; `make SHELL=`, `.SHELLFLAGS=`, `MAKESHELL=` (with any of make's assignment operators, `:=`, `?=`, `+=`, …), `-f`, `--file`, `--makefile`, `--eval`, `-E`; `gradle -I`, `--init-script` (a one-letter option counts with its value attached too, `-fother.mk`, and make's in a cluster, `-sf other.mk`). Such a command is judged as if the rule did not exist, and is not said to be allowed by the tests preset |
| `Bash(make lint)` | exactly `make lint` (`make lint extra` is not covered) |
| `Bash(curl:loopback)` | an HTTP request of `curl` (or `wget`, as `Bash(wget:loopback)`) to this machine only: every URL's host is `127.0.0.1`, `localhost` or `[::1]`, output goes to standard output or `/dev/null`, no option reads a file (`-d @f`, `-T`, `-K`), and no redirect is followed (`curl -L` is not covered; `wget` needs `--max-redirect=0` and `-O -`). It is the smoke test of a server the project's build started |
| `Bash(python:venv)` | a Python virtual environment of the workspace: creating one (`python -m venv DIR`, `virtualenv DIR`, `uv venv [DIR]`) in a directory of the workspace that is not a workspace root, installing into one with its own pip from the package index (`DIR/bin/pip install`, `DIR/bin/python -m pip install`, `uv pip install --python DIR/bin/python`), and running the tests with one (`DIR/bin/python -m pytest\|unittest\|py_compile\|compileall`, `DIR/bin/pytest`). The environment must have a `pyvenv.cfg`, keep its entries and its `site-packages` inside itself, and have scripts that run its own python, a link to an installed interpreter (not a wrapper, a copy or a program of the workspace); an install takes requirement names with versions, `-r`/`-c` files and `-e`/local paths of the workspace, `-U`, `-q`, `--pre`, `--no-input`, `--no-cache-dir` and `--disable-pip-version-check`, and nothing that changes where packages come from or go (an index, `--find-links`, `--trusted-host`, `--target`, `--prefix`, `--user`, a URL or a repository). See `docs/SECURITY.md` |
| `Bash(python:venv-tests)` | of what `Bash(python:venv)` covers, only running the tests and checks with an environment of the workspace (`DIR/bin/python -m pytest\|unittest\|py_compile\|compileall`, `DIR/bin/pytest`), under the same conditions on the environment and the files the run names; never creating one or installing into one. The read-only roles hold it |
| `Bash(mypy:workspace)` | the prefix with any arguments (as `Bash(mypy:*)`), when every file the command names, operands and option values alike, resolves inside the workspace |
| `Bash` or `Bash(*)` | every shell command |
| `Read(./.env)`, `Read(~/.ssh/**)` | reads of those paths **by any tool**, the shell included (`cat .env` counts) |
| `Edit(docs/**)` | writes to matching paths, by the edit tools or by shell redirections |
| `Read`, `Edit` | every read, every write |
| `WebFetch(domain:example.com)` | requests to that host and its subdomains (`domain:*.example.com`: subdomains only) |
| `WebFetch(https://api.example.com/*)` | requests whose URL matches the wildcard |

Tool names are case-insensitive and ignore `_` and `-` (`WebFetch` is `web_fetch`). `Read(...)` and `Edit(...)` are
about access, not about which tool did it: they apply to the file tools and to the paths a shell command reads or
writes. `WebFetch` matches `web_fetch` and `WebSearch` matches `web_search`. Any other name (`skill`, `recall`, ...)
matches a tool by name.

Path patterns are gitignore-like: `**` spans directories, `~` is your home, `./x` and `x/y` are relative to the
workspace, an absolute path is itself, and a pattern without a slash matches at any depth (for `deny` and `ask`
anywhere on disk, for `allow` inside the workspace). A pattern covers the directory it names and everything below it.
Paths are compared after symlinks are followed, and an `allow` rule only ever matches the resolved path.

`Bash` rules match the parsed command. Every simple command in a line is judged, including those inside `$(...)`,
backticks, `eval` and `sh -c` strings, and a line is allowed only if every part is. An `allow` rule sees the command as
written (`./git` is not `git`); `deny` and `ask` rules also see through `sudo`, `env`, `nohup`, absolute paths and
quoting. Commands the engine cannot analyse (variable-built names, unterminated quotes, `curl | sh`, ...) are never
auto-allowed; only `bypass` and `yolo` let them pass.

### Built-in protections

Refused whatever the mode or your rules: any access to `~/.ssh` private keys (and writes to anything in `~/.ssh`),
`~/.aws`, `~/.gnupg`, `~/.config/gcloud`, `/proc/*/environ`, `/etc/shadow`; writes to `.git/**` (change repositories
with `git` commands, which are judged as commands); writes to `/etc`, `/usr`, `/bin` and other system directories;
recursive delete, chmod or archive of a directory that contains any of those (`rm -rf ~`, `rm -rf /`).

Denied unless an `allow` rule names the path (a blanket `Read` does not count): `.env` and `.env.*` files (except the
conventional templates `.env.example`, `.env.sample`, `.env.template`, `.env.dist`, `.env.tpl` and `.env.defaults`, which
hold placeholders; `.env.example.local` is not a template), `~/.ssh` public keys, `known_hosts` and `config` for reads, and token files such as `~/.npmrc` and
`~/.git-credentials`.

Writes into the directories that hold hooks, skills, commands, agent definitions and project configuration always
ask, in every mode: `docs/EXTENDING.md`.

### What a decision looks like

A refusal reaches the model as a tool error naming the cause. These are real messages from a run with `allow:
["Bash(go test:*)", "Edit(docs/**)"]`, `ask: ["Bash(git push:*)"]` and `deny: ["Bash(curl:*)", "Edit(./secrets/**)"]`,
unattended, in `default` mode:

```text
bash  ./bin/app --port 8080 -> permission denied: approval required: default mode: ./bin/app --port 8080: runs the program ./bin/app; it asks before running a program that is not read-only
bash  make lint extra   -> permission denied: approval required: default mode: make lint extra: builds, checks or tests the project; accept-edits mode or the tests preset (--allow tests) allows it
bash  curl https://...  -> permission denied: denied by rule Bash(curl:*)
bash  git push origin   -> permission denied: approval required: rule Bash(git push:*) requires approval; an answer to it is not remembered
write secrets/x.txt     -> permission denied (write secrets/x.txt): denied by rule Edit(./secrets/**)
read  .env              -> permission denied (read .env): built-in protection: ... is an .env file and may hold secrets
bash  cat ~/.ssh/id_rsa -> permission denied: built-in protection: ~/.ssh holds credentials: ~/.ssh/id_rsa is protected
bash  sudo ls           -> permission denied: approval required: high risk: it runs with elevated privileges (sudo/doas/su)
write docs/a.md         -> Created docs/a.md (1 line, 6 bytes)
```

### Role profiles

`permissions.roles.<role>` overlays a stricter posture on one role. The role's requests are judged under the session
and under its profile and the **more severe** answer stands: a profile can add denials and questions or pick a
stricter mode, never grant what the session would not. A role that takes a stricter mode than the session is judged
from scratch under it: the session's `allow` rules do not carve exceptions out of the role's mode, only the role's own
`allow` rules do.

Role names: `worker` is the role of a single agent (`chat`/`run` without `--swarm`); a swarm adds `manager`, `architect`,
`scout`, `backend`, `frontend`, `devops`, `tester`, `docs`, `reviewer`, plus roles defined in `.sleipnir/agents/`
The legacy `fullstack` role is unavailable. `architect`, `reviewer` and `scout` are
read-only in the engine (plan mode, with `go test`, `go vet`, `pytest`, `python -m pytest`, `python -m unittest`,
`node --test`, `npm test`, `npm run test` with arguments, `cargo test`, `cargo check`, `make test` and the tests and checks run with a
virtual environment of the workspace (`Bash(python:venv-tests)`) allowed so they can verify what they review; a refusal tells
them so). Their
profile also denies the job tools `bash_output` and `bash_kill` by name: background jobs are session-wide, and a
reviewer could otherwise read another agent's job output. Read-only roles may also fetch and search the web, as far as
the session's mode and rules allow. In a `bypass` or `yolo` session they read files outside the workspace as the session
does (a toolchain's source, a module cache), without a question; the built-in protections and the deny and ask rules
still apply, and in any other mode such a read asks. The manager uses the session's mode and rules, like a solo agent; it has no implicit
read-only profile. Explicit role restrictions still apply. It can handle small edits,
commits, pushes and PR operations directly. Isolated managers receive their own writable
tree, and the harness verifies and integrates their edits.

GitHub automation is selected independently for each objective: `--auto-fix` repairs
CI and review findings, and `--auto-merge` requests a protected merge after checks and
reviews settle. The browser composer has the same two checkboxes. `/delivery fix`,
`merge`, `both` or `off` selects the next objective; `/delivery resume` restores a
paused checkpoint for the next message. See [GitHub delivery](GITHUB-DELIVERY.md).

```jsonc
"permissions": {
  "mode": "accept-edits",
  "roles": {
    "worker":   { "deny": ["Bash(go build:*)"], "ask": ["Edit(docs/**)"] },
    "reviewer": { "deny": ["WebFetch"] }
  }
}
```

A refusal by a role says so: `permission denied: role worker: denied by rule Bash(go build:*)`. Every agent still
sends the same tool list; a role is restricted at run time, never by hiding tools.

## 9. Examples

All four validate with `sleipnir config`. None contains a key: the key stays in the environment.

### (a) An OpenAI-style marketplace (Heimdallm)

Heimdallm's web site and documentation are at `https://staging.heimdallm.com`; its API is served from
`https://api-staging.heimdallm.com/api/v1` (the site host answers 404 for `/api/v1`, so use the `api-` host as the
base URL). Chat completions are at `<base>/chat/completions`, and the catalogue at `<base>/models` is public
(`sleipnir models` works without a key). This block reproduces the built-in `heimdallm` provider: with
`HEIMDALLM_API_KEY` exported you can leave `providers` out entirely and keep only what you want to change.

The provider was formerly named `heimdall`. The former names are still accepted: a `heimdall/<model>` reference,
`--provider heimdall` and a `providers.heimdall` entry all mean `heimdallm` (an entry under `heimdallm` wins over one
under `heimdall`), and a key set or stored as `HEIMDALL_API_KEY` is used when `HEIMDALLM_API_KEY` has no value. The base
URL override is read from `HEIMDALLM_BASE_URL` only.

```jsonc
// ~/.sleipnir/config.json
{
  "providers": {
    "heimdallm": {
      "dialect": "openai-chat",
      "base_url": "https://api-staging.heimdallm.com/api/v1",
      "api_key_env": "HEIMDALLM_API_KEY",
      "headers": { "X-Title": "Sleipnir" },
      "options": {
        "session_header": true,  // send the routing key as X-Session-Id
        "cache_key_body": true,  // and as prompt_cache_key in the request body
        // one model routed to one upstream; the provider's other models keep the default routing
        "model_extra_body": {
          "minimaxai/minimax-m3": { "provider": { "only": ["impcc"], "allow_fallbacks": false } }
        }
      }
    }
  },
  "models": { "default": "heimdallm/deepseek/deepseek-v4.1-flash" },
  "permissions": {
    "mode": "default",
    "allow": ["Bash(go test:*)", "Bash(make lint)"],
    "deny": ["Read(./.env)", "Read(./secrets/**)"]
  },
  "swarm": { "requests_per_minute": 400, "budget_usd": 5 }
}
```

```sh
export HEIMDALLM_API_KEY=...           # create a key in the web UI; never paste it into a file
sleipnir models | head                # catalogue and prices, no key needed
sleipnir doctor --model heimdallm/deepseek/deepseek-v4.1-flash --deep
sleipnir chat
```

### (b) Native Anthropic-style routes

Two cases use `"dialect": "anthropic"`: the Anthropic API itself, and a marketplace's Anthropic-style route.

The Anthropic API needs no options; the defaults (explicit cache breakpoints, `x-api-key`, version `2023-06-01`) are
its own. `base_url` is required.

```jsonc
// ~/.sleipnir/config.json: the Anthropic API itself
{
  "providers": {
    "anthropic": {
      "dialect": "anthropic",
      "base_url": "https://api.anthropic.com",
      "api_key_env": "ANTHROPIC_API_KEY"
    }
  },
  "models": { "default": "anthropic/claude-sonnet-5-5" }
}
```

A marketplace route is a different animal: it translates the Messages wire format to whatever engine serves the model,
and what it forwards decides which options you need. Heimdallm's route is `POST <base>/messages`, so the same `.../api/v1`
base URL works (the adapter appends `/messages` because the URL ends in `/v1`). Its published Messages documentation
(`https://staging.heimdallm.com/docs/api/messages`) says that `cache_control` and other Anthropic-specific block
hints are accepted but not forwarded, that no cache usage is reported, that `thinking` is accepted without effect, that
a system turn in the middle of a conversation is folded into the leading system text, that `max_tokens` must be a
positive integer, and that `X-Session-Id` is the way to keep a conversation on one engine. The options below follow
from that:

```jsonc
// ~/.sleipnir/config.json: a marketplace's Anthropic-style /messages route
{
  "providers": {
    "heimdallm-messages": {
      "dialect": "anthropic",
      "base_url": "https://api-staging.heimdallm.com/api/v1",  // requests go to <base_url>/messages
      "api_key_env": "HEIMDALLM_API_KEY",
      "options": {
        "cache_control": false,           // the route does not forward cache markers: plan none
        "no_turn_scoped_system": true,    // fold mid-conversation system text into user text
        "no_zero_max_tokens": true,       // warm-ups send max_tokens 1, not 0
        "session_header_name": "X-Session-Id"  // routing key for engine affinity
      }
    }
  },
  "models": { "default": "heimdallm-messages/deepseek/deepseek-v4.1-flash" }
}
```

Gateway support for cache markers, reasoning, and optional headers varies by route.
Measure the configured endpoint before relying on those features:

```sh
sleipnir doctor --model heimdallm-messages/deepseek/deepseek-v4.1-flash --deep
```

`doctor` works with any configured provider dialect. It runs a series of real requests and reports whether
streaming works, whether usage and exact cost are reported, whether tool calling round-trips, whether cached tokens are
shown and how many of nine repeated prefixes hit the cache (`yes`; `partly` when some did and some did not, which is
a result that can reflect routing, eviction, or request changes; or `NO`), the estimated token increment for token-prefix caches and the
smallest cached size (`--deep`), whether a parallel burst needs a warm-up (`--deep`), whether reasoning is exposed, and (`--capture`) whether
token ids come back. It includes warm-up requests in its totals and identifies missing cost data instead of treating it as free usage.
In JSON, `total_usd` sums reported costs; `cost_complete` is true only when every recorded request succeeds and supplies a cost.
Add `--json` for a machine-readable report, and `--no-affinity`
to send no routing key. Acting on it: if `prefix cache works` is `NO` on the Messages route but `yes` on the chat route
of the same marketplace, use the chat route (example (a)); choose based on measurements for the required model and workload (`docs/VALIDATION.md`).

### (c) A local vLLM or SGLang policy server for RL data capture

Rollouts need token ids and logprobs from the policy. A self-hosted OpenAI-compatible server (vLLM, SGLang) can return
them; hosted gateways cannot.

```jsonc
// ~/.sleipnir/config.json: a self-hosted vLLM or SGLang server as the policy to train
{
  "providers": {
    "local": {
      "dialect": "openai-chat",
      "base_url": "http://127.0.0.1:8000/v1",
      // "api_key_env": "LOCAL_LLM_KEY",   // only if the server checks a key
      "options": {
        "capture_tokens": true              // this server returns token ids and logprobs
        // "extra_body": { "top_k": 20 }    // any extra request member the server accepts
      }
    }
  },
  "models": { "default": "local/my-policy" }
}
```

Put this in the **user** file: `rl` commands never read provider settings from a project file. Alternatively skip the
provider entry and name the server on the command line: `--model my-policy --base-url http://127.0.0.1:8000/v1`.

```sh
sleipnir doctor --model local/my-policy --capture     # do token ids come back? logprobs? are they prefix-stable?
sleipnir rl rollout --tasks tasks/all.train.jsonl --model local/my-policy --group 8 --capture --out runs/r1
```

With `--capture` the request carries `logprobs: true` and `return_token_ids: true`. Without it, nothing extra is sent,
even though `capture_tokens` is set: the option only declares what the server can do. RL policies must speak
`openai-chat`; a provider with another dialect is refused (`docs/TRAINING-DATA.md`).

For illustration, this is the capture line of `doctor --capture` against the harness's own mock server (`sleipnir
mock`, which imitates vLLM's token ids); your server's answer is the one that counts:

```text
  token ids            yes (logprobs yes, prefix-stable for packing yes)
```

## 10. Troubleshooting

| Message | Cause |
|---|---|
| `no model configured: pass --model provider/model, set SLEIPNIR_MODEL, or write one into your config with ...` | no model given and `models.default` unset |
| `no provider configured: set HEIMDALLM_API_KEY (or OPENROUTER_API_KEY / OPENAI_API_KEY) or define one under "providers" ...` | a bare model id and no default provider (section 6), or no built-in key set |
| `provider "x" needs NAME to be set` | the provider's `api_key_env` variable is empty in this shell |
| `provider "x" has no base_url` | a configured provider without `base_url` |
| `not signed in with ChatGPT: run sleipnir login chatgpt` | a model of the `chatgpt` provider was asked for with no sign-in (or after `sleipnir logout chatgpt`) |
| `the ChatGPT sign-in has ended (...): run sleipnir login chatgpt` | the issuer refused to renew the sign-in (revoked, or unused for long): sign in again |
| `ignored security-sensitive settings from the project's config (...)` | the project file set gated keys; `--trust-project` applies them (section 4) |
| `unknown key "modles" (did you mean "models"?); it is kept but has no effect` | a misspelled key; nothing reads it |
| `bypass mode turns off permission prompts except for very dangerous commands; use it only where a mistake is cheap` | `permissions.mode` is `bypass` |
| `yolo mode never asks anything, dangerous commands included; use it only inside a sandbox` | `permissions.mode` is `yolo` |
| `provider: auth (http 401): Missing or invalid API key` | the key variable is empty, wrong or expired. `sleipnir doctor --model provider/model` shows the answer without starting a session |
| `429` from the endpoint | lower `swarm.requests_per_minute` |
| `server (http 503): ... retrying in 28s (attempt 9, waited 4m0s of 5m0s for the endpoint)` | the endpoint answered that it is down or overloaded (a status of 500 or more, or 429). Every failure gets six attempts; for this kind the agent goes on, a wait of at most half a minute between attempts, until five minutes have passed since the request first failed (`session.DefaultOutagePatience`), and then the run ends with the error. Ctrl-C stops the wait. A refusal of the request (400, 401, 403, 404) and a failure with no status (a misspelt URL, a refused connection) are not waited for, except in RL rollouts, whose endpoint is known to exist (`rl rollout --outage-patience`, docs/TRAINING-DATA.md) |

`sleipnir config` lists every warning once, with file, line and column, under "warnings:", and ends with
`configuration is valid, with N warning(s) listed above` (or plain `configuration is valid`). An error stops it and is
printed instead.
