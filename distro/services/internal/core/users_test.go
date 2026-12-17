package core_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

var ada = core.Actor{Actor: journal.Actor{UID: 1001, User: "ada", Kind: "person"}}

func account(t *testing.T, sys *system.Fake, name string) (system.User, bool) {
	t.Helper()
	users, err := sys.Users()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Name == name {
			return u, true
		}
	}
	return system.User{}, false
}

func isAdmin(t *testing.T, sys *system.Fake, name string) bool {
	t.Helper()
	members, err := sys.GroupMembers(system.AdminGroup)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m == name {
			return true
		}
	}
	return false
}

func undo(e *core.Engine, id int) protocol.Response {
	return call(e, root, "undo", map[string]string{"change": itoa(id)})
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A password must never be recorded or returned, and the account it
// belongs to must still be undoable and redoable.
func TestUserAddWithPasswordAndUndo(t *testing.T) {
	const secret = "correct horse battery staple"
	sys := system.NewFake()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	e := newEngine(t, sys, path, policy)

	resp := wantOK(t, call(e, root, "user add",
		map[string]string{"name": "bob", "full-name": "Bob Bobson", "admin": "true", "password": secret}))
	out, _ := json.Marshal(resp)
	if strings.Contains(string(out), secret) {
		t.Fatalf("the response contains the password: %s", out)
	}
	if got := resp.Change.Args["password"]; got != "(hidden)" {
		t.Fatalf("want the password argument hidden, got %q", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatalf("the journal contains the password: %s", b)
	}
	u, ok := account(t, sys, "bob")
	if !ok || u.FullName != "Bob Bobson" || u.UID != 1002 {
		t.Fatalf("account not created right: %+v", u)
	}
	if !isAdmin(t, sys, "bob") || !sys.PasswordIs("bob", secret) {
		t.Fatal("bob should be an administrator with the password")
	}

	wantOK(t, undo(e, resp.Change.ID))
	if _, ok := account(t, sys, "bob"); ok {
		t.Fatal("undo should delete the account")
	}
	if exists, _, _, _ := sys.Home("/home/bob"); !exists {
		t.Fatal("undo should keep the home folder")
	}

	// Undoing the undo brings back the same account, password and all.
	wantOK(t, undo(e, resp.Change.ID+1))
	u, ok = account(t, sys, "bob")
	if !ok || u.UID != 1002 || !isAdmin(t, sys, "bob") || !sys.PasswordIs("bob", secret) {
		t.Fatalf("redo should restore bob exactly, got %+v admin=%v", u, isAdmin(t, sys, "bob"))
	}
}

func TestUserDeleteKeepsHomeAndCanBeUndone(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true"}))

	resp := wantOK(t, call(e, root, "user delete", map[string]string{"name": "ada"}))
	if _, ok := account(t, sys, "ada"); ok {
		t.Fatal("ada should be gone")
	}
	if exists, _, _, _ := sys.Home("/home/ada"); !exists {
		t.Fatal("deleting an account should keep its home folder")
	}
	if !strings.Contains(resp.Text, "undo") {
		t.Fatalf("deleting an account should be undoable: %s", resp.Text)
	}

	wantOK(t, undo(e, resp.Change.ID))
	u, ok := account(t, sys, "ada")
	if !ok || u.UID != 1001 {
		t.Fatalf("undo should restore ada with her user ID, got %+v", u)
	}
	if !isAdmin(t, sys, "ada") || !sys.PasswordIs("ada", "ada's password") {
		t.Fatal("undo should restore ada's administrator rights and password")
	}
}

func TestRemoveHomeIsDestructive(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob"}))
	args := map[string]string{"name": "bob", "remove-home": "true"}

	wantErr(t, call(e, root, "user delete", args), protocol.ErrConfirmation)
	if _, ok := account(t, sys, "bob"); !ok {
		t.Fatal("nothing should change without --confirm")
	}
	resp := wantOK(t, call(e, root, "user delete", args, confirm))
	if exists, _, _, _ := sys.Home("/home/bob"); exists {
		t.Fatal("the home folder should be gone")
	}
	if !strings.Contains(resp.Text, "can't be undone") {
		t.Fatalf("want a warning that it can't be undone: %s", resp.Text)
	}
	wantErr(t, undo(e, resp.Change.ID), protocol.ErrNotUndoable)
}

func TestSetPasswordCantBeUndone(t *testing.T) {
	const secret = "Tr0ub4dor&3"
	sys := system.NewFake()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	e := newEngine(t, sys, path, policy)
	args := map[string]string{"name": "ada", "password": secret}

	resp := wantOK(t, call(e, root, "user set-password", args, dryRun))
	if sys.PasswordIs("ada", secret) || !sys.PasswordIs("ada", "ada's password") {
		t.Fatal("a dry run must not change the password")
	}
	// Not undoable is not destructive: no --confirm needed.
	resp = wantOK(t, call(e, root, "user set-password", args))
	if !sys.PasswordIs("ada", secret) {
		t.Fatal("the password should have changed")
	}
	if !strings.Contains(resp.Text, "can't be undone") {
		t.Fatalf("want a note that it can't be undone: %s", resp.Text)
	}
	if after := resp.Change.Effects[0].After.Value; !strings.HasPrefix(after, "fp:") {
		t.Fatalf("want the new password's fingerprint recorded, got %q", after)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), secret) {
		t.Fatalf("the journal contains the password: %s", b)
	}
	wantErr(t, undo(e, resp.Change.ID), protocol.ErrNotUndoable)

	wantErr(t, call(e, root, "user set-password", map[string]string{"name": "ada", "password": "two\nlines"}),
		protocol.ErrUsage)
	wantErr(t, call(e, root, "user set-password", map[string]string{"name": "root", "password": "x"}),
		protocol.ErrUsage)
}

func TestAccountsAreSecuritySensitive(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob"}))
	for _, who := range []core.Actor{ada, agent} {
		wantErr(t, call(e, who, "user add", map[string]string{"name": "eve"}), protocol.ErrApproval)
		wantErr(t, call(e, who, "user grant-admin", map[string]string{"name": "bob"}), protocol.ErrApproval)
		wantErr(t, call(e, who, "user set-password", map[string]string{"name": "bob", "password": "pw"}), protocol.ErrApproval)
	}
	if _, ok := account(t, sys, "eve"); ok {
		t.Fatal("eve should not exist")
	}
}

func TestKeepsAnAdministrator(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantErr(t, call(e, root, "user revoke-admin", map[string]string{"name": "ada"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "user delete", map[string]string{"name": "ada"}), protocol.ErrUsage)

	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true"}))
	wantOK(t, call(e, root, "user revoke-admin", map[string]string{"name": "ada"}))
	if isAdmin(t, sys, "ada") {
		t.Fatal("ada should no longer be an administrator")
	}
}

func TestPeopleChangeTheirOwnDetails(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, ada, "user set-full-name", map[string]string{"name": "ada", "full-name": "Ada Lovelace"}))
	if u, _ := account(t, sys, "ada"); u.FullName != "Ada Lovelace" {
		t.Fatalf("full name not changed: %+v", u)
	}
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob"}))
	wantErr(t, call(e, ada, "user set-shell", map[string]string{"name": "bob", "shell": "/bin/csh"}), protocol.ErrApproval)
	wantErr(t, call(e, ada, "user set-shell", map[string]string{"name": "ada", "shell": "/bin/nope"}), protocol.ErrUsage)
	wantOK(t, call(e, ada, "user set-shell", map[string]string{"name": "ada", "shell": "/bin/csh"}))
}

