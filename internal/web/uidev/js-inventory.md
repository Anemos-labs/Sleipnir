# JavaScript inventory

Every file of `js/` in the order `index.html` loads it, with its purpose. The contracts between modules are listed after the table. A
module reads another module's namespace when it is evaluated (`const D = SL.D`), so a file loads after the files whose namespaces it
reads.

| File | Purpose |
| --- | --- |
| `00-namespace.js` | Creates the one global, `window.SL`, before any module runs. |
| `00-util.js` | `SL.u` helpers (escaping, id checks, number and time formats, element builders, PRNG, bus) and `SL.bus`. |
| `api.js` | `SL.api`, the page's only door to the server: requests under `/api/` with the session cookie and the `X-Sleipnir-Web` header, the confirmation flow for a `428`, single-use confirmation ids, the event stream with its reconnects. A call never throws. |
| `11-data-live.js` | `SL.D`, `SL.G` and `SL.data`: the catalogues (models, roles, providers, rules, skills, MCP servers, trust, configuration, schedule, the command spec) and the state shared by every session, as caches over the API that read as empty until they arrive; plus the page's own tables (the permission modes, the key list, the names and colours of the prompt layers, the built-in roles). |
| `20-clock.js` | `SL.time`: the page's wall clock, the rate of the view clock in a replay, and the quiet period of the keyboard. |
| `30-model.js` | `SL.model` (the pure reducer from events to a session's model, which first makes each server event plain; the agents as a tree: the main agent and its children, each child's life from its agent events, its own transcript in `m.chan[id]`; `lifeOf`, `children`, `below`, `spawnName`) and `SL.calc` (every derived number: hit, cost, savings, the cost of a subtree, warm clock, questions, and the counts of cache anomalies and compactions, never a bounded list's length). |
| `50-sessions.js` | `SL.sessions` and the `Session` class: the registry of the tabs the page shows, the event log, the world and view clocks (`advanceWorld`, `advanceView`, `followWorld`, `stepWorld`, `stepView`), `rebuild`, `seek`, `state`, the placeholder session of a server that hosts no tab, the recorded-session list and pruning. |
| `60-actions.js` | `SL.act` (every action a person can take: a synchronous check that returns `{ok: false, why}`, else a request to the API whose result is `done`), `SL.settings` (per-viewer settings in `localStorage`) and `SL.actions`. The effect of an action reaches the screen as the events and meta the server sends back. |
| `live.js` | `SL.live`: the boot sequence (hello, stream, snapshots), the frames that become sessions, events, meta and rosters, the connection state, recorded sessions opened read-only or followed, the server's defaults for a new session. |
| `70-view.js` | Scopes and views (everything a view starts dies with it), hover cross-highlighting (`SL.link`), the one frame loop (`SL.loop`). |
| `80-ui-shell.js` | The persistent chrome: the sessions sidebar, the header of the main column (the session, its goal, what it spent, how many child agents work), the banners (replay, recorded session, failed snapshot, a question while a page covers the conversation), the status line under the message box, the permission mode's menu. |
| `83-ui-page.js` | `SL.pages` (the catalogue of every page and its sections) and `ui.pages` (the layout that shows one: sections on a grid of twelve columns, one column on a narrow screen; a page is the same for everybody). |
| `84-ui-chat.js` | `SL.chat`: the conversation with the main agent (the person's messages, the agent's, the steps of its work folded into groups that open, its children as cards), the notices, the goal plan, the question that waits, what runs now and the message box. |
| `84b-ui-agents.js` | `SL.agents`: a card in the conversation for each child of the main agent, a child's children as cards inside its card, the tree in the Agents tab of the side panel. A card says the child's state, its last line or report and its cost, and opens to its task, its own transcript and its children; it has nothing to type into. |
| `85-ui-approvals.js` | The approval question and the cross-session inbox, with the quiet-period rule for answering. |
| `86-ui-overlays.js` | Modal sheets, toasts, in-page confirm, icons, the reduced-motion switch (`ui.still`), the `?` help dots of a dialog (`ui.help`, `ui.helpMount`: an explanation that shows on hover, focus and tap). |
| `86b-ui-ctxmenu.js` | `SL.ui.ctx`, the page's own right-click menu (also a long press, the Menu key and Shift+F10): a section for each thing under the pointer (a session, an agent, a file or folder, a message), closest first, else the page's own entries; each entry calls what a button of the page already does. The browser's menu stays in fields, on links and media, over selected text and with Shift held. |
| `87b-ui-folder.js` | The folder field of the New session dialog: a path that completes folder names as it is typed (`GET /api/fs/dirs`) and the words that say what the path is. The words and the text a taken name makes have no DOM. |
| `87-ui-sheets.js` | Sheets (goal, mode, context, help, history) and dialogs (new session with its Agents section, resume, rename, the trust step). Reads the catalogues of `SL.D`; changes state only through `SL.act`. |
| `90-views-a.js` | The head of a page (`ui.pageHead`), the helpers the pages share (the layer stack of a prompt, the words of a cache break, the typing of a streamed row) and the Cache page. |
| `91-views-b.js` | The Sessions view (live sessions, recorded sessions, prune, delete selected) and `SL.toolkit`, the toolkit that Settings, Tools, the Runner and Sessions share (API calls with their confirmations, page caches, one way to report a failed request). Reads `SL.sessions`. |
| `92-runner.js` | `SL.runner`: a form from the command's flags, the command line, a streaming output pane and a result card. A run is a child process of the server; the page starts it, follows its frames and stops it when the view goes away. |
| `93-palette.js` | `SL.palette`: command registry (slash commands, views, sessions, `sleipnir` commands), the palette dialog, the `/` menu source, `@` file completion from the server's walk of the project. |
| `94-keys.js` | Global keyboard handling: ctrl+g (the Agents tab of the side panel, as the terminal's Agents page) and the Escape precedence. |
| `96-ui-nav.js` | Where things are: the conversation is the page's own view; every other page covers it and is reached from the sidebar's Settings & tools menu, the palette or a `/` command (`ui.nav`). The side panel (`ui.panel`) has the tabs Agents, Changes, Files, Checkpoints and Browser; ctrl+g opens and closes it on Agents. The sidebar folds away; on a narrow screen the sidebar and the panel are sheets. |
| `96b-ws-data.js` | `SL.ws`: file text, status, ownership, blame, tree rows, hunks, restore and revert at any checkpoint, filled from the workspace routes of the API. The `SL.ws` methods are the contract of the workspace screens. |
| `96c-media.js` | `SL.media`: the previews of files. Images, SVG, video, audio and PDF drawn by the browser from `GET /api/sessions/{id}/ws/raw`; Markdown parsed into escaped markup (links only to http, https, mailto or project files; pictures only from the project); mermaid diagrams drawn in the sandboxed diagram frame (`GET /api/preview/mermaid`) and shown as images; CSV and TSV as tables. The Workspace's Preview view and the pictures under the chat's tool rows read it. |
| `97-ui-workspace.js` | The Workspace: Files, Changes and Checkpoints, drawn in the side panel and as a page, the time-travel scrubber, the diff with a per-line gutter, hunk revert, restore. Reads `SL.ws`; changes state through `SL.act`. |
| `98-ui-settings.js` | Settings, its pages in groups (older page ids open the page that holds their sections), Agents among them: the delegation policy (`GET`/`POST /api/agents`) as a form. Reads `SL.D.models` and `SL.D.extra` (permissions, skills, MCP, trust, providers, hooks, config); changes state through `SL.act`. |
| `98b-ui-tools.js` | Tools: the command catalogue and the purpose-built Doctor and Schedule views. Reads `SL.D.spec` and `SL.D.extra` (`doctor`, `projects`). |
| `98c-ui-plugins.js` | `SL.plugins` (the plugin catalogue from `GET /api/sessions/{id}/plugins` or `GET /api/plugins`; `on(id)` and `viewOn(view)` are true while there is none, so an older server leaves everything on; the note a turned-off view shows) and the Plugins view: every plugin by category with a switch, its state, what it adds, the layer that decided it, a settings form from its config schema, the search, the filters, the profile, the scope and the Apply bar. The menu, the palette, the keys and `SL.views.show` read `SL.plugins`. |
| `98d-ui-research.js` | The Research view: the project's deep research runs from `GET /api/sessions/{id}/research` with each run's phase, numbers and a link to its wiki (`/research/{id}/{slug}/`), the status and export of a run, and the form that starts one (`POST .../research`). |
| `98e-ui-memory.js` | The Memory view: the agents' notes, the instruction files and the lessons from `GET /api/sessions/{id}/memory` (or `GET /api/memory` with no tab), grouped by kind; a note is edited, removed or added (`PUT .../memory/notes`), an instruction file is viewed, edited or created (`PUT .../memory/file`) and a lesson removed (`DELETE .../memory/lessons/{lesson}`). |
| `98f-ui-scan.js` | The Deep scan view: the project's deep scans, one in full with its findings, starting, rerunning and comparing scans, and acting on a finding when the person asks. |
| `98g-ui-pentest.js` | The Pentest view: the project's penetration tests, the selected run's findings, assets, scope and traffic, and the form that starts a run as a goal. |
| `98h-ui-browser.js` | `SL.browserTab`, the side panel's Browser tab: the session's browser from `GET /api/sessions/{id}/browser` (its tabs, which agent acted in each last, with what) and a live picture of the shown tab (`GET .../browser/shot`, fetched again while the tab is open); the address bar, back, forward and reload (`POST .../browser/navigate`); pointing: a click marks a spot, a drag a box, and Send turns it into a message to the main agent (`POST .../browser/point`, then `SL.act.send`). |
| `99-app.js` | Boot: settings, the live data, the shell scope, the first view, the frame loop; the `?view` and `?session` parameters, the tab-title badge. |

## Contracts

1. **Catalogues (`SL.D`)**: roles and role order, prices, models, providers, role models, modes, rules, tests presets, trust files,
   MCP servers, skills, shortcuts, config layers, schedule, the command spec, slash commands, prompt layers. `SL.D.extra` carries
   the richer sections used by Settings, Tools and the workspace. Every field the code reads is a `D.<name>` or `X.<name>` in the
   files above. A field that has not arrived reads as its empty shape.
2. **Sessions (`SL.sessions`, `Session`)**: `list`, `active`, `get`, `activate`, `needs`, `recorded`, and the `Session` fields
   `id name kind meta roster log wt vt widx idx wm m ui replay hist` (`roster`: the agent tree, `{id, parent, depth, name, work, model, isolation, external, spawn}` in tree order). Events enter only through `Session.add`;
   `{t, k, ...fields}` with `t` in session seconds and `k` one of the kinds listed in `30-model.js`
   (`internal/web/wire/events.go` has their fields).
3. **Actions (`SL.act.*`)**: the names are used by the renderers, the palette and the keyboard. A result is `{ok, why}` where an
   action can refuse, and `done` (a promise of the API result) where it sent a request. The `action` bus event follows every call.
4. **Workspace (`SL.ws`, `SL.fileOwner`)**: `info`, `setAt`, `textAt`, `touches`, `statusOf`, `blame`, `hunks`, `counts`, `rows`,
   `liveFile`, `pending`, `filesFrom`, `lines`, with `ops` (restore, hunk revert, accept) and `merge` for the requests the screens make.
5. **Runner**: `SL.runner.buildRequest` builds the request for a command from its form state and `createRun` drives one run; the
   server answers with a run id and streams `out` and `err` lines and a result. A line is `{k, t}`.
6. **Time**: the world clock advances one second per wall second for every session; live, the view clock is the world clock, and
   in a replay it runs at the replay's speed (`20-clock.js`). The server's events carry their own `t`; the reducer and the clocks do
   not depend on where the events come from.

Text that came from a tool, a file or a model is data: it reaches the page through `U.esc` (`00-util.js`) or `textContent`,
never as markup. Every string the API returns follows that rule.
