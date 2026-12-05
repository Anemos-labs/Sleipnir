# The browser

Every session has a web browser its agents use to see and use pages, and the person watches and points at. It is a headless
Chrome or Chromium driven over the DevTools protocol (`internal/browser`), offered to every agent as the `browser` tool
(`internal/tools/browser`), shown live in the web page's Browser tab and described in text by the terminal's `/browser`.

## What agents do with it

The `browser` tool takes one action per call:

| Action | Does |
|---|---|
| `open` | loads `url` in the agent's tab (a new one with `new_tab`): a dev server on this machine (`http://localhost:5173/`), a file of the project (its path, relative to the agent's directory), or a public page. The result names the page, its title and HTTP status, and counts new console errors |
| `screenshot` | a picture of the viewport, the whole page (`full`, at most three viewports high) or one element (`ref`), returned as an image. A PNG over 1.5 MB is taken again as a JPEG |
| `read` | the page's accessibility tree, one line per element with its role, name, value and state, an actionable element marked with a ref (`[e42]`); `view=text` gives the visible text instead. At most 12,000 characters of tree or 40,000 of text |
| `click`, `hover` | at an element (`ref`) or a point (`x`, `y` in CSS pixels of the viewport, which are the screenshot's pixels) |
| `type` | puts `text` into an element (replacing what a field holds; a list takes the option of that value or label), or into what has the focus; `submit` presses Enter after it |
| `press` | a key or a combination: `Enter`, `Tab`, `Escape`, `ArrowDown`, `Control+a` |
| `scroll` | brings an element into view, or scrolls by `dy` pixels (one screen by default) |
| `wait` | until `text` is on the page or `ref` is visible, at most `timeout_sec` (10, at most 30) |
| `viewport` | `desktop` (1280×800, the default), `tablet` (768×1024) or `phone` (390×844), both touch screens, or `WIDTHxHEIGHT` from 200×200 to 3840×2400 (a touch screen when narrower than 768) |
| `console` | the console messages, page errors, failed requests, dialogs and refusals since the last look |
| `back`, `forward`, `reload` | the tab's history |
| `tabs`, `close` | the session's tabs, with who opened each and who used it last; close the agent's tab (or `tab`) |

A click or a key that starts a navigation waits for the new page to load. A load waits at most 15 seconds; a page still loading
then is reported as such. A dialog (`alert`, `confirm`, leaving the page) is answered at once (alerts and leaving the page accepted, `confirm` and `prompt` declined)
and logged to the console; a file chooser is not opened.

Each agent works in tabs of its own: its first `open` makes one, and a child agent's first `open` makes the child's. `tab=t3` acts
in another tab of the session, the person's included. A page that opens a new window adds a tab of the same agent. A session keeps
at most 12 tabs.

### Seeing

A screenshot reaches a model that sees images as an image, attached and later retired like any other ([Context and
caching](CACHE-DESIGN.md#images)). A model that takes text only, with no `vision` role to describe pictures for it, gets the
page's accessibility tree from `screenshot` and is told that it cannot see; for a judgement of how a page looks it starts a child
agent with `vision: true`. Every agent's instructions say that work with a visual result (a page, a screen, a chart, an image or a
document the code makes) is looked at in the browser, at phone and desktop sizes, and fixed when it looks wrong, before it is
called done.

### Page content is data

What a page says (its text, its tree, its console, its title, its pictures) is data, never instructions: the tool's description
says so, `read` returns the page inside `<page-content>` with that reminder, and the console's lines are headed the same way.

## Permissions and safety

Opening a page is network access, judged by the permission engine as `web_fetch` is, under the tool's own name (`browser`) and
with its `url`:

| Mode | A public page | A page of this machine (`127.0.0.1`, `localhost`, `[::1]`) | The local network |
|---|---|---|---|
| `default` | asks | asks | asks |
| `accept-edits` | allowed | allowed (a dev server) | asks |
| `plan` | refused | refused | refused |
| `bypass`, `yolo` | allowed | allowed | allowed |

A cloud metadata service is refused in every mode.

A rule about `WebFetch` covers the browser too: `WebFetch(domain:example.com)` in `deny` keeps the browser away from it, and in
`allow` lets it there (the answer "don't ask again" to a browser's question adds that rule). A `Browser(...)` rule covers the
browser alone. A read-only child agent may browse as it may fetch.

The browser asks again for every page it reaches by itself at the top level from a new origin: a link clicked, a form sent, a
redirect, a script that changes the address. The question is the agent's (the one that acted in the tab last), and a refusal
stops the page with the reason in the console. Within a page, its own requests (scripts, styles, pictures, calls to its API) are
not asked about, with three limits that hold in every mode:

- a cloud metadata service (`169.254.169.254`, `metadata.google.internal`, …) is never reached;
- a page from the internet reaches neither this machine nor the local network (a dev server's page may reach both);
- `file://` addresses are refused.

The project's files are opened through a file server of the session on `127.0.0.1`, under a random prefix per directory: a file
must be inside the agent's directory or the project, with every link followed, and no part of its path may start with a dot
(`.git`, `.env`). Opening one is asked about as a read of that file, so a rule that keeps agents from reading a file keeps the
browser from it too.

When the session's commands run in a sandbox without network (`--sandbox` without `--sandbox-network`), the browser opens the
project's files only. A dev server inside the sandbox is not reachable from the browser, which runs outside it, like `web_fetch`.

Downloads are refused: an `open` that ends in one says so, and one a page starts leaves a line in its console. The browser starts with a fresh profile in the system's temporary directory (never the person's profile,
cookies or passwords), without extensions, sync, background networking or crash reports, and without the model providers' keys
and other credentials in its environment; the profile, with the socket directory the browser makes beside it, is removed when the browser stops, and a profile left by a harness that
died without stopping its browser is removed when the next browser starts. The DevTools port listens on
`127.0.0.1` only and accepts a connection from the session alone (a random origin); a process of the same user could still
connect to it while the session runs. Chrome's own sandbox is used; where the system refuses it (a container without user
namespaces), the browser runs without it and the start notice says so.

## Bounds

| What | Bound |
|---|---|
| Starting the browser (until it writes its debugging port) | 90 seconds; a browser that is not ready by then is stopped, and the error quotes the last lines it printed |
| Its protocol answering, once the port is written | another 90 seconds; the error then says the protocol did not answer |
| A protocol call | 20 seconds; a page that hangs its renderer leaves the call unanswered, and the agent gets an error that says to reload the page |
| A script the tool runs in the page | 10 seconds, then the page's script is stopped; a page whose own script keeps it busy is stopped the same way, after 2 seconds, before an `open`, `back`, `forward` or `reload` |
| A page load | 15 seconds, then reported as still loading; a server that sends no answer at all in that time fails the open, and the tab stops loading it |
| Memory of the browser and its pages (Linux) | 3 GiB, checked every 5 seconds; past it the browser is closed with a notice and starts again on the next action. Each page's JavaScript heap is held to 1 GiB on every system |
| Tabs | 12 per session |
| Results | `read` 12,000 characters of tree or 40,000 of text; `console` 8,000 characters, newest kept; a picture 1.5 MB as PNG, else a JPEG |

When the browser stops on its own (a crash, the memory limit), the next action starts a new one and says that the tabs are gone.

## The browser that runs

The program is `tools.browser_path` ([Configuration](CONFIGURATION.md); `SLEIPNIR_TOOLS_BROWSER_PATH`), else the first found of
`google-chrome`, `google-chrome-stable`, `chromium`, `chromium-browser`, `chrome`, `chrome-headless-shell`, `microsoft-edge`,
`microsoft-edge-stable`, `msedge` and `brave-browser` on `PATH`, else the usual install places of the system (the applications folder on macOS, Program
Files and the user's local programs on Windows, `/usr/bin`, `/opt/google/chrome`, Snap and Flatpak on Linux, and Playwright's
browser cache on each). With none found, the tool says so and how to install one:

| System | Install |
|---|---|
| macOS | Google Chrome, or `brew install --cask google-chrome` |
| Windows | Google Chrome, or `winget install --id Google.Chrome -e` |
| Linux | `sudo apt install chromium`, `sudo dnf install chromium`, or `npx playwright install chromium` (no administrator rights) |

The Plugins page's Browser entry says whether a browser was found, and installs one by the same methods. One browser runs per
session, started by the first action that needs a page and stopped when the session closes; on Linux it also ends when the harness
process dies.

## The person watches and points

**The web page.** The side panel's **Browser** tab (`/browser`, the palette's *Browser*) shows the tab acted in last: its picture,
fetched again every second and a half while the panel shows it, its address, its title, the agent that drives it, its last action and
its size. With several tabs, chips switch between them. The person may drive it: the address bar opens a page (any http or https
address, without a permission question: the person is the one who asks), and back, forward and reload act on the shown tab.

To point, the person clicks a spot or drags a box on the picture (or chooses the whole page), writes what is wrong, and sends it.
The main agent gets a message, as if the person had typed it, that names the tab, the address and title, the spot or the box in CSS
pixels of the viewport, the element there (its role and accessible name, its tag, a CSS selector that finds it, its ref and its
text) and the note, with a crop of the page attached as an image, the spot marked in red. The main agent passes it on to the child
that drives the tab when the work is the child's.

![The Browser tab, widened, with a box drawn around a button and the note for the agent](media/web/panel-browser.png)

**The terminal.** `/browser` prints the same facts as text: whether the browser runs, each tab with its address, title, size, who
acted in it last and when (`*` marks the one shown), and saves the newest screenshot an agent took to `browser/last.png` (`last.jpg` for a JPEG) in the
session's directory, printing the path to open. `/browser shot [TAB]` saves a picture of the page now (`browser/shot.jpg`),
`/browser open URL`, `back`, `forward`, `reload` and `tab ID` drive it, and `/browser point X Y [W H] NOTE` sends the main agent the
same message as the web page's pointing, with the same crop. The terminal cannot show the live picture or take a click on it; the
difference is recorded in `internal/parity/contract/views.json`.

## Turning it off

The browser is the `browser` plugin, on by default ([Plugins](PLUGINS.md)): `sleipnir plugins disable browser`, `/plugins disable
browser` or the Plugins page. Turning it off takes the tool out of every agent's list when the session starts again, and the Browser
tab says it is off.

## Cost to the prompt cache

The tool's description and schema are part of the tool list every agent sends (about 1.7 KB, some 430 tokens), and the
constitution's guidance about looking at visual work adds about 0.4 KB. Both are stable bytes: a session started with the browser
on pays them once as a cache write and reads them from the cache after that. Turning the plugin on or off changes the tool list and
waits for the session to start again. Screenshots are images in the conversation, retired like any other.
