package main

import (
	"bufio"
	"encoding/json"
	"io"
	"regexp"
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

// typeBack stands for the end of the recovery key the assistant has
// just shown, which a liveInput types when it gets there.
const typeBack = "\x00type back"

// liveInput gives the assistant one line at a time, so that a line can
// depend on what it has shown so far.
type liveInput struct {
	lines []string
	out   *strings.Builder
}

func (l *liveInput) Read(p []byte) (int, error) {
	if len(l.lines) == 0 {
		return 0, io.EOF
	}
	line := l.lines[0]
	l.lines = l.lines[1:]
	if line == typeBack {
		keys := regexp.MustCompile(`recovery key: (\S+)`).FindAllStringSubmatch(l.out.String(), -1)
		if len(keys) > 0 {
			k := keys[len(keys)-1][1]
			line = strings.ToLower(strings.ReplaceAll(k[len(k)-9:], "-", " "))
		}
	}
	return copy(p, line+"\n"), nil
}

func newLiveAssistant(t *testing.T, sys system.System, answers ...string) (*assistant, *core.Engine, *strings.Builder) {
	a, e, out := newAssistant(t, sys, "")
	a.in = bufio.NewReader(&liveInput{lines: answers, out: out})
	return a, e, out
}

func TestSetupAssistant(t *testing.T) {
	sys := system.NewFake() // has ada, an administrator, and Wi-Fi
	const pw = "pw grace 1"
	a, e, out := newLiveAssistant(t, sys,
		"gb",           // keyboard, by its ID
		"",             // Wi-Fi: connected already, so no other network
		"london",       // time zone: one match
		"",             // ... use it
		"y",            // another account
		"Grace Hopper", // full name
		"",             // account name: the suggestion
		pw, pw,         // password, twice
		"",        // encrypt the home folder: yes
		"F00-B4R", // ... the recovery key's end, wrong
		typeBack,  // ... and right, in lower case without the dash
		"studio",  // computer name
		"",        // remote sign-in: no
		"n",       // check for updates: no
	)
	if code := a.run(); code != exitOK {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	text := out.String()
	t.Log("\n" + text)
	for _, want := range []string{
		"Keyboard  (1 of 8)", "Now: Connected to Home",
		"Use Europe/London (Britain (UK), Guernsey, Isle of Man, Jersey)?",
		"Account name [grace]:", "recovery key", "Write the recovery key down",
		"type its last two groups: That isn't how it ends. Here it is again", "That's right.",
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
	// The recovery key's end was typed back right, so it's checked.
	if st, _ := sys.HomeState(system.User{Name: "grace", Home: "/home/grace"}); st.RecoveryKeyChecked.IsZero() {
		t.Error("the recovery key wasn't recorded as checked")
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

// recorder answers calls, and keeps them.
type recorder struct{ calls []protocol.Request }

func (r *recorder) Do(req protocol.Request) (protocol.Response, error) {
	r.calls = append(r.calls, req)
	return protocol.Response{OK: true}, nil
}

func TestCheckWrittenDown(t *testing.T) {
	const key = "7KQ2-M9XD-0A1B-C2D3-E4F5-G6H7"
	for _, c := range []struct {
		input string
		right bool
		err   error
		want  []string
	}{
		{"e4f5-g6h7\n", true, nil, []string{"That's right."}},
		{"G6H7\nE4F5G6H7\n", true, nil, []string{"That isn't how it ends", "  " + key, "That's right."}},
		{"x\ny\nz\n", false, nil, []string{"Make a new recovery key once you can write it down: ut encryption new-recovery-key ada"}},
		{"", false, errStopped, []string{"Make a new recovery key"}},
	} {
		out := &strings.Builder{}
		rec := &recorder{}
		right, err := checkWrittenDown(rec, bufio.NewReader(strings.NewReader(c.input)), out, "ada", key)
		if right != c.right || err != c.err {
			t.Errorf("%q: %v, %v, want %v, %v", c.input, right, err, c.right, c.err)
		}
		for _, w := range c.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%q: didn't say %q:\n%s", c.input, w, out)
			}
		}
		if strings.Count(out.String(), typeBackPrompt) > typeBackTries {
			t.Errorf("%q: asked more than %d times:\n%s", c.input, typeBackTries, out)
		}
		// Only a key typed back right is recorded as checked.
		switch {
		case c.right && (len(rec.calls) != 1 || rec.calls[0].Command != "encryption check-recovery-key" ||
			rec.calls[0].Args["recovery-key"] != key || rec.calls[0].Args["name"] != "ada"):
			t.Errorf("%q: recorded %+v", c.input, rec.calls)
		case !c.right && len(rec.calls) != 0:
			t.Errorf("%q: recorded a check after a miss: %+v", c.input, rec.calls)
		}
	}
}
