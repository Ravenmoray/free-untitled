package core_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

const adaPW = "ada's password"

func homeState(t *testing.T, sys *system.Fake, name string) system.HomeState {
	t.Helper()
	users, _ := sys.Users()
	for _, u := range users {
		if u.Name == name {
			st, err := sys.HomeState(u)
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
	}
	t.Fatalf("no account %s", name)
	return system.HomeState{}
}

func wantText(t *testing.T, resp protocol.Response, parts ...string) {
	t.Helper()
	text := resp.Text
	if resp.Error != nil {
		text += resp.Error.Message + "\n" + resp.Error.Fix
	}
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Fatalf("want %q in:\n%s", p, text)
		}
	}
}

func TestEncryptHome(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	on := map[string]string{"name": "ada", "password": adaPW}

	// Encrypting is security-sensitive, even one's own home folder.
	wantErr(t, call(e, ada, "encryption on", on), protocol.ErrApproval)
	wantErr(t, call(e, agent, "encryption on", on), protocol.ErrApproval)

	resp := wantOK(t, call(e, root, "encryption on", on, dryRun))
	wantText(t, resp, "Encrypt ada's home folder with their password, and delete the unencrypted copy")
	if homeState(t, sys, "ada").Encrypted {
		t.Fatal("a dry run encrypted it")
	}

	// It can't be moved while it's in use, or without room for a copy.
	sys.SetSignedIn("ada", true)
	wantText(t, wantErr(t, call(e, root, "encryption on", on), protocol.ErrUsage),
		"ada is signed in or has programs running, so their home folder is in use", "another administrator's account")
	sys.SetSignedIn("ada", false)
	sys.SetHomeSpace(5<<30, 1<<30)
	wantText(t, wantErr(t, call(e, root, "encryption on", on), protocol.ErrUsage), "There isn't room")
	sys.SetHomeSpace(1<<20, 10<<30)

	// The key is the password ada signs in with, so it has to be that.
	wantText(t, wantErr(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": "not ada's password"}), protocol.ErrUsage),
		"That isn't ada's password, so nothing was changed.")
	wantErr(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": "short"}), protocol.ErrUsage)
	if homeState(t, sys, "ada").Encrypted {
		t.Fatal("a failed attempt encrypted it")
	}

	resp = wantOK(t, call(e, root, "encryption on", on))
	wantText(t, resp, "Encrypted ada's home folder.", "unlocks when ada signs in", "To undo it:")
	encrypted := resp.Change.ID
	if st := homeState(t, sys, "ada"); !st.Encrypted || st.Unlocked {
		t.Fatalf("after encrypting: %+v", st)
	}
	if sys.HomeKey("ada") != adaPW {
		t.Fatal("the key isn't the password")
	}
	hist := wantOK(t, call(e, root, "history", nil))
	if b, _ := json.Marshal(hist); strings.Contains(string(b), adaPW) {
		t.Fatal("the password is in history")
	}
	wantText(t, wantOK(t, call(e, alice, "encryption status", nil)), "ada              encrypted, locked")
	wantText(t, wantOK(t, call(e, alice, "user show", map[string]string{"name": "ada"})), "/home/ada (encrypted, locked)")
	wantText(t, wantOK(t, call(e, root, "encryption on", on)), "already encrypted")

	// A locked home folder can't take a new password: it couldn't open.
	newPW := map[string]string{"name": "ada", "password": "a new password"}
	wantText(t, wantErr(t, call(e, root, "user set-password", newPW), protocol.ErrUsage),
		"is locked", "encryption unlock ada")

	// People unlock their own; anyone else's needs an administrator.
	unlock := map[string]string{"name": "ada", "password": adaPW}
	wantErr(t, call(e, alice, "encryption unlock", unlock), protocol.ErrApproval)
	wantText(t, wantErr(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": "guess"}), protocol.ErrUsage),
		"That isn't ada's password, so nothing was changed.")
	wantOK(t, call(e, ada, "encryption unlock", unlock))
	if !homeState(t, sys, "ada").Unlocked {
		t.Fatal("not unlocked")
	}

	// Unlocked, the key changes with the password, or neither does.
	sys.Fail["rekey ada"] = errors.New("boom")
	wantErr(t, call(e, root, "user set-password", newPW), protocol.ErrFailed)
	delete(sys.Fail, "rekey ada")
	if !sys.PasswordIs("ada", adaPW) || sys.HomeKey("ada") != adaPW {
		t.Fatal("a failed password change changed something")
	}
	wantErr(t, call(e, root, "user set-password", map[string]string{"name": "ada", "password": "short"}), protocol.ErrUsage)
	wantText(t, wantOK(t, call(e, root, "user set-password", newPW)), "opens with the new one now")
	if !sys.PasswordIs("ada", newPW["password"]) || sys.HomeKey("ada") != newPW["password"] {
		t.Fatal("the password and the key should both be new")
	}

	// It can't be locked while ada is signed in.
	sys.SetSignedIn("ada", true)
	wantText(t, wantErr(t, call(e, ada, "encryption lock", map[string]string{"name": "ada"}), protocol.ErrUsage), "signed in")
	sys.SetSignedIn("ada", false)
	wantOK(t, call(e, ada, "encryption lock", map[string]string{"name": "ada"}))
	wantText(t, wantOK(t, call(e, ada, "encryption lock", map[string]string{"name": "ada"})), "already locked")

	// Undoing the encryption moves the files out again, which needs the
	// home folder unlocked, and an administrator.
	undo := map[string]string{"change": strconv.Itoa(encrypted)}
	wantErr(t, call(e, agent, "undo", undo), protocol.ErrApproval)
	wantText(t, wantErr(t, call(e, root, "undo", undo), protocol.ErrUsage),
		"is locked, so its files can't be moved", "encryption unlock ada")
	wantOK(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": newPW["password"]}))
	wantOK(t, call(e, root, "undo", undo))
	if st := homeState(t, sys, "ada"); st.Encrypted || st.Dataset == "" {
		t.Fatalf("after undo: %+v", st)
	}

	// Turning it off is its own command, which can't be undone: that
	// would need the password.
	on["password"] = newPW["password"]
	wantOK(t, call(e, root, "encryption on", on))
	wantText(t, wantErr(t, call(e, root, "encryption off", map[string]string{"name": "ada"}), protocol.ErrUsage),
		"is locked", "encryption unlock ada")
	wantOK(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": newPW["password"]}))
	wantText(t, wantOK(t, call(e, root, "encryption off", map[string]string{"name": "ada"})),
		"Turned off encryption for ada's home folder.", "can't be undone", "encryption on ada")
	if homeState(t, sys, "ada").Encrypted {
		t.Fatal("still encrypted")
	}
	wantText(t, wantOK(t, call(e, root, "encryption off", map[string]string{"name": "ada"})), "isn't encrypted")
}

// A home folder's own snapshots go with its file system, so moving it
// destroys them and needs --confirm.  Snapshots of the file system that
// held it as a folder keep an unencrypted copy, which the note says.
func TestEncryptHomeSnapshots(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	sys.SnapshotHome("ada", "before")
	on := map[string]string{"name": "ada", "password": adaPW}
	resp := wantErr(t, call(e, root, "encryption on", on), protocol.ErrConfirmation)
	wantText(t, resp, "zroot/home/ada@before")
	wantOK(t, call(e, root, "encryption on", on, confirm))
	if snaps, _ := sys.Snapshots("zroot/home/ada"); len(snaps) != 0 {
		t.Fatalf("snapshots left: %v", snaps)
	}

	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "password": "bob's password"}))
	if err := sys.CreateSnapshot("zroot/home@monday", ""); err != nil {
		t.Fatal(err)
	}
	resp = wantOK(t, call(e, root, "encryption on", map[string]string{"name": "bob", "password": "bob's password"}))
	wantText(t, resp, "still hold an unencrypted copy: zroot/home@monday")

	// Deleting the account and its home folder takes the file system.
	wantOK(t, call(e, root, "user delete", map[string]string{"name": "bob", "remove-home": "true"}, confirm))
	if st := homeState(t, sys, "ada"); !st.Encrypted {
		t.Fatal("ada's home folder changed")
	}
	if exists, _, _, _ := sys.Home("/home/bob"); exists {
		t.Fatal("bob's home folder is still there")
	}
}

func TestEncryptHomeRefusals(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	wantErr(t, call(e, root, "encryption on", map[string]string{"name": "root", "password": "whatever1"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "encryption on", map[string]string{"name": "nobody", "password": "whatever1"}), protocol.ErrNotFound)
	wantText(t, wantErr(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": adaPW}), protocol.ErrUsage),
		"isn't encrypted", "encryption on ada")
	wantErr(t, call(e, ada, "encryption lock", map[string]string{"name": "ada"}), protocol.ErrUsage)
}
