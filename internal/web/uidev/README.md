# Development aids of the web page

The page in `internal/web/ui` is the one `sleipnir web` serves: plain files, embedded in the binary, wired to the HTTP API of the
server. There is no second, sample-data copy of it: every test drives the shipped files. This directory holds what the tests and the
parity inventory use and what is never shipped. `js-inventory.md` describes every module of the shipped page.

| File | What it is |
| --- | --- |
| `test/*.test.mjs` | The node tests (`node --test internal/web/uidev/test/*.test.mjs`). Most boot the shipped page on a fake DOM (`test/pagedom.mjs`) with the API answered by a route table and the event stream fed by the test; the rest load single modules (`test/harness.mjs`, `test/pages-harness.mjs`). |
| `test/fixtures/plugins.js` | A plugin catalogue in the shape of `GET /api/plugins`; `test/plugindata.mjs` answers the plugin routes from it in memory. |
| `test/*.browser.mjs` | Manual checks of the shipped page in a real Chromium over the DevTools protocol (`test/cdp.mjs`), against a running `sleipnir web`. Not run by CI. |
| `hooks-real.js` | Instrumentation a test driver injects before the page's own scripts run (`Page.addScriptToEvaluateOnNewDocument`): counters of timers, frames, listeners, observers and animations, `settle()`, `gc()`, and a signature of a session's model, exposed as `SL.test`. Never loaded by `index.html`. |
| `inventory.mjs` | Boots the shipped page on the fake DOM and writes what a person can reach on it (views, navigation, palette, slash commands, settings, the New session dialog, the run line) to `internal/parity/webui.json`, which the parity tests compare with the terminal (`sh scripts/gen-webui-inventory.sh`, `--check` in CI). |

## Load order

The shipped page loads `00-namespace.js`, `00-util.js`, `api.js`, `11-data-live.js`, `20-clock.js`, `30-model.js`,
`50-sessions.js`, `60-actions.js` and `live.js`, then the views in the order `index.html` lists them, and `99-app.js` last. A module
reads another module's namespace when it is evaluated (`const D = SL.D`), so a file loads after the files whose namespaces it reads.
