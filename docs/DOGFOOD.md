# Manual acceptance checks

Use a disposable project and an isolated Sleipnir home. A scripted endpoint is
useful for repeatable interaction checks; a real endpoint is needed for model
quality and cache validation.

| Workflow | Acceptance criteria |
|---|---|
| First run | Authentication choices are clear; local servers work without a key; failed login offers recovery |
| Ordinary task | Input remains editable; progress identifies the active operation; the final answer appears once |
| Standing goal | Plan and completion evidence are visible; missing work triggers continuation; pause interrupts promptly |
| Child agents | Working, queued and idle children are distinguishable; worktree merges and conflicts are reported; read-only children cannot write |
| Approvals | Requesting agent and full operation are readable; queued typing cannot approve; canceled requests disappear |
| Panels | Statistics update during work; opening and closing preserves chat and input; narrow screens can scroll |
| Checkpoints | Diff scope is clear; rewind restores files and informs the agent |
| Resume | Model, rules, and goal state are restored accurately; a session killed mid-turn continues from its newest snapshot; unsupported cases fail clearly |
| Browser | Agents' pages appear in the Browser tab and in `/browser`; pointing at a spot reaches the main agent with the element and a crop |
| GitHub access | `local` publishes nothing, `fork` pushes only to the person's fork, `github` follows the permission mode; the session's mode is visible in both interfaces |
| Endpoint failure | Retry status is useful; cancellation works; no partial answer is called complete |
| Terminal | Resize, color modes, paste, long output, and keyboard focus remain usable |

For each defect, retain the minimum reproducible case in a regression test.
Keep temporary session logs outside tracked files. Report provider, model,
platform, reproduction steps, expected result, and observed result in the issue
or change description.

[Testing](TESTING.md) · [Validation](VALIDATION.md)
