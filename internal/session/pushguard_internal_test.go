package session

import "testing"

// The fork mode lets a push through only to the person's own account: the owner is read from the address as the transport sends it,
// so a path that climbs out of the person's account names the account it lands in.
func TestRemoteOwnerReadsTheAddressAsItIsSent(t *testing.T) {
	for addr, want := range map[string]string{
		"https://github.com/me/r.git":                 "me",
		"git@github.com:me/r.git":                     "me",
		"ssh://git@github.com/me/r":                   "me",
		"https://github.com/me/../them/r.git":         "them",
		"https://github.com/me/%2e%2e/them/r.git":     "them",
		"git@github.com:me/../them/r.git":             "them",
		"https://github.com//me/r.git":                "me",
		"https://github.com/./me/r.git?x=../../other": "me",
	} {
		if got := remoteOwner(addr); got != want {
			t.Errorf("remoteOwner(%q) = %q, want %q", addr, got, want)
		}
	}
}
