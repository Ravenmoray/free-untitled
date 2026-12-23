package system

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sshString(b []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
	return append(out, b...)
}

// testSSHKey makes an Ed25519 public key line, as ssh-keygen writes it.
func testSSHKey(t *testing.T, comment string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blob := append(sshString([]byte("ssh-ed25519")), sshString(pub)...)
	return strings.TrimSpace("ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " " + comment)
}

func rsaSSHKey(t *testing.T, bits int) string {
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	blob := append(sshString([]byte("ssh-rsa")), sshString([]byte{1, 0, 1})...)
	blob = append(blob, sshString(append([]byte{0}, k.N.Bytes()...))...)
	return "ssh-rsa " + base64.StdEncoding.EncodeToString(blob) + " old@laptop"
}

func TestParseSSHKey(t *testing.T) {
	line := testSSHKey(t, "ada@laptop")
	k, err := ParseSSHKey("  " + line + "\r")
	if err != nil || k.Type != "ssh-ed25519" || k.Comment != "ada@laptop" || k.Line != line ||
		!strings.HasPrefix(k.Fingerprint, "SHA256:") || len(k.Fingerprint) != 50 {
		t.Fatalf("%+v, %v", k, err)
	}
	if k, err := ParseSSHKey(rsaSSHKey(t, 2048)); err != nil || k.Type != "ssh-rsa" {
		t.Fatalf("RSA: %+v, %v", k, err)
	}
	f := strings.Fields(line)
	for name, bad := range map[string]string{
		"a short RSA key": rsaSSHKey(t, 1024),
		"options":         `command="rm -rf /" ` + line,
		"a DSA key":       "ssh-dss " + f[1],
		"the wrong type":  "ecdsa-sha2-nistp256 " + f[1],
		"not base64":      "ssh-ed25519 secret-looking!!",
		"a private key":   "-----BEGIN OPENSSH PRIVATE KEY-----",
		"nothing":         "",
	} {
		_, err := ParseSSHKey(bad)
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else if strings.Contains(err.Error(), "secret-looking") || strings.Contains(err.Error(), "rm -rf") {
			t.Errorf("%s: the error quotes the line: %v", name, err)
		}
	}

	keys, err := ParseSSHKeys("# my keys\n\n" + line + "\n" + testSSHKey(t, "") + "\n")
	if err != nil || len(keys) != 2 || keys[1].Label() != keys[1].Fingerprint {
		t.Fatalf("%+v, %v", keys, err)
	}
	if _, err := ParseSSHKeys(line + "\nnot a key\n"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("a bad line: %v", err)
	}
	if _, err := ParseSSHKeys("# nothing\n"); err == nil {
		t.Fatal("no keys was accepted")
	}
}

func TestHostSSHKeys(t *testing.T) {
	h := &Host{SSHKeysDir: filepath.Join(t.TempDir(), "etc/ssh/keys")}
	if lines, err := h.SSHKeys("ada"); err != nil || lines != nil {
		t.Fatalf("none: %q, %v", lines, err)
	}
	a, b := testSSHKey(t, "one"), testSSHKey(t, "two")
	if err := h.SetSSHKeys("ada", []string{a, b}); err != nil {
		t.Fatal(err)
	}
	if lines, err := h.SSHKeys("ada"); err != nil || len(lines) != 2 || lines[0] != a || lines[1] != b {
		t.Fatalf("%q, %v", lines, err)
	}
	// sshd reads it as the person signing in; only root writes it.
	for path, want := range map[string]os.FileMode{h.SSHKeysDir: 0o755 | os.ModeDir, filepath.Join(h.SSHKeysDir, "ada"): 0o644} {
		if fi, err := os.Stat(path); err != nil || fi.Mode() != want {
			t.Errorf("%s: %v, %v; want %v", path, fi.Mode(), err, want)
		}
	}
	if err := h.SetSSHKeys("ada", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.SSHKeysDir, "ada")); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	for _, name := range []string{"", ".", "..", "a/b"} {
		if err := h.SetSSHKeys(name, []string{a}); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestHostSSHHomeFile(t *testing.T) {
	dir := t.TempDir()
	h := &Host{SSHHomeKeysDir: filepath.Join(dir, "etc/ssh/home-keys")}
	if path, err := h.SSHHomeFile("ada"); err != nil || path != "" {
		t.Fatalf("off: %q, %v", path, err)
	}
	if err := h.SetSSHHomeFile("ada", "/home/ada/.ssh/authorized_keys"); err != nil {
		t.Fatal(err)
	}
	if path, err := h.SSHHomeFile("ada"); err != nil || path != "/home/ada/.ssh/authorized_keys" {
		t.Fatalf("on: %q, %v", path, err)
	}
	// A link, which sshd follows as the person signing in.
	if fi, err := os.Lstat(filepath.Join(h.SSHHomeKeysDir, "ada")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v, %v", fi, err)
	}
	if err := h.SetSSHHomeFile("ada", "relative/path"); err == nil {
		t.Fatal("a relative path was accepted")
	}
	if err := h.SetSSHHomeFile("ada", ""); err != nil {
		t.Fatal(err)
	}
	if path, _ := h.SSHHomeFile("ada"); path != "" {
		t.Fatalf("still on: %q", path)
	}
}
