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
  agents       ~/.sleipnir/config.json
  models       ~/.sleipnir/config.json
  permissions  ~/.sleipnir/config.json
  providers    ~/.sleipnir/config.json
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
  never warn. A file written for an earlier version that still has a `swarm` section loads with the warning
  `unknown key "swarm"; it is kept but has no effect`: the fixed team it configured no longer exists, and the delegation
  policy is the `agents` section (section 6).

Worked example. The user file sets nothing about delegation; the project file has `"agents": {"max_depth": 2}`; the
local file has `"agents": {"max_depth": 1}` and `"models": {"default": null}`; the shell exports
`SLEIPNIR_AGENTS_MAX_DEPTH=3`:

| Source | `agents.max_depth` |
|---|---|
| project file | 2 |
| + local file | 1 (and `models.default` from lower layers is removed) |
| + `SLEIPNIR_AGENTS_MAX_DEPTH=3` | 3 |

Flags are applied by the commands themselves, after the merge, and always win over every layer:

| Flag | Overrides | Commands |
|---|---|---|
| `--model M` | `models.default` (and `SLEIPNIR_MODEL`): the main agent's model, and every child's when `agents.models` names none | `chat`, `run`, `web`, `doctor`, `rl rollout`, `rl eval` |
| `--mode M` | `permissions.mode` (role profiles under `permissions.roles` still apply) | `chat`, `run`, `web` |
| `--git M` | `permissions.git`: `local`, `fork` or `github` (section 8) | `chat`, `run`, `schedule add` |
| `--budget-usd N` | the session's spend cap, child agents included: once it is spent, no request is admitted, no child starts or is sent more work, and an external agent's running turn is cancelled. It is checked before each request, so requests already under way (one per agent running at once) may take the spend past it. What is counted is what each response reports or its tokens' price: a request that fails or is cancelled before it reports counts nothing, and so does a stream that reports no usage. A resumed session keeps what it had spent. There is no cap by default. Zero, negative and NaN are not budgets: `0` is the same as leaving the flag out, and the others are refused | `chat`, `run`, `web` |
| `--agents-max N` | `agents.max_concurrent`: the most child agents running at once in the session (`0`: the configuration's, else 64) | `chat`, `run`, `web` |
| `--agents-depth N` | `agents.max_depth`: how deep delegation goes, the main agent being depth 0 (`0`: the configuration's, else 3) | `chat`, `run`, `web` |
| `--agent-model MODEL=WORK[,WORK...]` | `agents.models`, as a whole: repeatable, one model children may run on and the kinds of work it may do (`plan`, `code`, `test`, `review`, `research`, `docs`, `any`; `MODEL` alone is `any`), in order of preference. An external ACP agent is `acp:ID`, started as the public ACP registry describes it; one with a command of its own is named in the configuration | `chat`, `run`, `web`, `rl rollout`, `rl eval` |
| `--no-agents` | `agents.off`: the `agent` tool refuses every start | `chat`, `run`, `web`, `rl rollout`, `rl eval` |
| `--frontier` | `agents.frontier.enabled` for the session: the agents may ask an external frontier agent one question at a time ([Agent tree](AGENT-TREE.md), Frontier help) | `chat`, `run`, `web` |
| `--frontier-access A` | `agents.frontier.access`: `question` (the question alone) or `read` (it may read the asking agent's directory) | `chat`, `run`, `web` |
| `--frontier-calls N` | `agents.frontier.max_calls`: the questions the session may ask (`0`: the configuration's, else 5) | `chat`, `run`, `web` |
| `--frontier-guidance G` | `agents.frontier.guidance`: when to ask, a preset (`stuck`, `architect`, `critic`, `knowledge`) or your own words | `chat`, `run`, `web` |
| `--review MODE` | `agents.review`: the review an agent's changed code needs before it answers: `cross-family` (the default), `any` or `off` | `chat`, `run`, `web`, `rl rollout`, `rl eval` |
| `--role-model role=M` | `models.roles.<role>` for one service role (repeatable): `compactor`, `judge`, `fallback`, `embedder`, `reranker` or `vision`. Any other role is refused with the list, and a role given twice is refused; the models of child agents are `--agent-model` | `chat`, `run`, `web`, `rl rollout`, `rl eval` |
| `--compact-at N` | `cache.compact_at_percent`, for that session: 10 to 90; `0` is the same as leaving the flag out. A session restarted from the chat or the page keeps it | `chat`, `web` |
| `--no-web` | removes `web_fetch` and `web_search` | `run` |
| `--trust-project` | the trust gate of section 4 | `chat`, `run`, `web`, `config`, `doctor` |
| `--delegated` | another program chose the run's goal and `--resume`: a resume brings back no recorded allow rules and no wider mode. `sleipnir mcp serve` and `sleipnir acp serve` set it ([MCP](MCP.md), [ACP](ACP.md)) | `run` |

## 3. File format

Files are JSONC: JSON with `//` and `/* */` comments and trailing commas. A UTF-8 byte-order mark is skipped, an empty
file (or one with only comments) is an empty object, and a file is limited to 1 MiB and 64 levels of nesting. Strings
use double quotes. A number where an integer is expected must be an integer.

Every problem in every layer is reported in one run, with file, line, column and field path, for example:

```text
sleipnir: ~/.sleipnir/config.json:7:28: agents.max_depth: expected an integer, got a string
~/.sleipnir/config.json:3:26: providers.acme.dialect: unknown dialect "openai" (valid: anthropic, openai-chat, openai-responses)
~/.sleipnir/config.json:3:48: providers.acme.base_url: must be an absolute http(s) URL such as https://api.example.com/v1
~/.sleipnir/config.json:3:86: providers.acme.api_key_env: must be the NAME of an environment variable (letters, digits and underscores), not the key itself
~/.sleipnir/config.json:5:26: models.default: must look like "provider/model", got "gpt-5"
~/.sleipnir/config.json:6:28: permissions.mode: unknown permission mode "paranoid" (valid: default, accept-edits, plan, bypass, yolo)
~/.sleipnir/config.json:6:46: permissions.allow[0]: rule "Bash(git status": missing closing parenthesis
~/.sleipnir/config.json:8:30: agents.models.0: unknown work "build": want plan, code, test, review, research, docs or any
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
| `models.default`, `models.roles` | choose which of your providers sees the code, and what it costs |
| `permissions.mode` | `bypass` and `yolo` turn off the prompts |
| `permissions.git` | `fork` and `github` let agents publish |
| `permissions.allow` | pre-approves actions |
| `permissions.roles.<role>.mode`, `.allow` | the same, per role |
| `hooks` | runs commands |
| `mcp` | starts servers |
| `tools.web_allow_private`, `tools.web_allow_hosts` | reaches internal networks |
| `tools.browser_path` | runs a program |
| `agents.models` | chooses which models child agents spend on, and `acp:` entries start programs (their `command`) |
| `agents.max_concurrent`, `agents.max_total` | how many child agents spend at once and over a session |
| `agents.review` | turning the required review off weakens what you rely on |
| `plugins.enabled.<id>` | turning a plugin on; turning a built-in one off applies without trust, except `hooks`, which runs your own hooks, and turning off an installed external plugin needs trust too, since its hooks may be your guards |
| `plugins.profile` | a profile that turns the hooks off (`minimal`); `standard` and `headless` apply without trust |
| `plugins.settings.<id>` | a plugin's settings are written into the commands of its hooks and servers |

A project file that replaces a section holding one of these keys with `null` or another value that is not an object
(`"agents": null`, `"plugins": {"enabled": null}`) is ignored the same way: it would take your own setting with it.

Everything else in a project file applies without trust: `models` (which of the providers you have keys for, and which of
their models, get the session's prompts and spend: never a provider the project defines), `cache`, `agents.max_depth`, `agents.max_children`
and `agents.off` (they only narrow delegation), the tool limits, and `permissions.ask` and `permissions.deny` (a project can add to your lists, never remove from them). Providers are gated as a whole: an untrusted project contributes no provider entry at all, not even one without
a URL.

In a session (`chat`, `run`, `web`) an untrusted project's sensitive settings are dropped with a notice such as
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
type is an error that names the variable (`env:SLEIPNIR_AGENTS_MAX_DEPTH: agents.max_depth: expected an integer, got
"lots"`). Other `SLEIPNIR_*` variables are ignored. Providers, hooks and MCP servers can only be set in files.

| Variable | Setting |
|---|---|
| `SLEIPNIR_MODEL` | `models.default` |
| `SLEIPNIR_MODEL_<ROLE>` | `models.roles.<role>` (the role name is lower-cased: `SLEIPNIR_MODEL_COMPACTOR`) |
| `SLEIPNIR_PERMISSION_MODE` | `permissions.mode` |
| `SLEIPNIR_<SECTION>_<FIELD>` | any scalar or list field of a section, named by its JSON path in upper case |

`SLEIPNIR_NO_UPDATE_CHECK` is not a setting but a switch: when it is set, the chat does not look (once a day, in the background) for a newer release to say so at
its start (`sleipnir update`, in `docs/CLI.md`).

The last form covers: `SLEIPNIR_MODELS_DEFAULT`, `SLEIPNIR_PERMISSIONS_MODE`, `SLEIPNIR_PERMISSIONS_ALLOW`,
`SLEIPNIR_PERMISSIONS_ASK`, `SLEIPNIR_PERMISSIONS_DENY`, `SLEIPNIR_CACHE_SHARED_TTL`,
`SLEIPNIR_CACHE_MIN_LAYER_FOR_BREAKPOINT`, `SLEIPNIR_CACHE_COMPACT_THRESHOLD_TOKENS`,
`SLEIPNIR_CACHE_THREAD_SOFT_LIMIT_TOKENS`, `SLEIPNIR_CACHE_HOT_MAX_TOKENS`, `SLEIPNIR_CACHE_AFFINITY_SHARDS`,
`SLEIPNIR_AGENTS_MAX_CONCURRENT`, `SLEIPNIR_AGENTS_MAX_TOTAL`, `SLEIPNIR_AGENTS_MAX_DEPTH`, `SLEIPNIR_AGENTS_MAX_CHILDREN`,
`SLEIPNIR_AGENTS_OFF`, `SLEIPNIR_TOOLS_MAX_OUTPUT_CHARS`,
`SLEIPNIR_TOOLS_DEFAULT_TIMEOUT_SEC`, `SLEIPNIR_TOOLS_MAX_TIMEOUT_SEC`, `SLEIPNIR_TOOLS_WEB_ALLOW_PRIVATE` and
`SLEIPNIR_TOOLS_WEB_ALLOW_HOSTS`. (A variable that sets a gated key is yours, not the repository's, so the trust gate
does not apply to it.)

### Other variables the binary reads

| Variable | Used for |
|---|---|
| the variable named by a provider's `api_key_env` | the API key. Built-in providers: `HEIMDALLM_API_KEY`, `OPENROUTER_API_KEY`, `OPENAI_API_KEY`. At start-up the harness moves every `*_API_KEY` variable (and any other variable a provider names) out of its own environment into memory, so nothing it starts (git, hooks, verifiers, MCP servers, the agent's shell) inherits it; name yours `..._API_KEY` |
| `<NAME>_BASE_URL` | overrides the `base_url` of provider `<NAME>` (upper-cased, `-` becomes `_`): `HEIMDALLM_BASE_URL`, `OPENROUTER_BASE_URL`, `OPENAI_BASE_URL`, `LOCAL_BASE_URL`. Applies to configured providers too. The environment is not your word (a `.envrc` or a CI job can set it), so the key follows an override only to the provider's own host, to loopback, or to a host in `allow_hosts`; anything else is refused with the line of configuration that would allow it |
| `SLEIPNIR_HOME` | the data directory (default `~/.sleipnir`): `sessions/` (with each session's scratch `tmp/`), `worktrees/`, `rl-work/`, `lore/`, `run/` and the rest (`docs/STORAGE.md`). Your user configuration, credentials, your own memory notes (`MEMORY.md`, scope user) and plugins stay in `~/.sleipnir`; a project's notes (`projects/`) and a session's (in its directory) are kept in the data directory |
| `SLEIPNIR_INSPECT_TOKEN` | access token for `sleipnir inspect` on a non-loopback address |
| `BRAVE_API_KEY`, `TAVILY_API_KEY`, `SEARXNG_URL` | choose the backend of the `web_search` tool (the first one set wins, in this order); without one it searches through DuckDuckGo's HTML endpoint, which needs no key |
| `SLEIPNIR_WEB_SEARCH=off` | removes the keyless `web_search` (a configured backend above still enables it) |
| `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` | honoured by the provider clients and the web tools |

The agent's own shell commands do not inherit variables whose names or values look like credentials (`*_API_KEY`,
`*_TOKEN`, `*_SECRET`, `GITHUB_TOKEN`, URLs with a password, well-known key formats), and there is no setting to pass
them through in `chat`/`run`. Hooks are scrubbed the same way (`docs/EXTENDING.md`).

## 6. Key reference

Types are JSON types. "Applied" says where the key has an effect: `yes` everywhere, `no` nowhere (a key kept so that
older files load).

### `providers`

An object of named endpoints. A name may not be empty, contain whitespace or contain `/` (model references are
`provider/model`). Built-in providers exist without being configured, each usable as soon as its key variable is set (a
local server needs none, a ChatGPT plan a sign-in); [Providers](PROVIDERS.md) lists them all. Those with options or headers
of their own:

| Name | `base_url` | `api_key_env` | Options and headers |
|---|---|---|---|
| `heimdallm` | `https://api-staging.heimdallm.com/api/v1` | `HEIMDALLM_API_KEY` | `session_header`, `cache_key_body`; header `X-Title: Sleipnir` |
| `openrouter` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` | `session_header`; header `X-Title: Sleipnir` |
| `openai` | `https://api.openai.com/v1` | `OPENAI_API_KEY` | `cache_key_body` |
| `opencode-go` | `https://opencode.ai/zen/go/v1` | `OPENCODE_API_KEY` | `session_header_name: x-opencode-session` |
| `anthropic` | `https://api.anthropic.com` | `ANTHROPIC_API_KEY` | dialect `anthropic` |
| `chatgpt` | the plan's endpoint | none: `sleipnir login chatgpt` | `auth: chatgpt-plan`, dialect `openai-responses` |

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
`providers`, otherwise the first built-in provider whose key variable is set (`heimdallm`, `openrouter`, `openai`,
`anthropic`, then the hosts of open-weight models in a fixed order, then any other by name), otherwise a signed-in ChatGPT
plan. Local servers are never the default. With none of these there is no default and a bare id fails with a message
that says how to add a key. A provider of your own (`sleipnir init --user --local-url URL` writes one named `local`) makes it the only
configured provider: from then on a bare marketplace id such as `deepseek/deepseek-v4.1-flash` is sent to it. Write
`heimdallm/deepseek/...` or add the provider you use next to it.

### `models`

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `default` | string | none | yes | `provider/model` used when neither `--model` nor `SLEIPNIR_MODEL` is given. It must contain a `/`; a bare id such as `gpt-5` is a validation error here (it is fine after `--model`). A model chosen for a running session (`/model` in the chat, Use on the web page's Models) lasts as long as that session; `sleipnir models default provider/model` and Default on the Models page write it here in your user file, and `sleipnir models default` alone shows the value a start reads and the file or variable it comes from |
| `roles` | object | none | yes | Service role name to `provider/model`: `compactor`, `judge`, `fallback`, `embedder`, `reranker` and `vision`. `--role-model role=provider/model` comes first. An entry for any other role is not an error and has no effect (one file may serve other programs); the models child agents run on are the `agents` section's. The role `compactor` is not an agent: it names the model that writes the compaction summaries for every agent (`qwen/qwen3.8-flash-next` is a cheap choice). It shares no cache with the agent, so it reads the thread at full input price, and it is used only while the thread fits three quarters of its context window; past that, and when no `compactor` is set, each agent compacts on its own model and its own cache. A compactor that writes 5 of its last 8 patches in a form that cannot be used (JSON that does not parse, a tool call in place of the patch) is benched for the session: every agent compacts on its own model, the compactor is asked again every 10th compaction, and it writes the summaries again once 3 of those probes in a row were usable. The chat and the log say when it is benched and when it is back. The role `vision` is not an agent: it names the model that writes the description that replaces an image in an agent's history once the image is no longer attached (docs/CACHE-DESIGN.md, Images), so an agent on a model that cannot see still works from the pictures it is given; without it each agent's own model describes. The role `judge` is not an agent either: it names the model that judges a standing goal (`/goal`). Without it the session's model judges; with it, when its model differs from the session's, a "done" from the judge is confirmed by a second judgment on the session's model, the goal is met only when both find it met, and the `goal.judge` record names the judge's model and the confirmation's verdict. The roles `embedder` and `reranker` are not agents: `embedder` optionally names an embeddings model (an OpenAI-compatible `POST /embeddings` on its provider) with which the lesson memory of standing goals, saved in `~/.sleipnir/lessons.json` (docs/UX.md), finds lessons by meaning as well as by keyword; `reranker` optionally names a model behind `POST /rerank` that orders what was found. Their costs count with the judge's: what their endpoints report (`usage.cost`), else the tokens they report at the model's price in its provider's catalogue or the public price list; a model whose price neither knows counts nothing for an answer without a cost, rather than a guessed price. `--no-memory` turns both off for a session. In the chat, `/roles` shows what each role runs on, and `/roles ` opens a menu of the roles and then, after the `=` of one, of the models (the chat restarts with the choice) |
| `favorites` | list | none | yes | `provider/model` references that `sleipnir models` lists first, marked `*` (`sleipnir models fav add REF`, `rm`, `list` edit it in your user config) |

**Catalogue and price overrides: there are none.** No key sets a price. Prices come from, in order: the endpoint's own
catalogue, fetched from `<base_url>/models` and cached for six hours under `<state>/cache/` (OpenRouter's `pricing` and the
models.dev shape opencode uses are both read); the public price list at `https://models.dev/api.json`, cached for a day as
`<state>/cache/pricelist.json` (a download that fails is not tried again for an hour), for providers whose catalogue lists ids
only (OpenAI, Anthropic) and for a ChatGPT plan's list prices; a built-in table of well-known models, used only when neither is at hand; a conservative fallback ($3 per million
input tokens, $15 output). When an endpoint reports the cost of a call (Heimdallm does, as `usage.cost`) the bill uses that
figure and the others are estimates.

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

This holds for every model of a session: the main one, the models of the service roles (`--role-model`, `models.roles`),
the models of child agents (`agents.models`, `--agent-model`), the `compactor` and the model `/model` switches to. `session.start` in
the event log records what each was described with: the numbers, where the prices came from (`source`: `catalogue`,
`table`, `given`, `fallback`) and where the window came from (`context_source`: the same values, plus `configured` for
`options.context_window`, `override` for `--context-window` and `server` for what a server of this machine said it serves). `sleipnir inspect` prices the run with those numbers, so
its dollar figures for a marketplace model are the gateway's, not the fallback's. `sleipnir models` prints a marketplace
catalogue with prices.

**Fallback model.** `--role-model fallback=provider/model` (or `models.roles.fallback`) names a model that takes over the
requests of any other model of the session, its child agents' included, whose endpoint has been out (a status of 500 or more, a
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

**Budgets count what is billed.** `--budget-usd`, `/budget`, a scheduled job's
budget and the RL caps read `cost_usd` only. A plan's usage never fills them, whatever its list-price value. A budget gauge
fills with what is billed: a session that is all on a plan says "plan" and stays empty, and one that mixes a plan with billed
models fills with the billed part. An answer whose endpoint reports no usage at all is counted at the estimated prompt and
answer sizes, priced like any other, and its `model.response` says `"usage_estimated": true`.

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
| `review` | object | off | yes | The command reviewer: before a shell command the rules let through runs, a small model reads it with the person's latest message and the agent's last three turns (its words and reasoning) and answers how likely the command is to destroy or expose more than intended. From `threshold` (0.5) on, the command is put to the person with the reviewer's reason, in bypass mode too; yolo asks nothing, and an explicit allow rule still lets it through. It only adds questions: what the rules stop stays stopped. `level`: `off` (the default), `risky` (commands that can delete, overwrite, reset, publish or deploy: `rm`, `mv`, `git reset --hard`, `git push --force`, `find -delete`, `sudo`, `curl … \| sh`, `DROP TABLE` and the like) or `all`. `model`: `provider/model` (empty: the `judge` role's, else the session's). `reasoning`: false asks for an answer with no reasoning, about two seconds per reviewed command; true lets the model reason first, several seconds. A reviewer that does not answer in 20 seconds, or whose answer cannot be read, lets the command through with a notice. Its cost is the session's. Only the user's own file sets it; Settings › Permissions & trust edits it |

Rule syntax, precedence, modes and examples are in section 8. Every rule is parsed when the file loads, so a typo is
an error with a line number, not a rule that silently never matches. A rule that is in both `allow` and `deny` is a
warning.

### `cache`

Tuning of the prompt-cache engine. A `0` means "use the engine's default".

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `instruction_max_tokens` | integer | `0` (automatic) | yes | Instruction-file allowance in the shared layer. Automatic uses the smaller of 16,384 tokens and one quarter of the initial main model's context window. A positive value sets an explicit allowance; choose one that leaves room for tools, conversation, and output on every model the session's agents run on. Selected once per session; restart to apply changes |
| `shared_ttl` | string | `5m` | yes | `5m` or `1h`: the lifetime requested for the shared and role layers on a provider with explicit breakpoints (the Messages dialect). `1h` costs more per cache write and pays for a session, or an agent tree, that is used over more than five minutes. Chat-completions providers cache by prefix and have no such setting |
| `min_layer_for_breakpoint` | integer | `1500` | yes | Do not place a cache breakpoint after a layer smaller than this many tokens. A `0` behaves like the default: a positive value is needed to change it. The main agent and every child agent |
| `compact_at_percent` | integer | `0` (25) | yes | Share of each model's context window, in percent from 10 to 90, that an agent's conversation may fill before the planner considers a compaction; it is forced halfway from there to 95% of the window. Left unset, the share stops at 96,000 tokens, or fewer (down to 48,000) for a model whose cached tokens cost more than a fifth of fresh ones (and the forced compaction at three times that) on large windows, so a thread on a 1M-token model does not grow to 250k before anything is folded; a share that is set holds on every window, and the whole prompt counts as near the window no earlier. The window is the one the session recorded for the model (`session.start`). A higher share keeps more of what the agent read in view and costs more input tokens per request; a lower one compacts sooner. `--compact-at` sets it for one session, and the New session dialog of `sleipnir web` has a slider for it |
| `compact_threshold_tokens` | integer | `0` (60,000) | yes | Thread size at which compaction is forced whatever it costs: for a model whose window is not known, and for every model when it or `thread_soft_limit_tokens` is set and `compact_at_percent` is not |
| `thread_soft_limit_tokens` | integer | `0` (20,000) | yes | Thread size at which the planner starts considering a compaction, where `compact_threshold_tokens` applies |
| `compaction_mode` | string | `background` | yes | `background` overlaps an agent's compactor with its next request. `blocking` waits for compaction and considers its patch before that agent continues; other agents remain concurrent. Useful for endpoints whose independent request slots cannot share an active prefix. Restart to apply |
| `attached_images` | int | `1` (0) | yes | The most images one request carries: the newest of the current run. Older images, and every image of an earlier run, are replaced in the model's history by a description of each (docs/CACHE-DESIGN.md, Images); `-1` attaches none, for a model that cannot see. At most 20 |
| `describe_images` | bool | `true` | yes | `false` replaces a retired image by a short placeholder instead of a description written by a model (the `vision` role's, else the agent's), and so sends no request per image |
| `hot_max_tokens` | integer | `0` | no | Accepted so that older files load; it has no effect |
| `affinity_shards` | integer | `0` | no | Accepted so that older files load; it has no effect |

### `agents`

The delegation policy: which models child agents may run on, for which kinds of work, and how far delegation may go. Every
session is the main agent (id `main`) and the child agents it, and their own children, start with the `agent` tool; the
harness refuses a start outside the policy and names the allowed choices. [Agent tree](AGENT-TREE.md) is the full contract.
A zero cap takes the default. The flags `--agents-max`, `--agents-depth`, `--agent-model`, `--no-agents` and `--review` override the
fields of this section one by one for a session (section 2), and `sleipnir web`'s New session dialog and Run settings edit
the same policy for one session.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `models` | list | none: the session's model does every kind of work | yes | Models children may run on, in order of preference for each kind of work. Each entry is `{"model": "provider/model", "work": [...], "max_concurrent": N}`: `work` lists `plan`, `code`, `test`, `review`, `research`, `docs` or `any` (empty is any), and `max_concurrent` bounds the children on that model running at once. `family` names who made the model (`deepseek`, `qwen`, `anthropic`), which a cross-family review compares; empty, it is read from the reference. A model of the form `acp:<id>` is an external ACP agent: with `command` (and `args`) it starts that program, without them it starts as the public ACP registry describes the agent `<id>` (its program on `PATH`, else through `npx` or `uvx`; `sleipnir acp list`); one that cannot be started here is left out with a notice. A project file sets it only when trusted (section 4). `--agent-model` replaces the whole list for a session |
| `max_concurrent` | integer | `0` (64) | yes | Children running at once in the whole session. A turn that would exceed it, in the session or on its model, waits in a queue and starts when a slot frees. A project file sets it only when trusted. `--agents-max` overrides it |
| `max_total` | integer | `0` (1000) | yes | Children created over the session. A project file sets it only when trusted |
| `max_depth` | integer | `0` (3) | yes | How deep delegation goes. The main agent is at depth 0; a child at `max_depth` may not start children. `--agents-depth` overrides it |
| `max_children` | integer | `0` (32) | yes | Children one agent has open (not closed) at once |
| `off` | boolean | `false` | yes | Delegation is off: the `agent` tool refuses every start. `--no-agents` sets it for a session |
| `review` | string | `cross-family` | yes | The review an agent's changed code needs before the main agent answers: `cross-family` (a review child on a model of a family that wrote none of it), `any` (a reviewer of any family) or `off`. `--review` overrides it ([Agent tree](AGENT-TREE.md), Review). A project file sets it only when trusted |
| `frontier` | object | off | yes | Frontier help: `enabled`, `agents` (ACP registry ids; empty: the installed ones of `claude-acp` and `codex-acp`), `access` (`question`, the default, or `read`), `max_calls` (0: 5) and `guidance` (a preset, `stuck` by default, `architect`, `critic` or `knowledge`, or your own words). Only the user's own file sets it: a question leaves the machine. [Agent tree](AGENT-TREE.md) has the contract |

```jsonc
"agents": {
  "models": [
    {"model": "anthropic/claude-opus-5-5", "work": ["plan", "review"]},
    {"model": "heimdallm/deepseek/deepseek-v4.1-flash-1017", "work": ["code", "test", "docs", "research"], "max_concurrent": 40},
    {"model": "acp:claude-acp", "work": ["code"]}
  ],
  "max_concurrent": 64,
  "max_depth": 3
}
```

`sleipnir config` prints the effective policy in one line with the files its settings came from. The session's budget
(`--budget-usd`) caps the whole tree: once it is spent, no child starts. A child that writes works in a git worktree of its
own, kept in the data directory (`<state>/worktrees`, `docs/STORAGE.md`), and its changes are merged into its parent's
directory without a commit. An earlier version's `swarm` section is not read: a file that still has one loads with the
warning `unknown key "swarm"; it is kept but has no effect`, and `permissions.manager_approves`,
`permissions.manager_answers_after` and `permissions.manager_answers_up_to` are unknown keys of `permissions`, ignored with a
warning.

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
| `browser_path` | string | `""` | at start | The Chrome or Chromium the browser tool runs ([Browser](BROWSER.md)); empty finds one on `PATH` or in the usual install places. `~` and `${VAR}` are expanded |
| `builtin_skills` | boolean | `true` | at start | Offers the skills that ship with Sleipnir to the `skill` tool; see [Skills](EXTENDING.md#2-skills). Older name of the `builtin-skills` plugin ([Plugins](PLUGINS.md)) |
| `groups.load` | list of strings | `[]` | at start | On-demand tool groups a session loads at startup, so their tools are in every request's list from the first one. The groups: `web` (web_fetch, web_search, browser), `deep` (research, scan, pentest), `harness` (sleipnir). An agent may load a group on demand with the `tools` tool regardless |
| `groups.off` | list of strings | `[]` | at start | On-demand tool groups a session never offers, even when a plugin registers their tools: held out of the catalog and out of the list |

`groups` decides which of the specialised tools are in the list every request carries. The default list is small: the file
tools, the shell, the coordination the prompt assumes (delegation, recall, the plan, memory, the skill tool) and the `tools`
catalog tool. The rest are held aside in groups — `web`, `deep` and `harness` (above) — and load on demand: an agent that
needs one of them loads the group with `tools {"action": "load", "group": "<name>"}`, and its tools join the list from the
agent's next request. A scan, a research run or a pentest loads the groups it needs when it starts, so its agents have the
tools from their first request. Loading is a declared prompt-cache event (the tools layer changes once for every agent of
the session; see [docs/CACHE-DESIGN.md](CACHE-DESIGN.md)). `groups.load` puts those tools in every request from the start;
`groups.off` keeps a group out of the session entirely.

`web_allow_hosts` is an exemption from the private-network guard, not a list of the only hosts the agent may fetch:
public hosts are reachable, subject to permissions. Whether a fetch is allowed at all is decided by `permissions`:
in `default` mode `web_fetch` asks; `WebFetch(domain:example.com)` in `allow` lets it through (host and subdomains), and
an allow rule also lifts the ban that `plan` mode puts on the network beyond public websites. A rule judges the `url` the tool will fetch,
read the way the tool reads it: surrounding white space is trimmed, a URL without a scheme is fetched over https, and an
internationalised host is put in its ASCII (punycode) form. A URL the tool would refuse (a scheme other than http and
https, a user name in it, a host with no ASCII form) matches no allow rule and every domain or URL deny or ask rule. A URL
pattern matches the URL as given, as fetched, without the `/` of an empty path, and without its scheme, so a pattern
without a scheme (`docs.example/*`) matches every scheme. A redirect that leaves the site (another host, another port, or
from https down to http) is a request of its own: it is decided by the same rules, asks when none applies, and is refused
when nobody can be asked. A redirect that stays on the site (adding `www.`, an upgrade to https, another path) is not asked
about, but a deny rule that covers it refuses it.

### `resources`

A tree of agents runs many commands at once, and the compilers, test runners and bundlers they call each size
themselves for a machine of their own: one worker per core and whatever memory they find. Eight agents building at once
ask for eight times the machine. `resources` keeps every agent's commands, and those of every other Sleipnir process
that uses the same state directory (`~/.sleipnir`, or `$SLEIPNIR_HOME`), inside one share of the computer, so the person
using it keeps a machine that answers:

- **Heavy commands take turns.** A foreground `bash` command that runs a build, a test suite, an install or a bundler
  (`go test`, `cargo build`, `npm ci`, `npm run build`, `npx vitest`, `pytest`, `make`, `./scripts/test.sh`, ... a
  lexical guess that errs towards light; a command that runs a program rather than builds one, such as `go run`,
  `cargo run`, `dotnet run` or `docker compose up`, is light, while `docker compose build` is heavy) and every verification run (an RL verifier, a standing goal's check)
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
- **Memory has a hard ceiling** (Linux, with a systemd user manager: a desktop session). Every agent command, in every
  session and every Sleipnir process of the user, runs in a scope of the user slice `sleipnir-agents.slice`, whose limit
  is the machine's memory less a reserve, without swap; one command may hold at most half of it. The reserve is worked out
  on the whole machine, not on the cgroup Sleipnir runs in (whose memory the guard above uses): `memory_reserve_mb`, or 15%
  of the machine between 1 and 8 GiB, at most half of the machine and at least 1 GiB (64 GiB: a 56 GiB ceiling; 16 GiB
  with `memory_reserve_mb` at 12288: 8 GiB). The slice is shared, so a process keeps a lower ceiling another one set and
  says that one; the lowest stays until the user manager ends (a log-out) or
  `systemctl --user set-property --runtime sleipnir-agents.slice MemoryMax=infinity`. The guard looks once a second; the
  ceiling is the kernel's, so a command that grows faster than the guard can act, or many that grow together, are killed
  inside the slice instead of the machine running out of memory. A command or background job killed that way says so in
  its result (`[killed: if it ran out of memory, one command may hold 28.0 GiB ...]`). With systemd before 253 the whole
  command is stopped when one of its processes goes over, not that process alone. The ceiling is set up when the first
  command starts; where that fails (no `systemd-run`, a user manager that does not answer or refuses), the commands run
  without it and the guard is all there is. `memory_limit: "off"` turns it off. A command run inside a container sandbox
  is held by the container instead.
- **The agents know the machine.** Every agent of a session is told, once at its start, the system, the CPU and its hardware
  threads, the memory, the GPUs (NVIDIA's from `nvidia-smi` with their memory; AMD and Intel GPUs on Linux; Apple silicon's),
  the free disk of the project rounded down to one significant figure, and the share above: cores, builds at once, workers
  each and the memory ceiling. Settings › Defaults shows the same, the exact text, and edits these settings in the user's
  file for the sessions started afterwards; a number left empty there is automatic.
  Without `systemd-run` or a user manager (a container, a server without a session, macOS, Windows) the guard is all there is.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `cpus` | integer | all but a quarter of the cores, at least two left free | at start | Cores the agents' commands may use together. The cores are those the harness may run on, within its cgroup's CPU limit |
| `heavy_slots` | integer | `cpus / 4`, at least 1 | at start | Builds, test runs, installs and verification runs at once on the machine |
| `memory_reserve_mb` | integer | 15% of the memory, between 1024 and 8192, at most half of it | at start | Memory kept free for the rest of the machine (MiB) |
| `memory_limit` | `"on"` or `"off"` | `"on"` | at start | The hard memory ceiling of the agents' commands, where the system can hold one |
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
| `worktree_idle` | string | `"3d"` | at the next check | How long a session must have been stopped before its child agents' empty worktrees are removed: `3d`, `36h`, `2w`; at least an hour |

Only your user file sets `storage`: a project file's is dropped, trusted or not. `SLEIPNIR_STORAGE_CLEAN=off` and the like work
as for every section.

### `memory`

How a search of the agents' memory ranks what it finds: the memory tool's `search` action over its notes (scopes user, project and
session), the lessons of earlier goals and the agent's archived turns, its search of the code (scope `code`), and the lessons a goal
is shown when it starts.

| Key | Type | Default | Applied | Meaning |
|---|---|---|---|---|
| `semantic` | `"roles"`, `"provider"` or `"off"` | `"roles"` | at start | `roles`: by meaning when the service roles `embedder` and `reranker` name models (`--role-model`, `models.roles`), by keyword otherwise. `provider`: as `roles`, and a role left unset takes the embeddings or rerank model the session's provider lists in its catalogue; the session says at its start which models it took. `off`: by keyword only, whatever the roles say |

A search by meaning costs an embeddings call per new text (a vector is kept for the rest of the session) and, with a reranker, one
rerank call per search; both are added to the session's spend, with the goal judge's, and count against its budget: the cost
the endpoint reports, else the reported tokens at the model's known price (role `embedder` above), else nothing. Credentials in what is sent to them (a token in a note, a turn or
a file) are withheld first. A search of the code embeds at most 2 MiB of new text per search and
16 MiB per session, and keeps the vectors under `<state>/cache/codeindex/` for later sessions (docs/EXTENDING.md). When the embeddings or rerank endpoint fails, the search falls back to
keywords and says so; one that did not answer within its timeout is not asked again for five minutes, and a standing goal's lessons
are then found and saved by keyword alone. Only your user file sets `memory`: a project file's is dropped, trusted or not, since the semantic modes spend
your provider credit. `SLEIPNIR_MEMORY_SEMANTIC=off` works as for every section. Settings › Models of `sleipnir web` sets it in your
user file.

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
| `profile` | string | `standard` | at start | the starting set: `standard`, `minimal` or `headless` |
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
| `max_tokens_field` | string | `max_tokens` | `max_tokens` or `max_completion_tokens`, the request member that carries the output limit (32000 for a model whose known window is 128k tokens or more, 16000 otherwise, or the model's maximum if smaller; each child agent, the fallback model and a compactor model of its own by their own model). After a response is cut off at it, that agent's requests ask for the model's reported maximum, up to 64000 tokens and a quarter of its window |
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

Apart from these, a response that goes on reasoning for 10 minutes without writing any text or tool call (a reasoning loop that
would run to its token cap) is given up and asked once more, with a notice; a second loop ends the request as failed.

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

### What may leave the machine: `permissions.git`

`permissions.git` (or `--git`) says what a session may publish to a code host. The web page calls it GitHub access: `local` is
**Off**, `fork` is **Fork only** and `github` is **Full**. It is checked before anything else, for
every agent, in every mode, `bypass` and `yolo` included, and the harness's own GitHub delivery commands pass through it.

| Mode | Allows |
|---|---|
| `local` (default) | nothing is published: pushes to another machine, `git send-email`, every `gh` command that changes the host (pull requests, comments, issues, releases, repositories, gists, `gh api` writes), the tools of a code host's MCP server whose name does not say that they only read (a server is known as a code host's by its name, `github`, `gitlab`, `bitbucket`, `gitea`, `forgejo` or `codeberg` in it, or by tool names only a code host has: pull and merge requests, pushed or updated files, forks, new repositories, branches and gists; a code host's server under another name is judged by its tool names alone, so its issue and comment tools pass), writes to a code host's API with `curl`, and the common release tools (`npm`, `cargo`, `uv` and `lerna publish`, `twine upload`, `docker` and `gem push`, `goreleaser`, `semantic-release`, `gh-pages`, `glab`, `hub`, `mvn deploy`, `vercel`, …) are refused. Fetches, clones, `gh` reads, local commits, dry runs and pushes to a repository or registry on this machine are allowed. |
| `fork` | branches may be pushed to the person's own fork (and `gh repo fork` run); the rest is refused as in `local`. The person's accounts are those `gh` is logged in with, and `github.user` of their global git configuration. |
| `github` | publishing is left to the permission mode and rules. `--auto-fix` and `--auto-merge` need this mode; in another, the objective runs locally with a notice. |

A session keeps its mode when it is restarted, forked, rewound or resumed, within a `permissions.git` the configuration names; only `--git` loosens it. A goal a session schedules runs
with the session's mode, or a stricter one (`sleipnir schedule`, docs/CLI.md). `Open issue…` of a deep scan is
the person's own click on text they edited, and works in every mode.

The mode is held in two places. The permission engine judges each command, git aliases included; a subcommand that may be an alias
from settings it cannot read (`GIT_CONFIG_GLOBAL`, `GIT_DIR`, `HOME` or `-c include.path` on the command) and a command whose program
is computed (`"$(command -v git)" push`) are refused when they would publish or cannot be known not to. A push counts as leaving the
machine unless its destination is a path no `insteadOf` or `pushInsteadOf` rule starts (in the repository's configuration or the
person's) and none of those files includes another. Below it, the environment of the
session's commands and of external ACP agents holds what a command runs in turn (a script, a Makefile, a test):

- `core.hooksPath` names a directory of the session whose `pre-push` hook asks the session about every push; with no answer the push
  is refused. The directory's other hooks, and `pre-push` once the push is allowed, run the project's own (from its `core.hooksPath`
  or `.git/hooks`). A hook manager that refuses to install while `core.hooksPath` is set is run as
  `env -u GIT_CONFIG_COUNT pre-commit install`.
- In the `local` mode push addresses over the network transports are rewritten to one git cannot use as well.
- In the `local` and `fork` modes `gh` runs the commands that only read, with the person's login, and refuses the others; git still
  gets its password for `https` from `gh` where it is set up to.

A push that skips the hook (`--no-verify`, `-c core.hooksPath=…`, `-c include.path=…`) is refused, to a repository on this machine
as well, and so is a command that takes these settings away (`unset`, `export`, `read` or `printf -v` of `GIT_CONFIG_*`) before
something that may push. A script that does so itself, with credentials of its own, is not held, and neither are release tools and code
host requests inside a script. In a sandbox the hook cannot run, so pushes to another machine are refused there in every mode.

In the `fork` and `github` modes a **publish guard** checks what is published, in every permission mode. It must be timeless and
impersonal, so the guard refuses:

- a verbatim span of the person's own messages in the session (prompts, steering, goals): 8 consecutive words, or 5 or more
  words of at least 40 characters, compared as lower-case words so spacing, punctuation and case do not matter. Fenced and
  inline code in the messages is not matched: it is usually text copied from the project;
- the person's home directory path, or their login name as a word (unless it is part of the configured git author name, the
  owner of a remote or their `gh` account; homes with fewer than two path elements, such as `/root`, and common logins such as
  `root` or `runner` are not matched);
- the person's other email addresses: those their git configuration has besides the author's;
- the session's id, any id in Sleipnir's session id format, an agent id of 12 or more characters, or a `Sleipnir-*:`
  trailer in a message or body;
- a file of the harness's records (`.sleipnir/research/`, `.sleipnir/scan/`, `MEMORY.local.md`) or a file the project
  ignores, added by an outgoing commit (forced in with `git add -f`).

For a `gh` command and a code host's MCP tool it reads the arguments (titles, bodies, fields), the files named by `--body-file`, `-F`,
`--notes-file`, `--input` and `-F key=@file`, and heredocs fed to the command. Text the command builds at run time
(`--body "$BODY"`) is not seen. For a push it reads the refs that git sends: their names, the messages of annotated tags, and every
commit that no remote on another machine has, with its message and the lines it adds. A line that such a remote has already is not
private. A push that cannot be read to its end within two minutes is refused. A refusal names the commit or file and quotes at most
four words of the match (an address is masked, a path or name is not repeated), and says how to fix it: reword the commit, rewrite
the file, or keep the work local.

GitHub automation, which needs the `github` mode, is selected independently for each objective: `--auto-fix` repairs
CI and review findings, and `--auto-merge` requests a protected merge after checks and
reviews settle. The browser composer has the same two checkboxes. `/delivery fix`,
`merge`, `both` or `off` selects the next objective (`off` also drops a paused one once any merge request is revoked);
`/delivery resume` restores a paused checkpoint for the next message. Another message sent while one is paused runs without
delivery when the delivery state is the one that stood at the pause; a state chosen after the pause starts a fresh objective. See [GitHub delivery](GITHUB-DELIVERY.md).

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
| `plan` | Read-only. Writes, network access and commands that are not provably read-only are refused with a message that says to present a plan, except reading public websites with `web_search` and `web_fetch` (never this machine, the local network or a metadata service; the `browser` tool, which can click and submit, stays refused), and except a write to the session's scratch directory (`$TMPDIR`), which is outside the project. An `allow` rule still carves an exception (say `Edit(docs/plan.md)`) |
| `bypass` | Full control, and it never asks: what would have been a question is refused with the reason it was flagged and a request to do it a safer way. That is the very dangerous (the high-risk class: `sudo`, a recursive delete of the workspace, home or `/`, or of a path only known when the command runs such as `rm -rf "$DIR"`, a forced push to a shared branch, disk tools, shutdown, and persistence: a write to a shell startup file, a user service or login item, `~/.local/bin`, `~/.gitconfig` or a package index configuration, a cron or `at` job, `systemctl enable`, a global git setting that runs a program, a command that prints a stored credential such as `gh auth token`; see SECURITY.md) and the paths an `ask` rule names (the built-in ones guard `.sleipnir/`, `.claude/`, `.agents/skills/` and git hooks, whose contents steer later sessions). Hard denies, `deny` rules and guarded paths without an `allow` rule refuse as always. A file whose name is only known when the command runs is allowed, or refused when a `deny` rule may cover it; it never asks (`cat "$F"`; see SECURITY.md) |
| `yolo` | Never asks anything, for runs with nobody there: what `bypass` allows, and the high-risk class too. Hard denies, `deny` rules and guarded paths still refuse, and so does a rule that would have asked (an `ask` rule): refusing is not a question. For sandboxes. `--continue` never brings `bypass` or `yolo` back |

Switch a running chat with `/mode <m>` or `/plan`. `/plan <prompt>` also submits
the prompt for read-only planning; bare `/plan` only changes the mode. Switch to
`/mode accept-edits` and send an implementation request when the plan is ready.

**When no human is available** (`run` with stdin not a terminal, or any unattended run) a question cannot be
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

Role names: `worker` is the role of the main agent and of every child agent that writes; `readonly` is the role of a
read-only child agent (a `plan`, `review` or `research` child, by default, and every child of a read-only agent;
[Agent tree](AGENT-TREE.md)); an agent definition in `.sleipnir/agents/` is a role of its own name. `readonly` is
read-only in the engine (plan mode, with `go test`, `go vet`, `pytest`, `python -m pytest`, `python -m unittest`,
`node --test`, `npm test`, `npm run test` with arguments, `cargo test`, `cargo check`, `make test` and the tests and checks run with a
virtual environment of the workspace (`Bash(python:venv-tests)`) allowed so they can verify what they review; a refusal tells
them so), and so is a definition marked read-only. That profile also denies the job tools `bash_output` and `bash_kill` by
name: background jobs are session-wide, and a reviewer could otherwise read another agent's job output. Read-only agents
may also fetch and search the web, as far as the session's mode and rules allow. In a `bypass` or `yolo` session they read
files outside the workspace as the session does (a toolchain's source, a module cache), without a question; the built-in
protections and the deny and ask rules still apply, and in any other mode such a read asks. A worktree child is confined to its own tree as well
(section 6, `agents`).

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
  "agents": { "max_concurrent": 16, "max_depth": 2 }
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
| `no provider has a key: run sleipnir login (Heimdallm is the recommended provider), or set HEIMDALLM_API_KEY or the key of another provider ...` | a bare model id and no default provider (section 6): no built-in key set, no ChatGPT sign-in, and not exactly one configured provider |
| `provider "x" needs NAME to be set` | the provider's `api_key_env` variable is empty in this shell |
| `provider "x" has no base_url` | a configured provider without `base_url` |
| `not signed in with ChatGPT: run sleipnir login chatgpt` | a model of the `chatgpt` provider was asked for with no sign-in (or after `sleipnir logout chatgpt`) |
| `the ChatGPT sign-in has ended (...): run sleipnir login chatgpt` | the issuer refused to renew the sign-in (revoked, or unused for long): sign in again |
| `ignored security-sensitive settings from the project's config (...)` | the project file set gated keys; `--trust-project` applies them (section 4) |
| `unknown key "modles" (did you mean "models"?); it is kept but has no effect` | a misspelled key; nothing reads it |
| `bypass mode turns off permission prompts except for very dangerous commands; use it only where a mistake is cheap` | `permissions.mode` is `bypass` |
| `yolo mode never asks anything, dangerous commands included; use it only inside a sandbox` | `permissions.mode` is `yolo` |
| `provider: auth (http 401): Missing or invalid API key` | the key variable is empty, wrong or expired. `sleipnir doctor --model provider/model` shows the answer without starting a session |
| `429` from the endpoint | lower `agents.max_concurrent` (`--agents-max`), or the `max_concurrent` of that model's `agents.models` entry, so fewer agents send requests at once |
| `server (http 503): ... retrying in 28s (attempt 9, waited 4m0s of 5m0s for the endpoint)` | the endpoint answered that it is down or overloaded (a status of 500 or more, or 429). Every failure gets six attempts; for this kind the agent goes on, a wait of at most half a minute between attempts, until five minutes have passed since the request first failed (`session.DefaultOutagePatience`), and then the run ends with the error. Ctrl-C stops the wait. A refusal of the request (400, 401, 403, 404) and a failure with no status (a misspelt URL, a refused connection) are not waited for, except in RL rollouts, whose endpoint is known to exist (`rl rollout --outage-patience`, docs/TRAINING-DATA.md) |

`sleipnir config` lists every warning once, with file, line and column, under "warnings:", and ends with
`configuration is valid, with N warning(s) listed above` (or plain `configuration is valid`). An error stops it and is
printed instead.
