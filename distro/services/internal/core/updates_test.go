package core_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func bootEnvs(t *testing.T, sys *system.Fake) (names []string, running, next string) {
	t.Helper()
	envs, err := sys.BootEnvs()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		names = append(names, e.Name)
		if e.Running {
			running = e.Name
		}
		if e.Next {
			next = e.Name
		}
	}
	return names, running, next
}

var today = "update-" + time.Now().Format("2006-01-02")

// Updates go into a copy of the system, which starts at the next
// restart.  Undo starts the previous version again, before or after the
// restart, and keeps the updated copy so the update can be redone.
func TestUpdateInstallAndUndo(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	resp := wantOK(t, call(e, alice, "update check", nil))
	if !strings.Contains(resp.Text, "2 updates are available") || !strings.Contains(resp.Text, "curl") {
		t.Fatalf("check:\n%s", resp.Text)
	}
	resp = wantOK(t, call(e, root, "update install", nil, dryRun))
	if !strings.Contains(resp.Text, "Copy the system to a new version, "+today) ||
		!strings.Contains(resp.Text, "curl                     8.10.1 -> 8.11.0") {
		t.Fatalf("dry run:\n%s", resp.Text)
	}
	if names, _, _ := bootEnvs(t, sys); len(names) != 1 {
		t.Fatalf("a dry run made a version: %v", names)
	}

	install := wantOK(t, call(e, root, "update install", nil))
	if !strings.Contains(install.Text, "Installed 2 updates in "+today) || !strings.Contains(install.Text, "Restart") {
		t.Fatalf("install:\n%s", install.Text)
	}
	names, running, next := bootEnvs(t, sys)
	if len(names) != 2 || running != "default" || next != today {
		t.Fatalf("after install: %v, running %s, next %s", names, running, next)
	}
	if sys.PackageVersion("default", "curl") != "8.10.1" || sys.PackageVersion(today, "curl") != "8.11.0" {
		t.Fatal("the update must go into the copy only")
	}
	resp = wantOK(t, call(e, alice, "system info", nil))
	if !strings.Contains(resp.Text, "Restart to start "+today) {
		t.Fatalf("system info should say a restart is due:\n%s", resp.Text)
	}
	// One update at a time.
	wantErr(t, call(e, root, "update install", nil), protocol.ErrUsage)

	// Undo before restarting: the running version starts next again,
	// and the copy stays.
	undone := wantOK(t, undo(e, install.Change.ID))
	if names, _, next := bootEnvs(t, sys); len(names) != 2 || next != "default" {
		t.Fatalf("after undo: %v, next %s", names, next)
	}
	// Redo, restart, and the system is up to date.
	redo := wantOK(t, undo(e, undone.Change.ID))
	sys.Restart()
	if _, running, _ := bootEnvs(t, sys); running != today {
		t.Fatalf("running %s after restart", running)
	}
	resp = wantOK(t, call(e, alice, "update check", nil))
	if !strings.Contains(resp.Text, "up to date") {
		t.Fatalf("after restart:\n%s", resp.Text)
	}
	resp = wantOK(t, call(e, root, "update install", nil))
	if resp.Change != nil || !strings.Contains(resp.Text, "up to date") {
		t.Fatalf("nothing to install, but: %s", resp.Text)
	}

	// Undo after the restart starts the old version at the next one.
	wantOK(t, undo(e, redo.Change.ID))
	sys.Restart()
	if _, running, _ := bootEnvs(t, sys); running != "default" {
		t.Fatalf("running %s after going back", running)
	}
	if sys.PackageVersion("default", "curl") != "8.10.1" {
		t.Fatal("the old version should be as it was")
	}
}

