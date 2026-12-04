# Recordings

Recordings illustrate specific sessions. They are not performance benchmarks or
evidence that the current interface has been visually checked.

| Files | Source |
| --- | --- |
| `media/chat.svg`, `media/agents.svg`, `media/cache.svg`, `media/fold.svg` and their PNG stills | Scripted terminal fixtures: `scripts/record-demo.sh` plays the scenes of `media/gallery.json` with a mock model; timing, cache events and costs are fixture data |
| `media/web/*.png` | Screenshots of the web page: `scripts/web-shots.mjs` drives `sleipnir web --fixture` (a mock model, the same sessions every time) in Playwright's Chromium |

`scripts/record-real.sh` records a real session in a real terminal: a real
model, real tools and real timing, with waits longer than `--max-gap` shortened.
Its scenarios are `chat` (a failing test fixed, then the stats and agents
pages), `first-run` (the same from no configuration: provider, key and model
chosen at the first start) and `agents` (the main agent starts one child agent
for each of three packages, and the agents page shows them at work). Real
recordings show the interface of the day they were taken, so none is kept in
the repository until it is retaken with the current one. The script makes
inference requests; read its options before running it.

For interface development, capture the current binary in a real terminal:

```sh
scripts/look.sh /tmp/login.png --key Down -- sleipnir login
node scripts/svg2png.mjs docs/media/chat.svg /tmp/chat.png --at 5
```

See [UX requirements](UX.md) and [manual acceptance checks](DOGFOOD.md).

## Scripted fixtures

These recordings use a mock model. Cache events, timing, and displayed costs are
fixture data.

<img src="media/chat.svg" alt="Scripted chat fixture" width="760">
<img src="media/agents.svg" alt="Scripted agents view fixture" width="760">
<img src="media/cache.svg" alt="Scripted cache fixture" width="760">
<img src="media/fold.svg" alt="Scripted compaction fixture" width="760">

## Web screenshots

`node scripts/web-shots.mjs` (`--only all,fanout,browser` picks scenarios)
rewrites `media/web/`: the conversation in the light and dark themes, a question,
the side panel's Agents, Changes and Browser tabs, a child's card with its own
children nested in it, Settings › Agents, the New session dialog, Plugins, and
the conversation and the Agents panel at phone width. Their sessions, costs and
timing are fixture data.
