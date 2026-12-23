package core_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func dumpKey(t *testing.T) (public, private string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	priv, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}))
}

func TestCrashDumps(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	public, private := dumpKey(t)
	on := map[string]string{"public-key": public}
	fp := system.DumpKeyFingerprint(public)

	wantText(t, wantOK(t, call(e, alice, "crash-dumps status", nil)), "Crash dumps are off")

	// A dump holds what was in memory, keys included: security-sensitive,
	// so the agent asks first and people need an administrator.
	wantErr(t, call(e, alice, "crash-dumps on", on), protocol.ErrApproval)
	wantErr(t, call(e, agent, "crash-dumps on", on), protocol.ErrApproval)

	// Only a public key; the error doesn't repeat what was given, and a
	// private key is refused whatever the client.
	for _, bad := range []string{private, strings.Replace(public, "PUBLIC", "CERTIFICATE", -1)} {
		resp := wantErr(t, call(e, root, "crash-dumps on", map[string]string{"public-key": bad}), protocol.ErrUsage)
		if strings.Contains(resp.Error.Message, "BEGIN") || strings.Contains(resp.Error.Message, "MII") {
			t.Fatalf("the error quotes the key: %s", resp.Error.Message)
		}
	}
	wantText(t, wantErr(t, call(e, root, "crash-dumps on", map[string]string{"public-key": private}), protocol.ErrUsage),
		"holds a private key")

	wantText(t, wantOK(t, call(e, root, "crash-dumps on", on)), "Turned on crash dumps, encrypted to the key "+fp, "decryptcore")
	if s, _ := sys.CrashDumps(); !s.On || s.PublicKey != public {
		t.Fatalf("after on: %+v", s)
	}
	wantText(t, wantOK(t, call(e, alice, "crash-dumps status", nil)), "encrypted to the key "+fp)
	wantText(t, wantOK(t, call(e, root, "crash-dumps on", on)), "already encrypted")

	// Undo turns them off again.
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if s, _ := sys.CrashDumps(); s.On {
		t.Fatalf("after undo: %+v", s)
	}
	wantText(t, wantOK(t, call(e, root, "crash-dumps off", nil)), "already off")

	// The preview shows the key's fingerprint, never the key.
	resp := wantOK(t, call(e, root, "crash-dumps on", on, dryRun))
	if strings.Contains(resp.Text, "BEGIN") || !strings.Contains(resp.Text, fp) {
		t.Fatalf("dry run:\n%s", resp.Text)
	}
}