// A failed update leaves no half-updated version behind, and a failure
// to switch versions takes the new one away again.
func TestFailedUpdateLeavesNothing(t *testing.T) {
	for _, op := range []string{"pkg-upgrade", "bectl-activate", "pkg-update"} {
		sys := system.NewFake()
		sys.Fail[op] = errors.New(op + " failed")
		e := newEngine(t, sys, "", policy)
		resp := call(e, root, "update install", nil)
		if resp.OK {
			t.Fatalf("%s: install should fail", op)
		}
		if names, running, next := bootEnvs(t, sys); len(names) != 1 || running != "default" || next != "default" {
			t.Fatalf("%s: left %v, running %s, next %s", op, names, running, next)
		}
	}
}

// Old versions can be deleted, which destroys them, so only a person
// can, with --confirm; the running and next versions can't be.
func TestRemoveOldVersion(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, agent, "update install", nil)) // undoable, so the agent may
	wantErr(t, call(e, root, "update remove", map[string]string{"version": "default"}), protocol.ErrUsage)
	sys.Restart()
	wantErr(t, call(e, root, "update remove", map[string]string{"version": today}), protocol.ErrUsage)
	wantErr(t, call(e, root, "update remove", map[string]string{"version": "nope"}), protocol.ErrNotFound)

	wantErr(t, call(e, root, "update remove", map[string]string{"version": "default"}), protocol.ErrConfirmation)
	wantErr(t, call(e, agent, "update remove", map[string]string{"version": "default"}, confirm), protocol.ErrApproval)
	resp := wantOK(t, call(e, root, "update remove", map[string]string{"version": "default"}, confirm))
	if names, _, _ := bootEnvs(t, sys); len(names) != 1 || names[0] != today {
		t.Fatalf("after remove: %v", names)
	}
	wantErr(t, undo(e, resp.Change.ID), protocol.ErrNotUndoable)

	// Switching versions by hand.
	wantOK(t, call(e, root, "update use", map[string]string{"version": today}))
}

func TestUpdatesNotSetUp(t *testing.T) {
	sys := system.NewFake()
	sys.Fail["pkg-update"] = system.ErrNoPackages
	e := newEngine(t, sys, "", policy)
	resp := wantErr(t, call(e, root, "update check", nil), protocol.ErrFailed)
	if !strings.Contains(resp.Error.Fix, "pkg bootstrap") {
		t.Fatalf("fix: %q", resp.Error.Fix)
	}
}

// History is shared by every version of the system, but most settings
// belong to the version they were changed in, so history says where a
// change was made when that isn't the running version.
func TestHistorySaysWhichVersion(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	wantOK(t, call(e, root, "update install", nil))
	sys.Restart()
	enable := wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
	snap := wantOK(t, call(e, root, "snapshot create", map[string]string{"dataset": "zroot/home"}))

	// In the version the change was made in, nothing is marked.
	resp := wantOK(t, call(e, alice, "history", nil))
	if strings.Contains(resp.Text, "(in ") {
		t.Fatalf("history marks changes made in the running version:\n%s", resp.Text)
	}

	wantOK(t, call(e, root, "update use", map[string]string{"version": "default"}))
	sys.Restart()
	resp = wantOK(t, call(e, alice, "history", nil))
	if !strings.Contains(resp.Text, "Enabled ntpd (in "+today+")") {
		t.Fatalf("history should say where ntpd was enabled:\n%s", resp.Text)
	}
	// Snapshots and versions belong to the whole computer.
	for _, line := range strings.Split(resp.Text, "\n") {
		if strings.Contains(line, "(in ") && !strings.Contains(line, "ntpd") {
			t.Fatalf("only the ntpd change belongs to a version:\n%s", resp.Text)
		}
	}

	resp = wantOK(t, undo(e, enable.Change.ID))
	if !strings.Contains(resp.Text, "was made in "+today) || !strings.Contains(resp.Text, "in default, the version running now") {
		t.Fatalf("undo should say where it applies:\n%s", resp.Text)
	}
	resp = wantOK(t, undo(e, snap.Change.ID))
	if strings.Contains(resp.Text, "was made in") {
		t.Fatalf("a snapshot is the same in every version:\n%s", resp.Text)
	}
}
