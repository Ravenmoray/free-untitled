package core_test

import (
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

var grace = core.Actor{Actor: journal.Actor{UID: 1002, User: "grace", Kind: "person"}}

func TestEncryptAtSignIn(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	sys.SetSignedIn("ada", true)
	later := map[string]string{"name": "ada", "at-sign-in": "true"}

	// Ada is signed in, so her home folder can't be moved now; she's
	// told she can have it encrypted at her next sign-in.
	wantText(t, wantErr(t, call(e, root, "encryption on", map[string]string{"name": "ada", "password": adaPW}), protocol.ErrUsage),
		"signed in", "ut encryption on ada --at-sign-in")

	// People may ask for their own; anyone else's needs an
	// administrator, and the agent can't ask for anyone's.
	wantErr(t, call(e, agent, "encryption on", later), protocol.ErrApproval)
	wantErr(t, call(e, grace, "encryption on", later), protocol.ErrApproval)
	wantText(t, wantErr(t, call(e, ada, "encryption on", map[string]string{"name": "ada", "at-sign-in": "true", "password": adaPW}), protocol.ErrUsage),
		"doesn't take")

	wantText(t, wantOK(t, call(e, ada, "encryption on", later, dryRun)), "Encrypt ada's home folder when they next sign in")
	if homeState(t, sys, "ada").EncryptAtSignIn {
		t.Fatal("a dry run asked for it")
	}
	resp := wantOK(t, call(e, ada, "encryption on", later))
	wantText(t, resp, "when you next sign in", "shows you a recovery key", "if you forget your password", "ut encryption off ada")
	requested := resp.Change.ID
	if st := homeState(t, sys, "ada"); !st.EncryptAtSignIn || st.Encrypted {
		t.Fatalf("after asking: %+v", st)
	}
	wantText(t, wantOK(t, call(e, ada, "encryption on", later)), "already waiting")

	status := wantOK(t, call(e, ada, "encryption status", nil))
	wantText(t, status, "ada              not encrypted; encrypts when ada next signs in")
	if !strings.Contains(string(status.Data), `"encrypt_at_sign_in":true`) {
		t.Fatalf("status data: %s", status.Data)
	}
	wantText(t, wantOK(t, call(e, ada, "user show", map[string]string{"name": "ada"})), "/home/ada (encrypts at the next sign-in)")

	// Only the system runs the step at sign-in, and nobody sees it.
	for _, s := range e.Specs() {
		if s.Name == "encryption sign-in" {
			t.Fatal("encryption sign-in is listed")
		}
	}
	signIn := func(pw string) protocol.Response {
		return call(e, root, "encryption sign-in", map[string]string{"name": "ada", "password": pw})
	}
	wantText(t, wantErr(t, call(e, ada, "encryption sign-in", map[string]string{"name": "ada", "password": adaPW}), protocol.ErrApproval),
		"run by the system itself")
	wantErr(t, call(e, agent, "encryption sign-in", map[string]string{"name": "ada", "password": adaPW}), protocol.ErrApproval)

	// At sign-in it waits for a time when it can be done, and says why.
	wantText(t, wantErr(t, signIn(adaPW), protocol.ErrUsage), "you're signed in somewhere else")
	sys.SetSignedIn("ada", false)
	sys.SetHomeSpace(1<<30, 1<<29)
	wantText(t, wantErr(t, signIn(adaPW), protocol.ErrUsage), "isn't room", "next time you sign in")
	sys.SetHomeSpace(1<<20, 10<<30)
	wantText(t, wantErr(t, signIn("not ada's password"), protocol.ErrUsage), "That isn't ada's password")
	if st := homeState(t, sys, "ada"); !st.EncryptAtSignIn || st.Encrypted {
		t.Fatalf("after refusals: %+v", st)
	}

	// A dry run, as ut-home does first, makes no recovery key.
	if rk := recoveryKeyOf(t, wantOK(t, call(e, root, "encryption sign-in", map[string]string{"name": "ada", "password": adaPW}, dryRun))); rk != "" {
		t.Fatal("a dry run made a recovery key")
	}
	resp = wantOK(t, signIn(adaPW))
	if resp.Change == nil || resp.Change.Summary != "Encrypted ada's home folder at sign-in" {
		t.Fatalf("sign-in change: %+v", resp.Change)
	}
	rk := recoveryKeyOf(t, resp)
	if st := homeState(t, sys, "ada"); !st.Encrypted || st.EncryptAtSignIn || !st.RecoveryKey || !sys.HomeOpensWith("ada", adaPW) || !sys.HomeRecoversWith("ada", rk) {
		t.Fatalf("after sign-in: %+v", st)
	}
	notRecorded(t, e, adaPW, rk)
	wantText(t, wantOK(t, signIn(adaPW)), "Nothing to do")

	// The request was carried out, so it can't be undone any more; the
	// encryption can, which moves the files back out.
	wantErr(t, undo(e, requested), protocol.ErrConflict)
	wantOK(t, call(e, ada, "encryption unlock", map[string]string{"name": "ada", "password": adaPW}))
	wantOK(t, undo(e, resp.Change.ID))
	if st := homeState(t, sys, "ada"); st.Encrypted || st.EncryptAtSignIn {
		t.Fatalf("after undoing it: %+v", st)
	}
}

func TestCancelEncryptAtSignIn(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	later := map[string]string{"name": "ada", "at-sign-in": "true"}
	asked := wantOK(t, call(e, ada, "encryption on", later)).Change.ID

	// Turning encryption off stops waiting, and so does undoing the
	// request; both can be undone.
	resp := wantOK(t, call(e, ada, "encryption off", map[string]string{"name": "ada"}))
	wantText(t, resp, "Stopped waiting to encrypt ada's home folder at sign-in")
	if homeState(t, sys, "ada").EncryptAtSignIn {
		t.Fatal("still waiting after encryption off")
	}
	wantOK(t, undo(e, resp.Change.ID))
	if !homeState(t, sys, "ada").EncryptAtSignIn {
		t.Fatal("undoing the cancellation didn't ask again")
	}
	wantOK(t, call(e, ada, "encryption off", map[string]string{"name": "ada"}))
	wantErr(t, undo(e, asked), protocol.ErrConflict)
	wantText(t, wantOK(t, call(e, ada, "encryption off", map[string]string{"name": "ada"})), "isn't encrypted")

	// Grace can't cancel ada's.
	wantOK(t, call(e, ada, "encryption on", later))
	wantErr(t, call(e, grace, "encryption off", map[string]string{"name": "ada"}), protocol.ErrApproval)

	// A request goes with the account, and comes back with it.
	wantOK(t, call(e, root, "user add", map[string]string{"name": "bob", "admin": "true"}))
	deleted := wantOK(t, call(e, root, "user delete", map[string]string{"name": "ada"}))
	wantOK(t, undo(e, deleted.Change.ID))
	if !homeState(t, sys, "ada").EncryptAtSignIn {
		t.Fatal("undoing the deletion didn't bring the request back")
	}
	wantOK(t, call(e, root, "user delete", map[string]string{"name": "ada"}))
	wantOK(t, call(e, root, "user add", map[string]string{"name": "ada"}))
	if homeState(t, sys, "ada").EncryptAtSignIn {
		t.Fatal("a new account of the same name inherited the request")
	}
}

func TestEncryptAtSignInRefusals(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	later := map[string]string{"name": "ada", "at-sign-in": "true"}

	// Snapshots of its own would be deleted, which can't wait for a
	// sign-in with nobody to confirm it.
	sys.SnapshotHome("ada", "before")
	wantText(t, wantErr(t, call(e, ada, "encryption on", later), protocol.ErrUsage), "has snapshots", "zroot/home/ada@before")

	// Nor can one that won't fit.
	sys2 := system.NewFake()
	e2 := newEngine(t, sys2, "", policy)
	sys2.SetHomeSpace(1<<30, 1<<29)
	wantText(t, wantErr(t, call(e2, ada, "encryption on", later), protocol.ErrUsage), "isn't room")

	// Encrypting it straight away stops waiting.
	sys3 := system.NewFake()
	e3 := newEngine(t, sys3, "", policy)
	wantOK(t, call(e3, ada, "encryption on", later))
	wantOK(t, call(e3, root, "encryption on", map[string]string{"name": "ada", "password": adaPW}))
	if st := homeState(t, sys3, "ada"); !st.Encrypted || st.EncryptAtSignIn {
		t.Fatalf("after encrypting: %+v", st)
	}
}
