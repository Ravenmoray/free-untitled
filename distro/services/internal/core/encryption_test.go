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
			{Name: "zroot/srv/vault", Mountpoint: "/srv/vault", Root: "zroot/srv/vault", Unlocked: true},
			{Name: "zroot/backup", Mountpoint: "none", Root: "zroot/backup"},
		},
	})
	resp = wantOK(t, call(e, alice, "encryption status", nil))
	for _, want := range []string{
		"The startup disk is encrypted: GELI protects ada0p4,",
		"Home folders:\n  ada              not encrypted\n",
		"Other encrypted folders:\n  /srv/vault                   unlocked\n  zroot/backup                 locked\n",
		"Swap is encrypted.",
	} {
		if !strings.Contains(resp.Text, want) {
			t.Fatalf("want %q in:\n%s", want, resp.Text)
		}
	}
	// A home folder is listed once, under its owner.
	if strings.Contains(resp.Text, "/home/ada") {
		t.Fatalf("home folder listed twice:\n%s", resp.Text)
	}

	sys.SetEncryption(system.Encryption{Pool: "zroot", Devices: []string{"/dev/ada0p4.eli", "/dev/ada1p4"}})
	resp = wantOK(t, call(e, alice, "encryption status", nil))
	if !strings.Contains(resp.Text, "Only part of the startup disk is encrypted: GELI protects ada0p4, but not ada1p4.") {
		t.Fatalf("mixed:\n%s", resp.Text)
	}
}
