package system

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// sshKeysFile is where an account's SSH keys are kept: sshd_config's
// AuthorizedKeysFile, /etc/ssh/keys/%u.
func (h *Host) sshKeysFile(name string) (string, error) {
	if h.SSHKeysDir == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return "", fmt.Errorf("can't keep SSH keys for the account %q", name)
	}
	return filepath.Join(h.SSHKeysDir, name), nil
}

func (h *Host) SSHKeys(name string) ([]string, error) {
	path, err := h.sshKeysFile(name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

func (h *Host) SetSSHKeys(name string, lines []string) error {
	path, err := h.sshKeysFile(name)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	// sshd reads the file as the person signing in, so everyone may
	// read it; only root may change it.
	if err := os.MkdirAll(h.SSHKeysDir, 0o755); err != nil {
		return err
	}
	text := "# " + name + "'s SSH keys. Change them with: ut ssh-keys\n" + strings.Join(lines, "\n") + "\n"
	tmp := path + ".new"
	if err := writeFileSync(tmp, []byte(text), 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
