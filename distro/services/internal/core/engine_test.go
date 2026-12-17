package core_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

var (
	root   = core.Actor{Actor: journal.Actor{UID: 0, User: "root", Kind: "person"}, Root: true}
	alice  = core.Actor{Actor: journal.Actor{UID: 1001, User: "alice", Kind: "person"}}
	agent  = core.Actor{Actor: journal.Actor{UID: 900, User: "_agent", Kind: "agent"}}
	policy = core.Policy{AgentUsers: map[string]bool{"_agent": true}}
)

func newEngine(t *testing.T, sys system.System, journalPath string, p core.Policy) *core.Engine {
	t.Helper()
	j, err := journal.Open(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	e := core.New(j, commands.Effects(sys), p)
	commands.Install(e, sys)
	return e
}

func call(e *core.Engine, a core.Actor, command string, args map[string]string, opts ...func(*protocol.Request)) protocol.Response {
	req := protocol.Request{Op: protocol.OpCall, Command: command, Args: args}
	for _, o := range opts {
		o(&req)
	}
	return e.Call(a, req)
}

func dryRun(r *protocol.Request)  { r.DryRun = true }
func confirm(r *protocol.Request) { r.Confirm = true }

func wantOK(t *testing.T, resp protocol.Response) protocol.Response {
	t.Helper()
	if !resp.OK {
		t.Fatalf("want success, got %s: %s", resp.Error.Code, resp.Error.Message)
	}
	return resp
}

func wantErr(t *testing.T, resp protocol.Response, code string) protocol.Response {
	t.Helper()
	if resp.OK {
		t.Fatalf("want error %s, got success: %s", code, resp.Text)
	}
	if resp.Error.Code != code {
		t.Fatalf("want error %s, got %s: %s", code, resp.Error.Code, resp.Error.Message)
	}
	return resp
}

func rc(t *testing.T, sys *system.Fake, name string) string {
	t.Helper()
	v, set, _ := sys.RCGet(name)
	if !set {
		return "<unset>"
	}
	return v
}

func TestEnableAndUndo(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	resp := wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
	if resp.Change == nil || resp.Change.ID != 1 {
		t.Fatalf("want change 1, got %+v", resp.Change)
	}
	if got := rc(t, sys, "ntpd_enable"); got != "YES" {
		t.Fatalf("ntpd_enable = %s, want YES", got)
	}

	// Enabling again changes nothing and records nothing.
	resp = wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
	if resp.Change != nil || !strings.Contains(resp.Text, "already enabled") {
		t.Fatalf("second enable: want no change, got %q %+v", resp.Text, resp.Change)
	}

	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if got := rc(t, sys, "ntpd_enable"); got != "<unset>" {
		t.Fatalf("after undo ntpd_enable = %s, want it unset as before", got)
	}
	wantErr(t, call(e, root, "undo", map[string]string{"change": "1"}), protocol.ErrAlreadyUndone)

	// Undoing the undo redoes the change, after which it can be undone again.
	wantOK(t, call(e, root, "undo", map[string]string{"change": "2"}))
	if got := rc(t, sys, "ntpd_enable"); got != "YES" {
		t.Fatalf("after redo ntpd_enable = %s, want YES", got)
	}
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if got := rc(t, sys, "ntpd_enable"); got != "<unset>" {
		t.Fatalf("after second undo ntpd_enable = %s, want unset", got)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "system rename", map[string]string{"name": "studio"}, dryRun))
	if len(resp.Plan) != 2 || resp.Change != nil {
		t.Fatalf("want a two-step plan and no change, got %+v", resp)
	}
	if h, _ := sys.Hostname(); h != "untitled" {
		t.Fatalf("dry run renamed the system to %s", h)
	}
	if n := len(e.Specs()); n == 0 {
		t.Fatal("no commands registered")
	}
}

func TestUndoRefusesWhenChangedSince(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
	wantOK(t, call(e, root, "service disable", map[string]string{"name": "ntpd"}))

	resp := wantErr(t, call(e, root, "undo", map[string]string{"change": "1"}), protocol.ErrConflict)
	if !strings.Contains(resp.Error.Fix, "2") {
		t.Fatalf("fix should name the later change 2: %q", resp.Error.Fix)
	}
	if got := rc(t, sys, "ntpd_enable"); got != "NO" {
		t.Fatalf("refused undo still changed ntpd_enable to %s", got)
	}

	// Edits made outside the services are noticed too.
	sys.RCSet("ntpd_enable", "MAYBE")
	wantErr(t, call(e, root, "undo", map[string]string{"change": "2"}), protocol.ErrConflict)
}

