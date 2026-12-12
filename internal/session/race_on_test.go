//go:build race

package session_test

// raceEnabled says the tests run under the race detector, which slows them several times over: a test of how long something takes
// is left to the runs without it.
const raceEnabled = true
