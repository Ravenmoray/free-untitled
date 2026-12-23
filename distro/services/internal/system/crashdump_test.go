package system

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testDumpKeys makes an RSA key pair and returns the public key in PEM
// form, as openssl pkey -pubout writes it, and the private key.
func testDumpKeys(t *testing.T, bits int) (public, private string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}))
}

func TestCheckDumpKey(t *testing.T) {
	public, private := testDumpKeys(t, 2048)
	if got, err := CheckDumpKey("\n" + public + "\n"); err != nil || got != public {
		t.Fatalf("a good key: %q, %v", got, err)
	}
	if fp := DumpKeyFingerprint(public); !strings.HasPrefix(fp, "SHA256:") || len(fp) != 50 {
		t.Fatalf("fingerprint %q", fp)
	}

	short, _ := testDumpKeys(t, 1024)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ecDER}))
	for name, text := range map[string]string{
		"a private key": private, "a short key": short, "an EC key": ecPEM,
		"two keys": public + public, "not a key": "ssh-ed25519 AAAAC3Nza secret-looking-text",
		"nothing": "",
	} {
		_, err := CheckDumpKey(text)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		// An error never quotes what it was given.
		if strings.Contains(err.Error(), "secret-looking") || strings.Contains(err.Error(), "BEGIN") {
			t.Errorf("%s: the error quotes the input: %v", name, err)
		}
	}
}

func newDumpHost(t *testing.T) (*Host, string) {
	t.Helper()
	h, dir := newRegionHost(t)
	h.DumpKey = filepath.Join(dir, "etc/dumpon/public-key.pem")
	os.WriteFile(h.RCConf, []byte("hostname=\"untitled\"\ndumpdev=\"NO\"\n"), 0o644)
	// Stand-ins for service(8) and dumpon(8) that log how they're run.
	// Without a swap partition, which the file noswap stands for, the
	// rc script fails as the real one does.
	log := filepath.Join(dir, "commands.log")
	for name, script := range map[string]string{
		"service": `#!/bin/sh
echo "service $*" >> ` + log + `
if [ -e ` + filepath.Join(dir, "noswap") + ` ]; then echo "No suitable dump device was found." >&2; exit 1; fi
`,
		"dumpon": `#!/bin/sh
echo "dumpon $*" >> ` + log + `
`,
	} {
		path := filepath.Join(dir, "bin", name)
		os.WriteFile(path, []byte(script), 0o755)
	}
	return h, dir
}

func TestHostCrashDumps(t *testing.T) {
	h, dir := newDumpHost(t)
	public, _ := testDumpKeys(t, 2048)
	log := func() string { b, _ := os.ReadFile(filepath.Join(dir, "commands.log")); return string(b) }

	if s, err := h.CrashDumps(); err != nil || s.On {
		t.Fatalf("dumpdev=NO: %+v, %v; want off", s, err)
	}
	if err := h.SetCrashDumps(public); err != nil {
		t.Fatal(err)
	}
	if s, err := h.CrashDumps(); err != nil || !s.On || s.PublicKey != public {
		t.Fatalf("after turning on: %+v, %v", s, err)
	}
	if flags, _, _ := h.RCGet("dumpon_flags"); flags != "-k "+h.DumpKey {
		t.Fatalf("dumpon_flags %q", flags)
	}
	if dev, _, _ := h.RCGet("dumpdev"); dev != "AUTO" {
		t.Fatalf("dumpdev %q", dev)
	}
	if !strings.Contains(log(), "service dumpon start") {
		t.Fatalf("dumpon wasn't started:\n%s", log())
	}

	if err := h.SetCrashDumps(""); err != nil {
		t.Fatal(err)
	}
	if s, err := h.CrashDumps(); err != nil || s.On {
		t.Fatalf("after turning off: %+v, %v", s, err)
	}
	if _, err := os.Stat(h.DumpKey); !os.IsNotExist(err) {
		t.Fatalf("the key is still there: %v", err)
	}
	if _, set, _ := h.RCGet("dumpon_flags"); set {
		t.Fatal("dumpon_flags is still set")
	}
	if !strings.Contains(log(), "dumpon off") {
		t.Fatalf("the running kernel still saves dumps:\n%s", log())
	}

	// Without a swap partition nothing changes, and the error says why.
	os.WriteFile(filepath.Join(dir, "noswap"), nil, 0o644)
	if err := h.SetCrashDumps(public); err != ErrNoDumpDevice {
		t.Fatalf("without swap: %v", err)
	}
	if dev, _, _ := h.RCGet("dumpdev"); dev != "NO" {
		t.Fatalf("dumpdev %q after the failure", dev)
	}
	// As /etc/defaults/rc.conf has it, which sysrc reads too: an empty
	// value isn't written back.
	os.WriteFile(h.RCConf, []byte("dumpdev=\"NO\"\ndumpon_flags=\"\"\n"), 0o644)
	if err := h.SetCrashDumps(public); err != ErrNoDumpDevice {
		t.Fatalf("without swap: %v", err)
	}
	if b, _ := os.ReadFile(h.RCConf); strings.Contains(string(b), "dumpon_flags") {
		t.Fatalf("rc.conf after the failure:\n%s", b)
	}
	if _, set, _ := h.RCGet("dumpon_flags"); set {
		t.Fatal("dumpon_flags set after the failure")
	}
	if _, err := os.Stat(h.DumpKey); !os.IsNotExist(err) {
		t.Fatalf("the key was left behind: %v", err)
	}

	// Dumps someone turned on by hand without a key are on, unencrypted.
	os.WriteFile(h.RCConf, []byte("dumpdev=\"AUTO\"\n"), 0o644)
	if s, err := h.CrashDumps(); err != nil || !s.On || s.PublicKey != "" {
		t.Fatalf("unencrypted: %+v, %v", s, err)
	}
}
