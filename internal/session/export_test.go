package session

// TrustWrite is trustWrite, for the tests of package session_test: what the session calls before it writes instruction files, and
// the renewal it calls with the files once they are written.
func (s *Session) TrustWrite() func(paths []string, by string) { return s.trustWrite() }

// LockForTest takes the lock of the session directory dir as a running session holds it, for the tests of package session_test.
func LockForTest(dir string) (unlock func(), err error) { return lockDir(dir) }

// AddServiceSpendForTest records spend that is no agent's (a goal's judge, the memory's embeddings), for the tests of package
// session_test.
func (s *Session) AddServiceSpendForTest(usd float64) {
	s.mu.Lock()
	s.judgeUSD += usd
	s.mu.Unlock()
}
