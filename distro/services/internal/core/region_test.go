package core_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func TestTimeZone(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	set := map[string]string{"zone": "Europe/Oslo"}

	// A system setting: people need an administrator, and the agent may
	// make it, since it can be undone.
	wantErr(t, call(e, alice, "system set-timezone", set), protocol.ErrApproval)
	wantOK(t, call(e, agent, "system set-timezone", set, dryRun))

	wantText(t, wantOK(t, call(e, root, "system set-timezone", set)), "Changed the time zone to Europe/Oslo")
	if zone, _ := sys.TimeZone(); zone != "Europe/Oslo" {
		t.Fatalf("time zone %q", zone)
	}
	wantText(t, wantOK(t, call(e, root, "system set-timezone", set)), "already Europe/Oslo")

	// A near miss is told what to type.
	wantText(t, wantErr(t, call(e, root, "system set-timezone", map[string]string{"zone": "oslo"}), protocol.ErrUsage),
		`There's no time zone called "oslo"`, "Did you mean Europe/Oslo?")

	// Undo goes back to no zone at all, which is UTC.
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if zone, _ := sys.TimeZone(); zone != "" {
		t.Fatalf("after undo, time zone %q", zone)
	}
}

func TestTimeZoneSearch(t *testing.T) {
	e := newEngine(t, system.NewFake(), "", policy)
	for search, want := range map[string]string{
		"new york": "America/New_York", "NORWAY": "Europe/Oslo", "jersey": "Europe/London",
		"sao paulo": "America/Sao_Paulo",
	} {
		resp := wantOK(t, call(e, alice, "system timezones", map[string]string{"search": search}))
		var rows []struct {
			Name  string `json:"name"`
			Label string `json:"label"`
		}
		json.Unmarshal(resp.Data, &rows)
		if len(rows) != 1 || rows[0].Name != want {
			t.Errorf("%q found %+v; want %s", search, rows, want)
		}
	}
	wantText(t, wantOK(t, call(e, alice, "system timezones", map[string]string{"search": "atlantis"})),
		`No time zone matches "atlantis".`)
}

func TestKeyboard(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantErr(t, call(e, alice, "system set-keyboard", map[string]string{"layout": "de"}), protocol.ErrApproval)
	wantText(t, wantOK(t, call(e, root, "system set-keyboard", map[string]string{"layout": "de"})),
		"Changed the keyboard layout to German", "from the next sign-in")
	if v, _, _ := sys.RCGet("keymap"); v != "de.kbd" {
		t.Fatalf("keymap %q", v)
	}
	wantText(t, wantErr(t, call(e, root, "system set-keyboard", map[string]string{"layout": "qwertz"}), protocol.ErrUsage),
		"There's no keyboard layout", "system keyboards")
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if kb, _ := sys.Keyboard(); kb != "us" {
		t.Fatalf("after undo, keyboard %q", kb)
	}
	if _, set, _ := sys.RCGet("keymap"); set {
		t.Fatal("after undo, rc.conf still sets a keymap")
	}
}

func TestSetupFinish(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantText(t, wantOK(t, call(e, alice, "setup status", nil)), "isn't set up yet", "ut setup")

	// Finishing needs someone who can sign in and change settings.
	sys.RemoveFromGroup(system.AdminGroup, "ada")
	wantText(t, wantErr(t, call(e, root, "setup finish", nil), protocol.ErrUsage),
		"there's no administrator account", "ut user add NAME --admin")
	sys.AddToGroup(system.AdminGroup, "ada")

	wantErr(t, call(e, alice, "setup finish", nil), protocol.ErrApproval)
	wantText(t, wantOK(t, call(e, root, "setup finish", nil)), "The computer is set up")
	wantText(t, wantOK(t, call(e, alice, "setup status", nil)), "The computer is set up.")
	wantText(t, wantOK(t, call(e, root, "setup finish", nil)), "set up already")

	// Undoing it, or asking for the assistant again, brings it back.
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if done, _ := sys.SetupDone(); done {
		t.Fatal("undo left setup done")
	}
	wantOK(t, call(e, root, "setup finish", nil))
	wantText(t, wantOK(t, call(e, root, "setup restart", nil)), "The setup assistant will run again")
	if done, _ := sys.SetupDone(); done {
		t.Fatal("restart left setup done")
	}
}

func TestSetupSteps(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	steps := func() []protocol.SetupStep {
		var s []protocol.SetupStep
		json.Unmarshal(wantOK(t, call(e, alice, "setup steps", nil)).Data, &s)
		return s
	}
	var ids []string
	for _, s := range steps() {
		ids = append(ids, s.ID)
	}
	if got := join(ids); got != "keyboard wifi timezone account encryption name remote updates" {
		t.Fatalf("steps: %s", got)
	}

	// Every command a step names exists, and every field is one of its
	// arguments, so the assistant can't ask for something it can't use.
	specs := e.Specs()
	for _, s := range steps() {
		for _, name := range append([]string{s.Command}, s.Then...) {
			found := false
			for _, spec := range specs {
				if spec.Name != name {
					continue
				}
				found = true
				for _, f := range s.Fields {
					if _, ok := spec.Arg(f.Arg); !ok {
						t.Errorf("step %s: %s takes no %s", s.ID, name, f.Arg)
					}
				}
			}
			if !found {
				t.Errorf("step %s: no command %q", s.ID, name)
			}
		}
	}

	// Remote sign-in is offered only while it's off.
	sys.RCSet("sshd_enable", "YES")
	for _, s := range steps() {
		if s.ID == "remote" {
			t.Fatal("offered remote sign-in while it's on")
		}
	}
}

func TestSuggestName(t *testing.T) {
	e := newEngine(t, system.NewFake(), "", policy) // ada exists
	for full, want := range map[string]string{
		"Grace Hopper": "grace", "Ada Lovelace": "adal", "Ada": "ada2",
		"José Núñez": "jose", "Søren Kierkegaard": "soren", "  ": "user", "3D Studio": "u3d",
	} {
		resp := wantOK(t, call(e, alice, "user suggest-name", map[string]string{"full-name": full}))
		if resp.Text != want {
			t.Errorf("%q: suggested %q, want %q", full, resp.Text, want)
		}
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}

// Once the computer is set up, root is locked, if an administrator has a
// password to run commands as root with doas.
func TestSetupFinishLocksRoot(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	if err := sys.SetPassword("root", "root's password", ""); err != nil {
		t.Fatal(err)
	}
	rootPW, _ := sys.Password("root")

	// Without an administrator who has a password, root stays as it is.
	sys.LockPassword("ada")
	resp := wantOK(t, call(e, root, "setup finish", nil))
	wantText(t, resp, "root isn't locked", "ut setup finish")
	if pw, _ := sys.Password("root"); pw != rootPW {
		t.Fatalf("root's password is %q", pw)
	}
	wantOK(t, call(e, root, "setup restart", nil))

	sys.SetPassword("ada", adaPW, "")
	resp = wantOK(t, call(e, root, "setup finish", nil))
	wantText(t, resp, "root is locked: administrators such as ada run commands as root with doas, or sudo", "To undo it:")
	if pw, _ := sys.Password("root"); pw != "locked" {
		t.Fatalf("root's password is %q, not locked", pw)
	}
	// Undone, root's password comes back.
	wantOK(t, call(e, root, "undo", map[string]string{"change": fmt.Sprint(resp.Change.ID)}))
	if pw, _ := sys.Password("root"); pw != rootPW {
		t.Fatalf("after undo, root's password is %q", pw)
	}
}
