package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

const adaPW = "ada's password"

var (
	root = core.Actor{Actor: journal.Actor{UID: 0, User: "root", Kind: "person"}, Root: true}
	ada  = core.Actor{Actor: journal.Actor{UID: 1001, User: "ada", Kind: "person"}}
)

// engineCaller sends requests to an engine as root, as utd does for
// pam_exec, and keeps the commands it was sent.
type engineCaller struct {
	e    *core.Engine
	sent []protocol.Request
	fail string // a command to answer with a broken connection
}

func (c *engineCaller) Do(req protocol.Request) (protocol.Response, error) {
	c.sent = append(c.sent, req)
	if req.Command == c.fail {
		return protocol.Response{}, errors.New("connection reset")
	}
	return c.e.Call(root, req), nil
}

func setup(t *testing.T) (*system.Fake, *core.Engine, *engineCaller) {
	t.Helper()
	sys := system.NewFake()
	j, err := journal.Open("")
	if err != nil {
		t.Fatal(err)
	}
	e := core.New(j, commands.Effects(sys), core.Policy{})
	commands.Install(e, sys)
	return sys, e, &engineCaller{e: e}
}

func run(c *engineCaller, password string) (string, string) {
	var out, log strings.Builder
	signIn(c, "ada", password, &out, func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) })
	return out.String(), log.String()
}

func ask(t *testing.T, e *core.Engine) {
	t.Helper()
	resp := e.Call(ada, protocol.Request{Op: protocol.OpCall, Command: "encryption on",
		Args: map[string]string{"name": "ada", "at-sign-in": "true"}})
	if !resp.OK {
		t.Fatalf("encryption on --at-sign-in: %s", resp.Error.Message)
	}
}

func TestNothingWaiting(t *testing.T) {
	sys, _, c := setup(t)
	out, log := run(c, adaPW)
	if out != "" || log != "" {
		t.Fatalf("out %q, log %q", out, log)
	}
	// The password isn't sent anywhere when nothing is waiting for it.
	for _, req := range c.sent {
		if req.Command != "encryption status" {
			t.Fatalf("sent %s", req.Command)
		}
	}
	if sys.HomeKey("ada") != "" {
		t.Fatal("encrypted without being asked")
	}
}

func TestEncrypts(t *testing.T) {
	sys, e, c := setup(t)
	ask(t, e)
	out, log := run(c, adaPW)
	for _, want := range []string{"Encrypting your home folder", "Your home folder is encrypted", "can't be recovered"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(log, "encrypted ada's home folder") || strings.Contains(log, adaPW) {
		t.Errorf("log: %q", log)
	}
	if sys.HomeKey("ada") != adaPW {
		t.Fatal("not encrypted with ada's password")
	}

	// Next time there's nothing to do.
	c.sent = nil
	if out, _ := run(c, adaPW); out != "" || len(c.sent) != 1 {
		t.Fatalf("second sign-in: %q, sent %d", out, len(c.sent))
	}
}

func TestSaysWhyItWaits(t *testing.T) {
	sys, e, c := setup(t)
	ask(t, e)
	sys.SetSignedIn("ada", true)
	out, log := run(c, adaPW)
	if !strings.Contains(out, "signed in somewhere else") || !strings.Contains(log, "didn't encrypt ada's home folder") {
		t.Fatalf("out %q, log %q", out, log)
	}
	if strings.Contains(out, "Encrypting your home folder") {
		t.Fatalf("said it was starting:\n%s", out)
	}
	if st, _ := sys.HomeState(mustUser(t, sys, "ada")); st.Encrypted || !st.EncryptAtSignIn {
		t.Fatalf("after waiting: %+v", st)
	}
}

func TestReportsFailures(t *testing.T) {
	sys, e, c := setup(t)
	ask(t, e)
	c.fail = "encryption sign-in"
	out, log := run(c, adaPW)
	for _, want := range []string{"wasn't encrypted", "connection reset", "tried again", "ut encryption off ada"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(log, "couldn't encrypt") {
		t.Errorf("log: %q", log)
	}

	sys.Fail["encrypt"] = errors.New("disk full")
	c.fail = ""
	out, _ = run(c, adaPW)
	if !strings.Contains(out, "wasn't encrypted") || !strings.Contains(out, "disk full") {
		t.Errorf("output: %q", out)
	}

	// Without the status there's nothing to go on, so it stays quiet.
	c.fail = "encryption status"
	if out, log := run(c, adaPW); out != "" || !strings.Contains(log, "can't read") {
		t.Fatalf("out %q, log %q", out, log)
	}
}

func mustUser(t *testing.T, sys *system.Fake, name string) system.User {
	t.Helper()
	us, err := sys.Users()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range us {
		if u.Name == name {
			return u
		}
	}
	t.Fatalf("no account %s", name)
	return system.User{}
}
