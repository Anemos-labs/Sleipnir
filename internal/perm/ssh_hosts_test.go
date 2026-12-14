package perm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSSHHostListUseOnly(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".ssh")
	if err := os.WriteFile(filepath.Join(dir, "cloud-known-hosts"), []byte("hosts"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("id_rsa", filepath.Join(dir, "link-known-hosts")); err != nil {
		t.Fatal(err)
	}
	const file = "~/.ssh/cloud-known-hosts"
	const cmd = "ssh -o UserKnownHostsFile=" + file + " example.invalid true"
	runCases(t, f, []tc{
		{name: "normal approval", req: bash(cmd), want: "ask"},
		{name: "use", mode: ModeBypass, req: bash(cmd), want: "allow"},
		{name: "option after destination", mode: ModeYolo, req: bash("ssh -o UserKnownHostsFile=" + file + " example.invalid -oStrictHostKeyChecking=accept-new"), want: "deny"},
		{name: "remote flags", mode: ModeBypass, req: bash(cmd + " -v"), want: "allow"},
		{name: "batch", mode: ModeBypass, req: bash("ssh -p 22 -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=" + file + " example.invalid true"), want: "allow"},
		{name: "duplicate", mode: ModeYolo, req: bash(cmd + " " + file), want: "deny"},
		{name: "missing", mode: ModeYolo, req: bash("ssh -o UserKnownHostsFile=~/.ssh/missing-known-hosts example.invalid"), want: "deny"},
		{name: "attached", mode: ModeYolo, req: bash(`ssh -T -oUserKnownHostsFile="{home}/.ssh/cloud-known-hosts" example.invalid`), want: "allow"},
		{name: "explicit deny", mode: ModeYolo, deny: []string{"Read(~/.ssh/**)"}, req: bash(cmd), want: "deny"},
		{name: "read", mode: ModeYolo, req: read(file), want: "deny"},
		{name: "other use", mode: ModeYolo, req: bash(cmd + "; cat " + file), want: "deny"},
		{name: "redirect", mode: ModeYolo, req: bash(cmd + " > " + file), want: "deny"},
		{name: "private", mode: ModeYolo, req: bash("ssh -o UserKnownHostsFile=~/.ssh/id_rsa example.invalid"), want: "deny"},
		{name: "link", mode: ModeYolo, req: bash("ssh -o UserKnownHostsFile=~/.ssh/link-known-hosts example.invalid"), want: "deny"},
		{name: "argument", mode: ModeYolo, req: bash("ssh example.invalid -o UserKnownHostsFile=" + file), want: "deny"},
		{name: "other program", mode: ModeYolo, req: bash("other -o UserKnownHostsFile=" + file), want: "deny"},
		{name: "no automatic enrollment", mode: ModeYolo, req: bash("ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=" + file + " example.invalid"), want: "deny"},
	})
}
