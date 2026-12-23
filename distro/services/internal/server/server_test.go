package server_test

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/cli"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/server"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func TestOverSocket(t *testing.T) {
	sys := system.NewFake()
	j, _ := journal.Open("")
	e := core.New(j, commands.Effects(sys), core.Policy{})
	commands.Install(e, sys)

	sock := filepath.Join(t.TempDir(), "utd.sock")
	l, err := server.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go (&server.Server{Engine: e}).Serve(l)

	// A watcher on its own connection.
	w, err := cli.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	events := make(chan protocol.Event, 1)
	go w.Watch("", func(ev protocol.Event) bool { events <- ev; return false })
	time.Sleep(100 * time.Millisecond) // let the watch start

	c, err := cli.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	specs, err := c.Registry()
	if err != nil || len(specs) < 10 {
		t.Fatalf("registry: %d specs, err %v", len(specs), err)
	}
	// A change the caller may make: root changes a system setting, and
	// anyone else, such as CI's runner, their own account's full name.
	req := protocol.Request{Op: protocol.OpCall, Command: "service enable", Args: map[string]string{"name": "ntpd"}}
	done := "Enabled ntpd"
	if os.Getuid() != 0 {
		me, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		if err := sys.AddUser(system.User{Name: me.Username, UID: 1500, GID: 1500, Home: "/home/" + me.Username, Shell: "/bin/sh"}); err != nil {
			t.Fatal(err)
		}
		req = protocol.Request{Op: protocol.OpCall, Command: "user set-full-name", Args: map[string]string{"name": me.Username, "full-name": "Test Runner"}}
		done = "full name to Test Runner"
	}
	resp, err := c.Do(req)
	if err != nil || !resp.OK {
		t.Fatalf("call: %+v, err %v", resp, err)
	}
	// The caller is identified from the socket, not from the request.
	if want := os.Getuid(); resp.Change.Actor.UID != want {
		t.Fatalf("recorded uid %d, want %d", resp.Change.Actor.UID, want)
	}

	select {
	case ev := <-events:
		if !strings.Contains(ev.Text, done) {
			t.Fatalf("event %q", ev.Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the watcher saw no event")
	}
}
