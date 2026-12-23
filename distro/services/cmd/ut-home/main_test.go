package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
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
// ut-home, and keeps the commands it was sent.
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
	out, log, _ := runShown(c, password)
	return out, log
}

func runShown(c *engineCaller, password string) (string, string, bool) {
	var out, log strings.Builder
	shown := signIn(c, "ada", password, &out, func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) })
	return out.String(), log.String(), shown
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
	if st, _ := sys.HomeState(mustUser(t, sys, "ada")); st.Encrypted {
		t.Fatal("encrypted without being asked")
	}
}

func TestEncrypts(t *testing.T) {
	sys, e, c := setup(t)
	ask(t, e)
	out, log, shown := runShown(c, adaPW)
	for _, want := range []string{"Encrypting your home folder", "Your home folder is encrypted", "Your recovery key: ",
		"If you forget your password, it opens your home folder", "It isn't shown again"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	rk := regexp.MustCompile(`Your recovery key: (\S+)`).FindStringSubmatch(out)
	if !shown || rk == nil || !sys.HomeRecoversWith("ada", rk[1]) {
		t.Fatalf("no working recovery key was shown (shown %v):\n%s", shown, out)
	}
	if !strings.Contains(log, "encrypted ada's home folder") || strings.Contains(log, adaPW) || strings.Contains(log, rk[1]) {
		t.Errorf("log: %q", log)
	}
	if !sys.HomeOpensWith("ada", adaPW) {
		t.Fatal("it doesn't open with ada's password")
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

// writeKeyFile makes ada's key file in a new folder.
func writeKeyFile(t *testing.T, user, password string) (dir string, key []byte, recoveryKey string) {
	t.Helper()
	dir = t.TempDir()
	key, _ = homekey.NewKey()
	recoveryKey, pub, _ := homekey.NewRecoveryKey()
	f, err := homekey.New(user, key, password, 1000, pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := homekey.Write(filepath.Join(dir, "ada"), f); err != nil {
		t.Fatal(err)
	}
	return dir, key, recoveryKey
}

func TestOpensTheKey(t *testing.T) {
	dir, key, _ := writeKeyFile(t, "ada", adaPW)
	var log strings.Builder
	logf := func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) }

	var out bytes.Buffer
	if r := openKey(dir, "ada", adaPW, &out, logf); r != exitOK || out.String() != homekey.Passphrase(key)+"\n" {
		t.Fatalf("exit %d, printed %q", r, out.String())
	}
	out.Reset()
	if r := openKey(dir, "ada", "not it", &out, logf); r != exitWrong || out.Len() != 0 {
		t.Fatalf("wrong password: exit %d, printed %q", r, out.String())
	}
	for _, name := range []string{"grace", "", "..", "../ada"} {
		if r := openKey(dir, name, adaPW, &out, logf); r != exitFailed || out.Len() != 0 {
			t.Errorf("%q: exit %d, printed %q", name, r, out.String())
		}
	}
	// A key file passed off as another account's doesn't open.
	other, _, _ := writeKeyFile(t, "grace", adaPW)
	if r := openKey(other, "ada", adaPW, &out, logf); r != exitFailed || !strings.Contains(log.String(), "is grace's key file") {
		t.Fatalf("grace's key file as ada's: exit %d, log %q", r, log.String())
	}
	if strings.Contains(log.String(), adaPW) {
		t.Fatal("the password is in the log")
	}
}

func TestRekeys(t *testing.T) {
	dir, key, rk := writeKeyFile(t, "ada", adaPW)
	logf := func(string, ...any) {}
	before, _ := os.ReadFile(filepath.Join(dir, "ada"))
	if r := rekey(dir, "ada", "not it", "new password", logf); r != exitWrong {
		t.Fatalf("wrong current password: exit %d", r)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "ada")); !bytes.Equal(before, after) {
		t.Fatal("a refused rekey changed the key file")
	}
	if r := rekey(dir, "ada", adaPW, "new password", logf); r != exitOK {
		t.Fatalf("exit %d", r)
	}
	f, err := homekey.Read(filepath.Join(dir, "ada"))
	if err != nil {
		t.Fatal(err)
	}
	if k, err := f.Unlock("new password"); err != nil || !bytes.Equal(k, key) {
		t.Fatalf("the new password: %v", err)
	}
	if _, err := f.Unlock(adaPW); err == nil {
		t.Fatal("the old password still opens it")
	}
	if k, err := f.Recover(rk); err != nil || !bytes.Equal(k, key) {
		t.Fatalf("the recovery key: %v", err)
	}
}

// A recovery key typed back right at sign-in is recorded as checked; one
// that isn't is asked about at sign-in a day later, and a checked one
// half a year later.
func TestRecoveryKeyCheckIn(t *testing.T) {
	sys, e, c := setup(t)
	resp := e.Call(root, protocol.Request{Op: protocol.OpCall, Command: "encryption on",
		Args: map[string]string{"name": "ada", "password": adaPW}})
	if !resp.OK {
		t.Fatalf("encryption on: %s", resp.Error.Message)
	}
	rk := regexp.MustCompile(`[0-9A-Z]{4}(-[0-9A-Z]{4}){5}`).FindString(string(resp.Data))
	checkIn := func(after time.Duration) string {
		now := time.Now().Add(after)
		sys.SetClock(func() time.Time { return now })
		var out strings.Builder
		checkIn(c, "ada", now, &out, func(string, ...any) {})
		return out.String()
	}
	if out := checkIn(time.Hour); out != "" {
		t.Fatalf("asked about a key made an hour ago:\n%s", out)
	}
	out := checkIn(25 * time.Hour)
	for _, want := range []string{"hasn't been checked", "ut encryption check-recovery-key ada", "ut encryption new-recovery-key ada"} {
		if !strings.Contains(out, want) {
			t.Fatalf("didn't say %q:\n%s", want, out)
		}
	}

	var log strings.Builder
	logf := func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) }
	other, _, _ := homekey.NewRecoveryKey()
	if recordChecked(c, "ada", other, logf) != exitFailed || !strings.Contains(log.String(), "can't record") {
		t.Fatalf("another key was recorded: %s", log.String())
	}
	if recordChecked(c, "ada", rk, logf) != exitOK {
		t.Fatalf("the key wasn't recorded: %s", log.String())
	}
	if strings.Contains(log.String(), rk) {
		t.Fatal("the recovery key was logged")
	}
	if out := checkIn(100 * 24 * time.Hour); out != "" {
		t.Fatalf("asked about a key checked 100 days ago:\n%s", out)
	}
	if out := checkIn(200 * 24 * time.Hour); !strings.Contains(out, "was last checked on") {
		t.Fatalf("didn't ask about a key checked 200 days ago:\n%s", out)
	}
}

