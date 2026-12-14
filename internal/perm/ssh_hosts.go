package perm

import (
	"os"
	"path"
	"regexp"
	"strings"
)

// markSSHHostList recognises one OpenSSH option before the destination. Never
// reinterpret remote arguments, other paths, or options with uncertain arity.
func markSSHHostList(uses []pathUse, args []string) {
	index, offset := -1, 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			// OpenSSH resumes local option parsing immediately after the host.
			// Decline that form rather than guessing where the remote command starts.
			if i+1 < len(args) && strings.HasPrefix(args[i+1], "-") {
				return
			}
			if index >= 0 && index < len(uses) {
				uses[index].hostList = true
			}
			return
		}
		if len(arg) == 2 && strings.Contains("46AaCfGgKkMNnqsTtVvXxYy", arg[1:]) {
			continue
		}
		if len(arg) == 2 && strings.Contains("pJlbiLDRW", arg[1:]) && i+1 < len(args) {
			i++
			offset += len(pathCandidates(args[i]))
			continue
		}
		if !strings.HasPrefix(arg, "-o") {
			return
		}
		opt := arg[2:]
		if opt == "" {
			i++
			if i == len(args) {
				return
			}
			opt = args[i]
		}
		key, value, ok := strings.Cut(opt, "=")
		if !ok || strings.ContainsAny(opt, " \t\r\n") {
			return
		}
		switch strings.ToLower(key) {
		case "userknownhostsfile":
			if index >= 0 || strings.ContainsAny(value, "*?[]%`,:;\\") {
				return
			}
			for j, p := range pathCandidates(args[i]) {
				if p == value && offset+j < len(uses) && uses[offset+j].raw == value {
					index = offset + j
				}
			}
		case "stricthostkeychecking":
			if !strings.EqualFold(value, "yes") {
				return
			}
		case "updatehostkeys":
			if !strings.EqualFold(value, "no") {
				return
			}
		case "batchmode", "connecttimeout", "serveraliveinterval", "serveralivecountmax", "identitiesonly", "loglevel":
		default:
			return
		}
		offset += len(pathCandidates(args[i]))
	}
}

var hostListName = regexp.MustCompile(`^(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*[-_.])?known[-_]hosts(?:[-_.][a-zA-Z0-9][a-zA-Z0-9_.-]*)?$`)

// sshHostList accepts only an existing regular host database immediately in
// this user's .ssh. Check the spelling and resolved location, not its contents.
func (rs *resolver) sshHostList(a access) bool {
	if a.invalid != "" || a.dynamic || a.lex == "" || path.Dir(a.lex) != rs.home+"/.ssh" || a.real != rs.homeReal+"/.ssh/"+path.Base(a.lex) || !hostListName.MatchString(path.Base(a.lex)) {
		return false
	}
	dir, err := os.OpenRoot(rs.home + "/.ssh")
	if err != nil {
		return false
	}
	defer dir.Close()
	fi, err := dir.Lstat(path.Base(a.lex))
	return err == nil && fi.Mode().IsRegular()
}
