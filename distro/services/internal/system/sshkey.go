package system

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// SSHKeys is the part of System that keeps the public keys people sign
// in over SSH with.  They're kept outside home folders, in a file per
// person that root owns, so a key sign-in works while an encrypted home
// folder is locked, and so only ut changes them: a program of theirs
// can't add a key behind their back.
type SSHKeys interface {
	// SSHKeys returns the lines of name's keys file, or nil if there's
	// none.
	SSHKeys(name string) ([]string, error)
	// SetSSHKeys replaces name's keys file with lines, or removes it
	// when lines is empty.
	SetSSHKeys(name string, lines []string) error
	// SSHHomeFile returns the file in name's home folder that sshd also
	// reads keys from, or "" when it reads none there, as by default.
	SSHHomeFile(name string) (string, error)
	// SetSSHHomeFile has sshd also read keys from path, a file in
	// name's home folder, or stops it when path is "".
	SetSSHHomeFile(name, path string) error
}

// SSHKey is a public key, as an authorized_keys line has it.
type SSHKey struct {
	Type    string `json:"type"`
	Comment string `json:"comment,omitempty"`
	// Fingerprint is as ssh-keygen -l shows it: SHA256:...
	Fingerprint string `json:"fingerprint"`
	// Line is the key as written in the keys file.
	Line string `json:"-"`
}

// Label names the key for people: its comment, or its fingerprint.
func (k SSHKey) Label() string {
	if k.Comment != "" {
		return k.Comment + " (" + k.Fingerprint + ")"
	}
	return k.Fingerprint
}

// sshKeyTypes are the key types OpenSSH accepts by default.
var sshKeyTypes = map[string]bool{
	"ssh-ed25519": true, "sk-ssh-ed25519@openssh.com": true,
	"ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true, "ecdsa-sha2-nistp521": true,
	"sk-ecdsa-sha2-nistp256@openssh.com": true,
	"ssh-rsa":                            true,
}

// ErrNotSSHKey is a line that isn't an SSH public key.
var ErrNotSSHKey = errors.New("not an SSH public key")

// ParseSSHKey reads one public key, as ssh-keygen writes it to a .pub
// file: type, key and an optional comment.  Lines with options before
// the key, such as command="...", aren't taken: what a key may do is
// the same for every key.  Its errors never quote the line.
func ParseSSHKey(line string) (SSHKey, error) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return SSHKey{}, ErrNotSSHKey
	}
	typ := f[0]
	if !sshKeyTypes[typ] {
		if strings.HasPrefix(typ, "ssh-") || strings.HasPrefix(typ, "ecdsa-") || strings.HasPrefix(typ, "sk-") {
			return SSHKey{}, fmt.Errorf("%s keys aren't accepted; use an Ed25519 key (ssh-keygen -t ed25519)", safeWord(typ))
		}
		return SSHKey{}, ErrNotSSHKey
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return SSHKey{}, ErrNotSSHKey
	}
	fields, err := sshStrings(blob)
	if err != nil || len(fields) == 0 || string(fields[0]) != typ {
		return SSHKey{}, ErrNotSSHKey
	}
	if typ == "ssh-rsa" {
		// e, then n.
		if len(fields) != 3 {
			return SSHKey{}, ErrNotSSHKey
		}
		if bits := new(big.Int).SetBytes(fields[2]).BitLen(); bits < 2048 {
			return SSHKey{}, fmt.Errorf("the RSA key has %d bits, fewer than the 2048 needed; use an Ed25519 key (ssh-keygen -t ed25519)", bits)
		}
	}
	sum := sha256.Sum256(blob)
	return SSHKey{
		Type:        typ,
		Comment:     strings.Join(f[2:], " "),
		Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]),
		Line:        strings.Join(f, " "),
	}, nil
}

// ParseSSHKeys reads the keys in a .pub or authorized_keys file, leaving
// out blank lines and comments.
func ParseSSHKeys(text string) ([]SSHKey, error) {
	var keys []SSHKey
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, err := ParseSSHKey(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, errors.New("there's no SSH public key in it")
	}
	return keys, nil
}

// sshStrings splits SSH wire format into its length-prefixed strings.
func sshStrings(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, ErrNotSSHKey
		}
		n := binary.BigEndian.Uint32(b)
		b = b[4:]
		if uint64(n) > uint64(len(b)) {
			return nil, ErrNotSSHKey
		}
		out = append(out, b[:n])
		b = b[n:]
	}
	return out, nil
}

// safeWord is a key type fit to repeat in a message.
func safeWord(s string) string {
	if len(s) > 40 || strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '-' || r == '@' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z')
	}) {
		return "Those"
	}
	return s
}
