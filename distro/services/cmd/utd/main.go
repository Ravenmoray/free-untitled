// Command utd is the system services daemon.  It is the only program that
// changes the system on behalf of the desktop, the ut command line and
// the AI agent, which keeps all three equal.  See distro/DESIGN.md.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/commands"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/server"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func set(list string) map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Split(list, ",") {
		if s = strings.TrimSpace(s); s != "" {
			m[s] = true
		}
	}
	return m
}

func main() {
	socket := flag.String("socket", protocol.DefaultSocket, "UNIX socket to listen on")
	journalPath := flag.String("journal", "/var/db/utd/journal.jsonl", "change history file")
	fake := flag.Bool("fake", false, "use an in-memory system instead of this machine (for testing)")
	agentUsers := flag.String("agent-users", "", "comma-separated accounts the AI agent runs as")
	agentApproval := flag.String("agent-needs-approval", "",
		"comma-separated areas where the agent needs approval even for changes that can be undone")
	flag.Parse()

	logger := log.New(os.Stderr, "", 0)
	var sys system.System = system.NewHost()
	if *fake {
		sys = system.NewFake()
	}
	j, err := journal.Open(*journalPath)
	if err != nil {
		logger.Fatalf("can't open the change history: %v", err)
	}
	if !*fake {
		warnIfInsideBootEnv(logger, filepath.Dir(*journalPath))
	}
	policy := core.Policy{AgentUsers: set(*agentUsers), AgentNeedsApproval: set(*agentApproval)}
	if policy.AgentUsers["root"] {
		logger.Fatalf("the agent must not run as root")
	}
	engine := core.New(j, commands.Effects(sys), policy)
	commands.Install(engine, sys)
	repairHomes(logger, sys)

	l, err := server.Listen(*socket)
	if err != nil {
		logger.Fatalf("can't listen on %s: %v", *socket, err)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigs
		l.Close()
	}()
	logger.Printf("listening on %s", *socket)
	srv := &server.Server{Engine: engine, AgentUsers: policy.AgentUsers, Log: logger}
	if err := srv.Serve(l); err != nil {
		logger.Fatal(err)
	}
	// Let a change in progress, such as an update, finish first.
	engine.Stop()
	logger.Printf("stopped")
}

// repairHomes tidies up after a home folder's move into or out of
// encryption that was cut off, by a power cut say.  Nothing else moves
// home folders, and none is being moved before utd answers requests.
func repairHomes(logger *log.Logger, sys system.System) {
	users, err := sys.Users()
	if err != nil {
		logger.Printf("can't check home folders: %v", err)
		return
	}
	for _, u := range users {
		if !u.Person() {
			continue
		}
		did, err := sys.RepairHome(u)
		if did != "" {
			logger.Printf("tidied up %s's home folder after a move that was cut off: %s", u.Name, did)
		}
		if err != nil {
			logger.Printf("can't tidy up %s's home folder: %v", u.Name, err)
		}
	}
}

// warnIfInsideBootEnv warns when the history is on the root file system.
// An update copies the root file system to a new boot environment, so the
// history would be copied too and the two copies would go their separate
// ways.  distro/mkimage.sh gives it a ZFS dataset of its own.
func warnIfInsideBootEnv(logger *log.Logger, dir string) {
	var st, root syscall.Stat_t
	if syscall.Stat(dir, &st) != nil || syscall.Stat("/", &root) != nil {
		return
	}
	if st.Dev == root.Dev {
		logger.Printf("warning: %s is on the root file system, so updates will split the change history between versions of the system; give it a ZFS dataset of its own", dir)
	}
}