func TestFailedChangeIsRolledBack(t *testing.T) {
	sys := system.NewFake()
	sys.Fail["hostname"] = errors.New("hostname: permission denied")
	e := newEngine(t, sys, "", policy)

	resp := wantErr(t, call(e, root, "system rename", map[string]string{"name": "studio"}), protocol.ErrFailed)
	if !strings.Contains(resp.Error.Message, "taken back") {
		t.Fatalf("message should say earlier steps were taken back: %q", resp.Error.Message)
	}
	if got := rc(t, sys, "hostname"); got != "untitled" {
		t.Fatalf("rc.conf hostname = %s after a failed rename, want untitled", got)
	}
	if got := call(e, root, "history", nil).Text; got != "No changes yet." {
		t.Fatalf("a failed change was recorded in history: %q", got)
	}
}

func TestPermissions(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", core.Policy{
		AgentUsers:         map[string]bool{"_agent": true},
		AgentNeedsApproval: map[string]bool{"system": true},
	})
	ntpd := map[string]string{"name": "ntpd"}
	sshd := map[string]string{"name": "sshd"}

	// Reading never asks.
	wantOK(t, call(e, alice, "service list", nil))
	wantOK(t, call(e, agent, "history", nil))

	// System changes: a person needs to be an administrator...
	wantErr(t, call(e, alice, "service enable", ntpd), protocol.ErrApproval)
	// ...but dry runs show the plan and say approval is needed.
	resp := wantOK(t, call(e, alice, "service enable", ntpd, dryRun))
	if resp.Needs != protocol.NeedsApproval || len(resp.Plan) != 1 {
		t.Fatalf("dry run: want plan with needs=approval, got needs=%q plan=%v", resp.Needs, resp.Plan)
	}
	// The agent may make undoable system changes on its own...
	resp = wantOK(t, call(e, agent, "service enable", ntpd))
	if resp.Change.Actor.Kind != "agent" {
		t.Fatalf("history should record the agent, got %+v", resp.Change.Actor)
	}
	// ...except in areas set to need approval.
	wantErr(t, call(e, agent, "system rename", map[string]string{"name": "x"}), protocol.ErrApproval)

	// Security-sensitive: sshd gives remote access.
	wantErr(t, call(e, agent, "service enable", sshd), protocol.ErrApproval)
	wantErr(t, call(e, alice, "service enable", sshd), protocol.ErrApproval)
	wantOK(t, call(e, root, "service enable", sshd))
	// Undoing a security-sensitive change is security-sensitive too.
	wantErr(t, call(e, agent, "undo", map[string]string{"change": "2"}), protocol.ErrApproval)

	// Irreversible: the agent can't, and people must confirm.
	snap := wantOK(t, call(e, root, "snapshot create", map[string]string{"label": "test"}))
	name := snap.Change.Effects[0].Target
	del := map[string]string{"name": name}
	wantErr(t, call(e, agent, "snapshot delete", del, confirm), protocol.ErrApproval)
	wantErr(t, call(e, root, "snapshot delete", del), protocol.ErrConfirmation)
	resp = wantOK(t, call(e, root, "snapshot delete", del, dryRun))
	if resp.Needs != protocol.NeedsConfirmation {
		t.Fatalf("dry run of an irreversible change: needs=%q, want confirmation", resp.Needs)
	}
	resp = wantOK(t, call(e, root, "snapshot delete", del, confirm))
	if !strings.Contains(resp.Text, "can't be undone") {
		t.Fatalf("irreversible change should say so: %q", resp.Text)
	}
}

func TestHistorySurvivesRestart(t *testing.T) {
	sys := system.NewFake()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	e := newEngine(t, sys, path, policy)
	wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"},
		func(r *protocol.Request) { r.Reason = "keep time" }))

	// A new engine, as after a reboot, can still undo the change.
	e = newEngine(t, sys, path, policy)
	resp := wantOK(t, call(e, root, "history", nil))
	if !strings.Contains(resp.Text, "keep time") {
		t.Fatalf("history lost the reason: %q", resp.Text)
	}
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	if got := rc(t, sys, "ntpd_enable"); got != "<unset>" {
		t.Fatalf("ntpd_enable = %s after undo across restart", got)
	}
}

func TestWatchersSeeChanges(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	events, cancel := e.Subscribe("service")
	defer cancel()
	other, cancelOther := e.Subscribe("snapshot")
	defer cancelOther()

	wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
	wantOK(t, call(e, root, "undo", map[string]string{"change": "1"}))
	for _, want := range []string{"Enabled ntpd", "Undid change 1"} {
		ev := <-events
		if !strings.Contains(ev.Text, want) {
			t.Fatalf("event %q, want one about %q", ev.Text, want)
		}
	}
	select {
	case ev := <-other:
		t.Fatalf("snapshot watcher got a service event: %q", ev.Text)
	default:
	}
}

