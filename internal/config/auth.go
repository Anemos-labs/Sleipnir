package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/harden"
)

// Stored keys. `sleipnir login` keeps a provider's API key in ~/.sleipnir/auth.json (mode 0600), the way opencode and pi keep theirs, so that
// a person pastes it once. The file maps the key's environment variable (HEIMDALLM_API_KEY) to its value, so that a provider defined in
// the configuration with its own api_key_env is found the same way. At start the keys are handed to harden.Provide: they are held in the
// harness's memory, an environment variable of the same name wins (also one that harden.MoveKeys has already taken out of the environment),
// and no command a tool runs can see them.

// AuthPath is the file of stored keys under home.
func AuthPath(home string) string { return filepath.Join(home, ".sleipnir", "auth.json") }

// StoredKeys reads the file. A missing file holds none.
func StoredKeys(home string) (map[string]string, error) {
	b, err := os.ReadFile(AuthPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, errors.New(AuthPath(home) + " is not a JSON object of name to key: fix or delete it")
	}
	return m, nil
}

// LoadStoredKeys hands every stored key to harden.Provide, which keeps the key of the environment where there is one. A file that cannot be read is reported and skipped, never fatal.
func LoadStoredKeys(home string) error {
	m, err := StoredKeys(home)
	for name, v := range m {
		harden.Provide(name, strings.TrimSpace(v))
	}
	return err
}

// SaveStoredKey adds or replaces one key, atomically, readable by the user only; an empty value removes it, and the
// key stored under the variable's former name (harden.FormerName) with it.
func SaveStoredKey(home, name, value string) error {
	if !filepath.IsAbs(home) {
		// with no home directory the path would be relative, and the key would be written into whatever directory this runs in
		return errors.New("the home directory is not known: the key is not saved (set HOME)")
	}
	m, err := StoredKeys(home)
	if err != nil {
		return err
	}
	if m == nil {
		m = map[string]string{}
	}
	if value == "" { // removing a key removes it under its former name too (harden.FormerName)
		delete(m, name)
		if was := harden.FormerName(name); was != "" {
			delete(m, was)
		}
	} else {
		m[name] = strings.TrimSpace(value)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	path := AuthPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".auth-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
