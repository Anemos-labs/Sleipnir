# Capabilities and limitations

Sleipnir provides interactive chat, child agents in an agent tree, standing goals,
file, shell and browser tools, permission rules, GitHub access modes, checkpoints,
resumable session logs, memory across sessions, scheduled goals, deep research,
deep scans, penetration tests, MCP, ACP, skills, hooks, and trajectory export.
`sleipnir web` serves the same sessions in a browser.

## Limitations

- Cache reuse varies by endpoint and request structure. Simulations and mock
  providers do not establish production hit rates or cost savings.
- ChatGPT subscription requests have a different feature set from API-key
  requests. Model availability comes from the signed-in account.
- A zero dollar total can mean no price is configured. Subscription quota usage
  is not measured in API dollars.
- A resumed session continues the main agent from its newest snapshot. During a
  turn a snapshot is taken between tool batches, at most once a minute, so a killed
  process loses the work since the last one. Child agents come back idle with their
  conversations; one that was working when the session stopped comes back cancelled
  until its parent sends it the work again. Interrupted checkout writes with
  ambiguous file state require manual reconciliation.
- A child's merge is per file and per line: changes that merge cleanly can still
  be wrong together, so the parent verifies the merged result. An external ACP
  agent's own commands are outside Sleipnir's view; only the permission and file
  requests it makes through the protocol are judged.
- Several command-analysis paths and tests assume POSIX behavior. Windows support is
  incomplete; see `scripts/windows-excluded.txt`.
- Verification depends on the command run. A passing
  command is evidence for what it checks, not proof of the entire objective.
- The browser interface runs on the machine that runs the sessions and listens on loopback only; reaching it from another
  machine needs an SSH forward. A model provider is signed in on a terminal, not in the page. A page that is closed does not stop the sessions: they run until the server
  stops, and a question nobody answers is refused after the grace period.
- Automatic shared-context refresh is not implemented. A tool that ignores
  cancellation needs to exit, or the process must be restarted and explicitly resumed.
- GitHub delivery requires an authenticated `gh` executable and full GitHub access
  (`--git github`); the default, `local`, publishes nothing. Closing the browser
  leaves the local controller running; stopping the process requires explicit resume.

[Roadmap](ROADMAP.md) · [Validation](VALIDATION.md)
