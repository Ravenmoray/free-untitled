package main

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// engineCaller sends requests straight to an engine, as root, the way
// the console's assistant runs.
type engineCaller struct{ e *core.Engine }

func (c engineCaller) Do(req protocol.Request) (protocol.Response, error) {
	root := core.Actor{Actor: journal.Actor{UID: 0, User: "root", Kind: "person"}, Root: true}
	return c.e.Call(root, req), nil
}

func newAssistant(t *testing.T, sys system.System, input string) (*assistant, *core.Engine, *strings.Builder) {
	t.Helper()
	j, err := journal.Open("")
	if err != nil {
		t.Fatal(err)
	}
	e := core.New(j, commands.Effects(sys), core.Policy{})
	commands.Install(e, sys)
	out := &strings.Builder{}
	a := &assistant{c: engineCaller{e}, specs: e.Specs(), in: bufio.NewReader(strings.NewReader(input)),
		out: out, answers: map[string]map[string]string{}}
	a.secret = a.lineSecret
	return a, e, out
}

func lines(answers ...string) string { return strings.Join(answers, "\n") + "\n" }

func TestSetupAssistant(t *testing.T) {
	sys := system.NewFake() // has ada, an administrator, and Wi-Fi
	const pw = "pw grace 1"
	a, e, out := newAssistant(t, sys, lines(
		"gb",           // keyboard, by its ID
		"",             // Wi-Fi: connected already, so no other network
		"london",       // time zone: one match
		"",             // ... use it
		"y",            // another account
		"Grace Hopper", // full name
		"",             // account name: the suggestion
		pw, pw,         // password, twice
		"",       // encrypt the home folder: yes
		"",       // ... recovery key written down
		"studio", // computer name
		"",       // remote sign-in: no
		"n",      // check for updates: no
	))
	if code := a.run(); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	text := out.String()
	t.Log("\n" + text)
	for _, want := range []string{
		"Keyboard  (1 of 8)", "Now: Connected to Home",
		"Use Europe/London (Britain (UK), Guernsey, Isle of Man, Jersey)?",
		"Account name [grace]:", "recovery key", "Write the recovery key down",
		"Renamed the system to studio", "The computer is set up.", "Sign in as grace.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the assistant didn't say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, pw) {
		t.Fatalf("the password was shown:\n%s", text)
	}

	if kb, _ := sys.Keyboard(); kb != "gb" {
		t.Errorf("keyboard %q, want gb", kb)
	}
	if zone, _ := sys.TimeZone(); zone != "Europe/London" {
		t.Errorf("time zone %q, want Europe/London", zone)
	}
	if host, _ := sys.Hostname(); host != "studio" {
		t.Errorf("host name %q, want studio", host)
	}
	if members, _ := sys.GroupMembers(system.AdminGroup); !strings.Contains(strings.Join(members, " "), "grace") {
		t.Errorf("grace isn't an administrator: %v", members)
	}
	if done, _ := sys.SetupDone(); !done {
		t.Error("setup isn't marked done")
	}
	if on, _, _ := sys.RCGet("sshd_enable"); on == "YES" {
		t.Error("remote sign-in was turned on")
	}

	// Every change is in the history, without the password, and the
	// last can be undone like any other.
	resp := e.Call(core.Actor{Actor: journal.Actor{User: "root", Kind: "person"}, Root: true},
		protocol.Request{Op: protocol.OpCall, Command: "history"})
	b, _ := json.Marshal(resp)
	if strings.Contains(string(b), pw) {
		t.Fatal("the password is in the history")
	}
	for _, want := range []string{"Changed the keyboard layout", "Changed the time zone", "Created the account grace", "Encrypted grace", "The computer is set up"} {
		if !strings.Contains(resp.Text, want) {
			t.Errorf("history lacks %q:\n%s", want, resp.Text)
		}
	}
}

func TestSetupSkipsWhatDependsOnASkippedStep(t *testing.T) {
	sys := system.NewFake()
	a, _, out := newAssistant(t, sys, lines(
		"",  // keyboard: as it is
		"",  // Wi-Fi: no
		"",  // time zone: as it is (UTC)
		"n", // no other account
		"",  // computer name: as it is
		"",  // remote sign-in: no
		"n", // updates: no
	))
	if code := a.run(); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out.String(), "Skipped, because the account step was.") {
		t.Fatalf("the encryption step wasn't skipped:\n%s", out)
	}
}

func TestSetupNeedsAnAdministrator(t *testing.T) {
	sys := system.NewFake()
	sys.RemoveFromGroup(system.AdminGroup, "ada")
	// The person stops partway: nothing is finished.
	a, _, out := newAssistant(t, sys, lines("", "", ""))
	if code := a.run(); code == exitOK {
		t.Fatalf("the assistant succeeded without input:\n%s", out)
	}
	if !strings.Contains(out.String(), "The setup assistant stopped.") {
		t.Fatalf("no word that it stopped:\n%s", out)
	}
	if done, _ := sys.SetupDone(); done {
		t.Fatal("setup was marked done")
	}
}

func TestSetupRetriesAFailedStep(t *testing.T) {
	sys := system.NewFake()
	a, _, out := newAssistant(t, sys, lines(
		"", "", "", "n",
		"bad name!", // refused
		"",          // try again: yes
		"studio2",   // accepted
		"", "n",
	))
	if code := a.run(); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(out.String(), "isn't a valid computer name") {
		t.Fatalf("no word that the name was refused:\n%s", out)
	}
	if host, _ := sys.Hostname(); host != "studio2" {
		t.Fatalf("host name %q, want studio2", host)
	}
}

func TestPick(t *testing.T) {
	list := []choice{{"us", "English (US)"}, {"gb", "English (UK)"}}
	for in, want := range map[string]string{"2": "gb", "GB": "gb", "english (us)": "us"} {
		if c, ok := pick(list, in); !ok || c.value != want {
			t.Errorf("pick(%q) = %v, %v; want %s", in, c, ok, want)
		}
	}
	if _, ok := pick(list, "3"); ok {
		t.Error("picked a number past the end")
	}
}
