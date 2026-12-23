package core_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func sshKeyLine(t *testing.T, comment string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	str := func(b []byte) []byte { return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...) }
	blob := append(str([]byte("ssh-ed25519")), str(pub)...)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " " + comment
}

func TestSSHKeys(t *testing.T) {
	sys := system.NewFake() // has ada
	e := newEngine(t, sys, "", policy)
	ada := core.Actor{Actor: journal.Actor{UID: 1001, User: "ada", Kind: "person"}}
	laptop, phone := sshKeyLine(t, "ada@laptop"), sshKeyLine(t, "ada@phone")
	add := func(key string) map[string]string { return map[string]string{"name": "ada", "public-key": key} }

	wantText(t, wantOK(t, call(e, ada, "ssh-keys list", map[string]string{"name": "ada"})), "No SSH keys can sign in as ada")

	// A key is a way in: someone else, or the agent, needs an
	// administrator.
	wantErr(t, call(e, alice, "ssh-keys add", add(laptop)), protocol.ErrApproval)
	wantErr(t, call(e, agent, "ssh-keys add", add(laptop)), protocol.ErrApproval)

	wantText(t, wantOK(t, call(e, ada, "ssh-keys add", add(laptop))), "Let the key ada@laptop (SHA256:", "sign in as ada over SSH")
	wantText(t, wantOK(t, call(e, ada, "ssh-keys add", add(laptop))), "can already sign in")
	wantText(t, wantOK(t, call(e, root, "ssh-keys add", add(laptop+"\n"+phone))), "ada@phone")
	if lines, _ := sys.SSHKeys("ada"); len(lines) != 2 || lines[0] != laptop || lines[1] != phone {
		t.Fatalf("keys %q", lines)
	}
	wantText(t, wantOK(t, call(e, ada, "ssh-keys list", map[string]string{"name": "ada"})), "ada@laptop", "ada@phone")

	// Not a key; the error doesn't quote it.
	resp := wantErr(t, call(e, ada, "ssh-keys add", add("ssh-ed25519 secret-looking")), protocol.ErrUsage)
	if strings.Contains(resp.Error.Message, "secret-looking") {
		t.Fatalf("the error quotes the input: %s", resp.Error.Message)
	}

	// Remove by comment or fingerprint; undo puts it back.
	resp = wantOK(t, call(e, ada, "ssh-keys remove", map[string]string{"name": "ada", "key": "ada@phone"}))
	wantText(t, resp, "Stopped the key ada@phone")
	wantErr(t, call(e, ada, "ssh-keys remove", map[string]string{"name": "ada", "key": "ada@phone"}), protocol.ErrNotFound)
	wantOK(t, call(e, root, "undo", map[string]string{"change": fmt.Sprint(resp.Change.ID)}))
	if lines, _ := sys.SSHKeys("ada"); len(lines) != 2 {
		t.Fatalf("after undo: %q", lines)
	}

	// Deleting the account deletes its keys; undoing that restores them.
	// ~/.ssh/authorized_keys is read only if its owner, or an
	// administrator, turns it on: any program of theirs can write it.
	ada1 := map[string]string{"name": "ada"}
	wantErr(t, call(e, agent, "ssh-keys allow-home-file", ada1), protocol.ErrApproval)
	wantErr(t, call(e, alice, "ssh-keys allow-home-file", ada1), protocol.ErrApproval)
	wantText(t, wantOK(t, call(e, ada, "ssh-keys allow-home-file", ada1)), "/home/ada/.ssh/authorized_keys", "without asking")
	if path, _ := sys.SSHHomeFile("ada"); path != "/home/ada/.ssh/authorized_keys" {
		t.Fatalf("home file %q", path)
	}
	wantText(t, wantOK(t, call(e, ada, "ssh-keys list", ada1)), "So can the keys in /home/ada/.ssh/authorized_keys")
	wantText(t, wantOK(t, call(e, ada, "ssh-keys allow-home-file", ada1)), "can already sign in")
	wantText(t, wantOK(t, call(e, ada, "ssh-keys ignore-home-file", ada1)), "Stopped reading ada's SSH keys")
	if path, _ := sys.SSHHomeFile("ada"); path != "" {
		t.Fatalf("home file %q after turning it off", path)
	}

	wantOK(t, call(e, root, "user add", map[string]string{"name": "bea", "password": "bea password 1"}))
	wantOK(t, call(e, root, "ssh-keys add", map[string]string{"name": "bea", "public-key": laptop}))
	wantOK(t, call(e, root, "ssh-keys allow-home-file", map[string]string{"name": "bea"}))
	resp = wantOK(t, call(e, root, "user delete", map[string]string{"name": "bea"}))
	if lines, _ := sys.SSHKeys("bea"); len(lines) != 0 {
		t.Fatalf("after delete: %q", lines)
	}
	if path, _ := sys.SSHHomeFile("bea"); path != "" {
		t.Fatalf("home file %q after delete", path)
	}
	wantOK(t, call(e, root, "undo", map[string]string{"change": fmt.Sprint(resp.Change.ID)}))
	if lines, _ := sys.SSHKeys("bea"); len(lines) != 1 {
		t.Fatalf("after undoing the delete: %q", lines)
	}
	if path, _ := sys.SSHHomeFile("bea"); path == "" {
		t.Fatal("the home file wasn't restored")
	}
}
