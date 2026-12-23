package core_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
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

// recoveryKeyOf returns the recovery key a response gives, if any.
func recoveryKeyOf(t *testing.T, resp protocol.Response) string {
	t.Helper()
	var data struct {
		RecoveryKey string `json:"recovery_key"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &data); err != nil {
			t.Fatalf("data %s: %v", resp.Data, err)
		}
	}
	return data.RecoveryKey
}

// notRecorded fails if a secret is anywhere in history.
func notRecorded(t *testing.T, e *core.Engine, secrets ...string) {
	t.Helper()
	b, _ := json.Marshal(wantOK(t, call(e, root, "history", nil)))
	for _, s := range secrets {
		if s == "" || strings.Contains(string(b), s) {
			t.Fatalf("%q is in history", s)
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
	wantText(t, resp, "Encrypt ada's home folder, to open with their password or a recovery key, and delete the unencrypted copy")
	if homeState(t, sys, "ada").Encrypted {
		t.Fatal("a dry run encrypted it")
	}
	if recoveryKeyOf(t, resp) != "" || strings.Contains(resp.Text, "recovery key:") {
		t.Fatalf("a dry run showed a recovery key:\n%s", resp.Text)
	}

	// It can't be moved while it's in use, or without room for a copy.
	sys.SetSignedIn("ada", true)
	wantText(t, wantErr(t, call(e, root, "encryption on", on), protocol.ErrUsage),
		"ada is signed in or has programs running, so their home folder is in use", "another administrator's account")
	sys.SetSignedIn("ada", false)
	sys.SetHomeSpace(5<<30, 1<<30)
	wantText(t, wantErr(t, call(e, root, "encryption on", on), protocol.ErrUsage), "There isn't room")
	sys.SetHomeSpace(1<<20, 10<<30)

	// It opens with the password ada signs in with, so it has to be
	// that.
	wantText(t, wantErr(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": "not ada's password"}), protocol.ErrUsage),
		"That isn't ada's password, so nothing was changed.")
	if homeState(t, sys, "ada").Encrypted {
		t.Fatal("a failed attempt encrypted it")
	}

	// The recovery key is shown once, to give to ada.
	resp = wantOK(t, call(e, root, "encryption on", on))
	rk := recoveryKeyOf(t, resp)
	wantText(t, resp, "Encrypted ada's home folder.", "unlocks when ada signs in", "ada's recovery key: "+rk,
		"Give it to ada", "It isn't shown again", "encryption new-recovery-key ada", "To undo it:")
	encrypted := resp.Change.ID
	if st := homeState(t, sys, "ada"); !st.Encrypted || st.Unlocked || !st.RecoveryKey {
		t.Fatalf("after encrypting: %+v", st)
	}
	if !sys.HomeOpensWith("ada", adaPW) || !sys.HomeRecoversWith("ada", rk) {
		t.Fatal("the home folder doesn't open with the password and the recovery key")
	}
	notRecorded(t, e, adaPW, rk)
	wantText(t, wantOK(t, call(e, alice, "encryption status", nil)), "ada              encrypted, locked")
	wantText(t, wantOK(t, call(e, alice, "user show", map[string]string{"name": "ada"})), "/home/ada (encrypted, locked)")
	wantText(t, wantOK(t, call(e, root, "encryption on", on)), "already encrypted")

	// A new password needs the current one, which the key opens with,
	// locked or not; if it's forgotten, there's the recovery key.
	newPW := map[string]string{"name": "ada", "password": "ada's second password"}
	wantText(t, wantErr(t, call(e, root, "user set-password", newPW), protocol.ErrUsage),
		"opens with the current password", "user set-password ada --current-password", "encryption recover ada")
	newPW["current-password"] = "guess"
	wantText(t, wantErr(t, call(e, root, "user set-password", newPW), protocol.ErrUsage),
		"That isn't ada's password, so nothing was changed.", "encryption recover ada")
	newPW["current-password"] = adaPW

	// The key file changes with the password, or neither does.
	sys.Fail["rekey ada"] = errors.New("boom")
	wantErr(t, call(e, root, "user set-password", newPW), protocol.ErrFailed)
	delete(sys.Fail, "rekey ada")
	if !sys.PasswordIs("ada", adaPW) || !sys.HomeOpensWith("ada", adaPW) {
		t.Fatal("a failed password change changed something")
	}
	wantText(t, wantOK(t, call(e, root, "user set-password", newPW)), "opens with the new password now")
	if !sys.PasswordIs("ada", newPW["password"]) || !sys.HomeOpensWith("ada", newPW["password"]) || sys.HomeOpensWith("ada", adaPW) {
		t.Fatal("the password and the key file should both be new")
	}
	if !sys.HomeRecoversWith("ada", rk) {
		t.Fatal("a new password stopped the recovery key working")
	}
	notRecorded(t, e, newPW["password"], adaPW)

	// People unlock their own; anyone else's needs an administrator.
	unlock := map[string]string{"name": "ada", "password": newPW["password"]}
	wantErr(t, call(e, alice, "encryption unlock", unlock), protocol.ErrApproval)
	wantText(t, wantErr(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": adaPW}), protocol.ErrUsage),
		"That isn't ada's password, so nothing was changed.")
	wantOK(t, call(e, ada, "encryption unlock", unlock))
	if !homeState(t, sys, "ada").Unlocked {
		t.Fatal("not unlocked")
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

// Each person's recovery key opens their own home folder, if they forget
// their password.  They may use or replace their own; anyone else's needs
// an administrator, and the agent can do neither.
func TestRecoveryKeys(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	rk := recoveryKeyOf(t, wantOK(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": adaPW})))
	wantText(t, wantOK(t, call(e, ada, "encryption status", nil)), "ada              encrypted, locked; recovery key not checked\n")
	if !strings.Contains(string(wantOK(t, call(e, ada, "user show", map[string]string{"name": "ada"})).Data), `"home_has_recovery_key":true`) {
		t.Fatal("user show doesn't say there's a recovery key")
	}

	recover := func(a core.Actor, key, password string, opts ...func(*protocol.Request)) protocol.Response {
		return call(e, a, "encryption recover", map[string]string{"name": "ada", "recovery-key": key, "password": password}, opts...)
	}
	const forgotten = "a password ada will remember"
	wantErr(t, recover(agent, rk, forgotten), protocol.ErrApproval)
	wantErr(t, recover(grace, rk, forgotten), protocol.ErrApproval)
	wantText(t, wantErr(t, recover(ada, rk[:len(rk)-2], forgotten), protocol.ErrUsage),
		"That isn't a recovery key: it has 22 letters and digits, not 24.", "groups of four")
	other, _, _ := homekey.NewRecoveryKey()
	wantText(t, wantErr(t, recover(ada, other, forgotten), protocol.ErrUsage),
		"That isn't the recovery key for ada's home folder, so nothing was changed.")
	wantText(t, wantOK(t, recover(ada, rk, forgotten, dryRun)), "Set a new password for ada")
	// ut doesn't send secrets with a dry run.
	wantOK(t, recover(ada, "(dry run)", "(dry run)", dryRun))
	if !sys.PasswordIs("ada", adaPW) || !sys.HomeOpensWith("ada", adaPW) {
		t.Fatal("a refused or dry-run recovery changed something")
	}

	// Typed loosely, it still works, and keeps working.
	resp := wantOK(t, recover(ada, strings.ToLower(strings.ReplaceAll(rk, "-", " ")), forgotten))
	wantText(t, resp, "Set a new password for ada with the recovery key.", "opens with the new password now",
		"The recovery key still works", "encryption new-recovery-key ada", "can't be undone")
	if !sys.PasswordIs("ada", forgotten) || !sys.HomeOpensWith("ada", forgotten) || !sys.HomeRecoversWith("ada", rk) {
		t.Fatal("after recovering, the password, the key file or the recovery key is wrong")
	}
	notRecorded(t, e, rk, strings.ToLower(rk), forgotten)

	// A new recovery key needs the password, and replaces the old one.
	newKey := func(a core.Actor, password string, opts ...func(*protocol.Request)) protocol.Response {
		return call(e, a, "encryption new-recovery-key", map[string]string{"name": "ada", "password": password}, opts...)
	}
	wantErr(t, newKey(agent, forgotten), protocol.ErrApproval)
	wantErr(t, newKey(grace, forgotten), protocol.ErrApproval)
	wantText(t, wantErr(t, newKey(ada, adaPW), protocol.ErrUsage), "That isn't ada's password")
	resp = wantOK(t, newKey(ada, forgotten, dryRun))
	if recoveryKeyOf(t, resp) != "" || !sys.HomeRecoversWith("ada", rk) {
		t.Fatalf("a dry run made a recovery key:\n%s", resp.Text)
	}
	resp = wantOK(t, newKey(ada, forgotten))
	rk2 := recoveryKeyOf(t, resp)
	wantText(t, resp, "Made a new recovery key for ada's home folder.", "Your recovery key: "+rk2,
		"If you forget your password, it opens your home folder.", "The old one no longer works.", "can't be undone")
	if rk2 == "" || rk2 == rk || sys.HomeRecoversWith("ada", rk) || !sys.HomeRecoversWith("ada", rk2) || !sys.HomeOpensWith("ada", forgotten) {
		t.Fatal("after a new recovery key, the old one should stop working and the new one work")
	}
	notRecorded(t, e, rk2)

	// An administrator can give someone a new one, with their password.
	resp = wantOK(t, call(e, root, "encryption new-recovery-key", map[string]string{"name": "ada", "password": forgotten}))
	wantText(t, resp, "ada's recovery key: "+recoveryKeyOf(t, resp), "Give it to ada")

	// Neither applies to a home folder that isn't encrypted.
	wantOK(t, call(e, root, "user add", map[string]string{"name": "grace", "password": "grace's password"}))
	wantText(t, wantErr(t, call(e, grace, "encryption recover", map[string]string{"name": "grace", "recovery-key": rk, "password": forgotten}), protocol.ErrUsage),
		"isn't encrypted")
	wantText(t, wantErr(t, call(e, grace, "encryption new-recovery-key", map[string]string{"name": "grace", "password": "grace's password"}), protocol.ErrUsage),
		"isn't encrypted")
}

// A new account that takes over an encrypted home folder gets a password
// only with the one its key opens with.
func TestReuseEncryptedHome(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": adaPW}))
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true"}))
	wantOK(t, call(e, root, "user delete", map[string]string{"name": "ada"}))
	wantText(t, wantErr(t, call(e, root, "user add", map[string]string{"name": "ada", "password": "a fresh password"}), protocol.ErrUsage),
		"is encrypted, and opens with the password the account had before", "--current-password")
	wantOK(t, call(e, root, "user add", map[string]string{"name": "ada"}))
	wantOK(t, call(e, root, "user set-password", map[string]string{"name": "ada", "password": "a fresh password", "current-password": adaPW}))
	if !sys.HomeOpensWith("ada", "a fresh password") {
		t.Fatal("the home folder doesn't open with the new password")
	}
}

// A recovery key that hasn't been checked may have been written down
// wrongly, so it's asked about sooner; typing it in checks it.  Only its
// owner or an administrator may, never the agent: it's the key to their
// files.
func TestCheckRecoveryKey(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	rk := recoveryKeyOf(t, wantOK(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": adaPW})))
	status := func() string { return string(wantOK(t, call(e, ada, "encryption status", nil)).Data) }
	wantText(t, wantOK(t, call(e, ada, "encryption status", nil)), "ada              encrypted, locked; recovery key not checked\n")
	if strings.Contains(status(), "recovery_key_checked") || strings.Contains(status(), "recovery_key_check_due") {
		t.Fatalf("a new key is checked or due:\n%s", status())
	}

	check := func(a core.Actor, key string, opts ...func(*protocol.Request)) protocol.Response {
		return call(e, a, "encryption check-recovery-key", map[string]string{"name": "ada", "recovery-key": key}, opts...)
	}
	wantErr(t, check(agent, rk), protocol.ErrApproval)
	wantErr(t, check(grace, rk), protocol.ErrApproval)
	wantText(t, wantErr(t, check(ada, rk[:len(rk)-2]), protocol.ErrUsage), "That isn't a recovery key")
	other, _, _ := homekey.NewRecoveryKey()
	wantText(t, wantErr(t, check(ada, other), protocol.ErrUsage), "That isn't the recovery key for ada's home folder")
	wantOK(t, check(ada, "(dry run)", dryRun))
	if strings.Contains(status(), "recovery_key_checked") {
		t.Fatal("a wrong key or a dry run counted as a check")
	}

	resp := wantOK(t, check(ada, strings.ToLower(rk)))
	wantText(t, resp, "Checked ada's recovery key: it opens their home folder.", "To undo it:")
	if !strings.Contains(status(), `"recovery_key_checked":"`) {
		t.Fatalf("the check wasn't recorded:\n%s", status())
	}
	wantText(t, wantOK(t, call(e, ada, "encryption status", nil)), "ada              encrypted, locked\n")
	notRecorded(t, e, rk, strings.ToLower(rk))

	// Undone, it's unchecked again.
	wantOK(t, call(e, ada, "undo", map[string]string{"change": fmt.Sprint(resp.Change.ID)}))
	wantText(t, wantOK(t, call(e, ada, "encryption status", nil)), "recovery key not checked")

	// An administrator may, and a new key starts unchecked.
	wantOK(t, check(root, rk))
	rk2 := recoveryKeyOf(t, wantOK(t, call(e, ada, "encryption new-recovery-key", map[string]string{"name": "ada", "password": adaPW})))
	wantText(t, wantOK(t, call(e, ada, "encryption status", nil)), "recovery key not checked")
	wantText(t, wantErr(t, check(ada, rk), protocol.ErrUsage), "That isn't the recovery key")
	wantOK(t, check(ada, rk2))

	// A home folder without one has none to check.
	wantOK(t, call(e, root, "user add", map[string]string{"name": "grace", "password": "grace's password"}))
	wantText(t, wantErr(t, call(e, grace, "encryption check-recovery-key", map[string]string{"name": "grace", "recovery-key": rk2}), protocol.ErrUsage),
		"isn't encrypted")
}