func TestUsageErrors(t *testing.T) {
	e := newEngine(t, system.NewFake(), "", policy)
	wantErr(t, call(e, root, "service frobnicate", nil), protocol.ErrUsage)
	wantErr(t, call(e, root, "service enable", nil), protocol.ErrUsage)
	wantErr(t, call(e, root, "service enable", map[string]string{"name": "nosuch"}), protocol.ErrNotFound)
	wantErr(t, call(e, root, "system rename", map[string]string{"name": "bad name!"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "history", map[string]string{"limit": "lots"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "undo", map[string]string{"change": "99"}), protocol.ErrNotFound)
}

// Scripts with no enable setting, such as dhclient's, are left out of
// the list, and a service whose status can't be read is named at the end
// rather than failing the whole list.
func TestServiceListSkipsScriptsThatNeedMore(t *testing.T) {
	sys := system.NewFake()
	sys.Fail["status ntpd"] = errors.New("ntpd: status failed")
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "service list", nil))
	if !strings.Contains(resp.Text, "sshd") {
		t.Fatalf("sshd is missing:\n%s", resp.Text)
	}
	if strings.Contains(resp.Text, "dhclient") {
		t.Fatalf("dhclient has no enable setting, so it isn't a service to list:\n%s", resp.Text)
	}
	if !strings.Contains(resp.Text, "status couldn't be read: ntpd") {
		t.Fatalf("ntpd should be named as left out:\n%s", resp.Text)
	}
}

// Stopping waits for the change in progress and refuses new ones, so a
// change is never cut off halfway.
func TestStopWaitsForChange(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	release := make(chan struct{})
	e.Register(&core.Command{
		Spec: registry.Spec{Name: "test slow", Tier: registry.TierSystem, Changes: true},
		Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
			<-release
			return &core.Plan{Unchanged: "Nothing to do."}, nil
		},
	})
	done := make(chan protocol.Response)
	go func() { done <- call(e, root, "test slow", nil) }()
	stopped := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond) // let the change start first
		e.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned while a change was in progress")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	wantOK(t, <-done)
	<-stopped
	resp := wantErr(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}), protocol.ErrBusy)
	if !strings.Contains(resp.Error.Message, "stopping") {
		t.Fatalf("got %q", resp.Error.Message)
	}
	// Reading still works.
	wantOK(t, call(e, alice, "service status", map[string]string{"name": "ntpd"}))
}

// Startup tasks such as netif run once when the computer starts.  They
// have no status, so they're listed apart and can't be started or
// stopped.
func TestStartupTasks(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)

	resp := wantOK(t, call(e, alice, "service list", nil))
	if !strings.Contains(resp.Text, "\nRun once at startup: motd, netif") {
		t.Fatalf("list:\n%s", resp.Text)
	}
	for _, line := range strings.Split(resp.Text, "\n") {
		if strings.HasPrefix(line, "netif ") || strings.HasPrefix(line, "motd ") {
			t.Fatalf("startup tasks should be listed apart:\n%s", resp.Text)
		}
	}
	resp = wantOK(t, call(e, alice, "service list", map[string]string{"enabled": "true"}))
	if !strings.Contains(resp.Text, "Run once at startup: netif") || strings.Contains(resp.Text, "motd") {
		t.Fatalf("enabled list:\n%s", resp.Text)
	}
	resp = wantOK(t, call(e, alice, "service status", map[string]string{"name": "netif"}))
	if !strings.Contains(resp.Text, "enabled   runs once at startup") {
		t.Fatalf("status: %q", resp.Text)
	}
	for _, verb := range []string{"start", "stop"} {
		resp = wantErr(t, call(e, root, "service "+verb, map[string]string{"name": "netif"}), protocol.ErrUsage)
		if !strings.Contains(resp.Error.Message, "nothing to "+verb) {
			t.Fatalf("%s: %q", verb, resp.Error.Message)
		}
	}
	// Enabling and disabling still works: it decides whether it runs.
	wantOK(t, call(e, root, "service disable", map[string]string{"name": "netif"}))
}

// A change that would have to wait for a long one, such as installing
// updates, gives up quickly and says what's in the way.
func TestBusy(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	e.BusyWait = 20 * time.Millisecond
	started, release := make(chan struct{}), make(chan struct{})
	e.Register(&core.Command{
		Spec: registry.Spec{Name: "test slow", Tier: registry.TierSystem, Changes: true},
		Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
			close(started)
			<-release
			return &core.Plan{Unchanged: "Nothing to do."}, nil
		},
	})
	done := make(chan protocol.Response)
	go func() { done <- call(e, root, "test slow", nil) }()
	<-started

	resp := wantErr(t, call(e, alice, "service enable", map[string]string{"name": "ntpd"}), protocol.ErrBusy)
	if !strings.Contains(resp.Error.Message, "(ut test slow, by root, for ") {
		t.Fatalf("got %q", resp.Error.Message)
	}
	if rc(t, sys, "ntpd_enable") != "<unset>" {
		t.Fatal("a busy change must change nothing")
	}
	// Reading doesn't wait.
	wantOK(t, call(e, alice, "service status", map[string]string{"name": "ntpd"}))

	close(release)
	wantOK(t, <-done)
	wantOK(t, call(e, root, "service enable", map[string]string{"name": "ntpd"}))
}
