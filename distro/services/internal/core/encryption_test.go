package core_test

import (
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func TestEncryptionStatus(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	resp := wantOK(t, call(e, alice, "encryption status", nil))
	for _, want := range []string{"startup disk isn't encrypted", "Swap (ada0p3) isn't encrypted"} {
		if !strings.Contains(resp.Text, want) {
			t.Fatalf("want %q in:\n%s", want, resp.Text)
		}
	}

	sys.SetEncryption(system.Encryption{
		Pool:    "zroot",
		Devices: []string{"/dev/ada0p4.eli"},
		Swap:    []string{"/dev/ada0p3.eli"},
		Datasets: []system.EncryptedDataset{
			{Name: "zroot/home/ada", Mountpoint: "/home/ada", Root: "zroot/home/ada", Unlocked: true},
			{Name: "zroot/home/bob", Mountpoint: "/home/bob", Root: "zroot/home/bob"},
		},
	})
	resp = wantOK(t, call(e, alice, "encryption status", nil))
	for _, want := range []string{
		"The startup disk is encrypted: GELI protects ada0p4,",
		"/home/ada                    unlocked",
		"/home/bob                    locked",
		"Swap is encrypted.",
	} {
		if !strings.Contains(resp.Text, want) {
			t.Fatalf("want %q in:\n%s", want, resp.Text)
		}
	}

	sys.SetEncryption(system.Encryption{Pool: "zroot", Devices: []string{"/dev/ada0p4.eli", "/dev/ada1p4"}})
	resp = wantOK(t, call(e, alice, "encryption status", nil))
	if !strings.Contains(resp.Text, "Only part of the startup disk is encrypted: GELI protects ada0p4, but not ada1p4.") {
		t.Fatalf("mixed:\n%s", resp.Text)
	}
}