// unlockRecorder stands in for the host, and keeps the key it's given.
type unlockRecorder struct {
	sys *system.Fake
	key []byte
	err error
}

func (u *unlockRecorder) Users() ([]system.User, error) { return u.sys.Users() }
func (u *unlockRecorder) UnlockHomeWithKey(_ system.User, key []byte) error {
	u.key = bytes.Clone(key)
	return u.err
}

func TestMount(t *testing.T) {
	sys, _, _ := setup(t)
	h := &unlockRecorder{sys: sys}
	var log strings.Builder
	logf := func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) }
	key, _ := homekey.NewKey()
	if mount(h, "ada", homekey.Passphrase(key), logf) != exitOK || !bytes.Equal(h.key, key) {
		t.Fatalf("didn't unlock with the key: %s", log.String())
	}
	if mount(h, "ada", "not a key", logf) != exitFailed || mount(h, "nobody", homekey.Passphrase(key), logf) != exitFailed {
		t.Fatal("unlocked with a bad key or for nobody")
	}
	h.err = errors.New("zfs said no")
	if mount(h, "ada", homekey.Passphrase(key), logf) != exitFailed || !strings.Contains(log.String(), "zfs said no") {
		t.Fatalf("a failure wasn't logged: %s", log.String())
	}
	if strings.Contains(log.String(), homekey.Passphrase(key)) {
		t.Fatal("the key was logged")
	}
}