func TestReAddingAnAccountReusesItsHome(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob"}))
	wantOK(t, call(e, root, "user add", map[string]string{"name": "carol"}))
	wantOK(t, call(e, root, "user delete", map[string]string{"name": "bob"}))

	resp := wantOK(t, call(e, root, "user add", map[string]string{"name": "bob"}))
	if u, _ := account(t, sys, "bob"); u.UID != 1002 {
		t.Fatalf("bob should get back user ID 1002, which owns /home/bob; got %d", u.UID)
	}
	if !strings.Contains(resp.Text, "home folder already at /home/bob") {
		t.Fatalf("want a note about the reused home folder: %s", resp.Text)
	}
}

func TestFailedPasswordTakesBackTheAccount(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	sys.Fail["password"] = errors.New("pw: boom")
	wantErr(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true", "password": "pw"}),
		protocol.ErrFailed)
	if _, ok := account(t, sys, "bob"); ok {
		t.Fatal("the account should have been taken back")
	}
	if isAdmin(t, sys, "bob") {
		t.Fatal("bob should not be left in the admin group")
	}
}

// Undo must refuse changes that can't be reversed, rather than make
// something that only looks like what was there.
func TestUndoRefusesDestructiveChanges(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	created := wantOK(t, call(e, root, "snapshot create", map[string]string{"label": "before"}))
	name := created.Plan[0].Target
	deleted := wantOK(t, call(e, root, "snapshot delete", map[string]string{"name": name}, confirm))
	wantErr(t, undo(e, deleted.Change.ID), protocol.ErrNotUndoable)
	if snaps, _ := sys.Snapshots("zroot/home"); len(snaps) != 0 {
		t.Fatalf("undo must not recreate the snapshot: %+v", snaps)
	}
	// And the agent may not destroy data, even where it may change things.
	created = wantOK(t, call(e, root, "snapshot create", map[string]string{}))
	wantErr(t, call(e, agent, "snapshot delete", map[string]string{"name": created.Plan[0].Target}, confirm),
		protocol.ErrApproval)
}

// Undo replays effects without the commands' own checks, so a guard
// keeps it from taking away the last administrator.  Here ada hands
// over to bob, and undoing bob's account would leave nobody.
func TestUndoKeepsAnAdministrator(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	add := wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true"}))
	revoke := wantOK(t, call(e, root, "user revoke-admin", map[string]string{"name": "ada"}))

	resp := wantErr(t, undo(e, add.Change.ID), protocol.ErrUsage)
	if !strings.Contains(resp.Error.Message, "no administrator: bob is the only one") {
		t.Fatalf("message: %s", resp.Error.Message)
	}
	// Dry runs say so too.
	wantErr(t, call(e, root, "undo", map[string]string{"change": itoa(add.Change.ID)}, dryRun), protocol.ErrUsage)
	if _, ok := account(t, sys, "bob"); !ok || !isAdmin(t, sys, "bob") {
		t.Fatal("bob should still be an administrator")
	}

	// Once ada is an administrator again, bob's account can go.
	wantOK(t, undo(e, revoke.Change.ID))
	wantOK(t, undo(e, add.Change.ID))
	if _, ok := account(t, sys, "bob"); ok {
		t.Fatal("bob's account should be gone")
	}
}
