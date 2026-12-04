package session

import "github.com/anemos-labs/sleipnir/internal/sandbox"

// GitEnv is what the session's git mode adds to the environment of its commands, for the tests that run git themselves.
func (s *Session) GitEnv() []string { return s.git.external() }

// SetSandboxSpec makes the session's options name a sandbox, for the tests of what the session passes on (no container starts).
func (s *Session) SetSandboxSpec(sp sandbox.Spec) { s.opts.Sandbox = sp }
