package commands

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// All returns every command, backed by the given system.
func All(sys system.System) []*core.Command {
	var out []*core.Command
	out = append(out, systemCommands(sys)...)
	out = append(out, serviceCommands(sys)...)
	out = append(out, snapshotCommands(sys)...)
	out = append(out, userCommands(sys)...)
	out = append(out, networkCommands(sys)...)
	out = append(out, wifiCommands(sys)...)
	out = append(out, updateCommands(sys)...)
	out = append(out, encryptionCommands(sys)...)
	out = append(out, regionCommands(sys)...)
	out = append(out, suggestNameCommand(sys))
	out = append(out, setupCommands(sys)...)
	out = append(out, crashDumpCommands(sys)...)
	out = append(out, sshKeyCommands(sys)...)
	return out
}

// Install registers every command with an engine, and the guards that
// keep any change, undo included, from leaving the system unusable.
func Install(e *core.Engine, sys system.System) {
	e.Register(All(sys)...)
	e.Guard(keepAdmins(sys))
	e.SystemVersion(runningVersion(sys))
}

func cut(s, sep string) (string, string, bool) { return strings.Cut(s, sep) }

// ---- system -------------------------------------------------------------

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

func systemCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "system info",
				Summary: "Show the system's name, versions and uptime",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				info, err := sys.Info()
				if err != nil {
					return nil, err
				}
				zone, err := sys.TimeZone()
				if err != nil {
					return nil, err
				}
				if zone == "" {
					zone = "UTC"
				}
				kb, err := sys.Keyboard()
				if err != nil {
					return nil, err
				}
				text := fmt.Sprintf("%s\nFreeBSD:   %s (kernel %s, %s)\nHost name: %s\nUp:        %s\nTime zone: %s\nKeyboard:  %s",
					info.Name, info.FreeBSDVersion, info.Kernel, info.Machine,
					info.Hostname, info.Uptime, zone, keyboardName(kb))
				// Systems not on ZFS boot environments just don't say.
				if envs, err := sys.BootEnvs(); err == nil {
					running, next := pendingVersion(envs)
					if running != "" {
						text += "\nVersion:   " + running
					}
					if next != "" {
						text += fmt.Sprintf("\nRestart to start %s.", next)
					}
				}
				return &core.Result{Text: text, Data: struct {
					system.Info
					TimeZone string `json:"time_zone"`
					Keyboard string `json:"keyboard"`
				}{info, zone, kb}}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "system rename",
				Summary: "Change the computer's name on the network",
				Args: []registry.Arg{
					{Name: "name", Kind: registry.String, Required: true, Positional: true,
						Help: "the new name, such as studio or studio.example.org"},
				},
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				if !hostnamePattern.MatchString(name) || len(name) > 253 {
					return nil, core.Usage("Use letters, digits and hyphens, with dots between parts.",
						"%q isn't a valid computer name.", name)
				}
				return &core.Plan{
					Intents: []core.Intent{
						{Kind: KindRC, Target: "hostname", To: effect.Is(name)},
						{Kind: KindHostname, Target: "hostname", To: effect.Is(name)},
					},
					Done:      "Renamed the system to " + name,
					Unchanged: "The system is already called " + name + ".",
				}, nil
			},
		},
	}
}

// ---- service ------------------------------------------------------------

// securityServices give remote access or control the firewall, so turning
// them on or off is security-sensitive.  See distro/DESIGN.md.
var securityServices = []string{"sshd", "pf", "pflog", "ipfw", "ipfilter", "inetd", "ftpd"}

func serviceTier(name string) registry.Tier {
	if slices.Contains(securityServices, name) {
		return registry.TierSecurity
	}
	return registry.TierSystem
}

type serviceStatus struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Running bool   `json:"running"`
	// Task is true for a startup task, which runs once when the computer
	// starts rather than staying running.
	Task  bool   `json:"task,omitempty"`
	RCVar string `json:"rcvar,omitempty"`
}

func serviceArg() registry.Arg {
	return registry.Arg{Name: "name", Kind: registry.String, Required: true, Positional: true,
		Help: "the service, such as sshd"}
}

func lookupService(sys system.System, name string) (rcvar string, err error) {
	names, err := sys.Services()
	if err != nil {
		return "", err
	}
	if !slices.Contains(names, name) {
		return "", core.NotFound("There is no service called %q. Run '%s service list' to see them.", name, core.CLIName)
	}
	return sys.ServiceRCVar(name)
}

func status(sys system.System, name string) (serviceStatus, error) {
	st := serviceStatus{Name: name}
	rcvar, err := sys.ServiceRCVar(name)
	if err != nil {
		return st, err
	}
	st.RCVar = rcvar
	if rcvar != "" {
		v, set, err := sys.RCGet(rcvar)
		if err != nil {
			return st, err
		}
		st.Enabled = set && isYes(v)
	}
	st.Running, err = sys.ServiceRunning(name)
	if errors.Is(err, system.ErrNoStatus) {
		st.Task, err = true, nil
	}
	return st, err
}

func isYes(v string) bool {
	switch strings.ToLower(v) {
	case "yes", "true", "on", "1":
		return true
	}
	return false
}

func describeStatus(st serviceStatus) string {
	enabled, running := "disabled", "stopped"
	if st.Enabled {
		enabled = "enabled"
	}
	switch {
	case st.Task:
		running = "runs once at startup"
	case st.Running:
		running = "running"
	}
	return fmt.Sprintf("%-20s %-9s %s", st.Name, enabled, running)
}

func serviceCommands(sys system.System) []*core.Command {
	enable := func(on bool) *core.Command {
		verb, done, value := "enable", "Enabled", "YES"
		summary := "Start a service automatically when the system boots"
		if !on {
			verb, done, value = "disable", "Disabled", "NO"
			summary = "Stop starting a service when the system boots"
		}
		return &core.Command{
			Spec: registry.Spec{
				Name: "service " + verb, Summary: summary,
				Args: []registry.Arg{serviceArg()},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				rcvar, err := lookupService(sys, name)
				if err != nil {
					return nil, err
				}
				if rcvar == "" {
					return nil, core.Usage("", "%s has no setting to %s it at boot.", name, verb)
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindRC, Target: rcvar, To: effect.Is(value)}},
					Tier:      serviceTier(name),
					Done:      done + " " + name,
					Unchanged: fmt.Sprintf("%s is already %sd.", name, verb),
				}, nil
			},
		}
	}
	run := func(on bool) *core.Command {
		verb, done := "start", "Started"
		summary := "Start a service now"
		if !on {
			verb, done = "stop", "Stopped"
			summary = "Stop a running service"
		}
		return &core.Command{
			Spec: registry.Spec{
				Name: "service " + verb, Summary: summary,
				Args: []registry.Arg{serviceArg()},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				if _, err := lookupService(sys, name); err != nil {
					return nil, err
				}
				if st, err := status(sys, name); err == nil && st.Task {
					return nil, core.Usage("", "%s runs once when the computer starts and doesn't keep running, so there's nothing to %s.", name, verb)
				}
				to := effect.Absent
				if on {
					to = effect.Is("")
				}
				state := "running"
				if !on {
					state = "stopped"
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindRunning, Target: name, To: to}},
					Tier:      serviceTier(name),
					Done:      done + " " + name,
					Unchanged: fmt.Sprintf("%s is already %s.", name, state),
				}, nil
			},
		}
	}
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "service list",
				Summary: "List services, whether they start at boot, and whether they're running",
				Args: []registry.Arg{
					{Name: "enabled", Kind: registry.Bool, Help: "only show services that start at boot"},
				},
				Tier: registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				names, err := sys.Services()
				if err != nil {
					return nil, err
				}
				// Each check runs the service's rc script, so a few
				// run at once.
				type row struct {
					st   serviceStatus
					err  error
					skip bool
				}
				rows := make([]row, len(names))
				var wg sync.WaitGroup
				slots := make(chan struct{}, 8)
				for i, n := range names {
					wg.Add(1)
					go func() {
						defer wg.Done()
						slots <- struct{}{}
						defer func() { <-slots }()
						// Scripts with no enable setting, such as
						// cleartmp, are steps of starting up rather
						// than services to turn on and off.
						rcvar, err := sys.ServiceRCVar(n)
						if err == nil && rcvar == "" {
							rows[i].skip = true
							return
						}
						rows[i].st, rows[i].err = status(sys, n)
					}()
				}
				wg.Wait()
				var list []serviceStatus
				var lines, tasks, unknown []string
				for i, r := range rows {
					switch {
					case r.skip:
						continue
					case r.err != nil:
						unknown = append(unknown, names[i])
						continue
					case a.Bool("enabled") && !r.st.Enabled:
						continue
					}
					list = append(list, r.st)
					if r.st.Task {
						tasks = append(tasks, r.st.Name)
						continue
					}
					lines = append(lines, describeStatus(r.st))
				}
				// Startup tasks have nothing to start or stop, so they
				// go after the services, by name only.
				if len(tasks) > 0 {
					lines = append(lines, "", "Run once at startup: "+strings.Join(tasks, ", "))
				}
				if len(unknown) > 0 {
					lines = append(lines, "", "Not shown, because their status couldn't be read: "+strings.Join(unknown, ", "))
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: list}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "service status",
				Summary: "Show whether a service starts at boot and whether it's running",
				Args:    []registry.Arg{serviceArg()},
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				name := a.String("name")
				if _, err := lookupService(sys, name); err != nil {
					return nil, err
				}
				st, err := status(sys, name)
				if err != nil {
					return nil, err
				}
				return &core.Result{Text: describeStatus(st), Data: st}, nil
			},
		},
		enable(true), enable(false), run(true), run(false),
	}
}

// ---- snapshot -----------------------------------------------------------

// The default snapshot dataset is the one that holds people's files, so a
// snapshot works like a point to go back to.
const homePath = "/home"

func snapshotDataset(sys system.System, a core.Args) (string, error) {
	if ds := a.String("dataset"); ds != "" {
		return ds, nil
	}
	ds, err := sys.DatasetFor(homePath)
	if err != nil {
		return "", fmt.Errorf("couldn't find the ZFS dataset for %s: %w", homePath, err)
	}
	return ds, nil
}

func datasetArg() registry.Arg {
	return registry.Arg{Name: "dataset", Kind: registry.String,
		Help: "the ZFS dataset (default: the one holding /home)"}
}

func snapshotCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "snapshot list",
				Summary: "List snapshots of people's files",
				Args:    []registry.Arg{datasetArg()},
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				ds, err := snapshotDataset(sys, a)
				if err != nil {
					return nil, err
				}
				snaps, err := sys.Snapshots(ds)
				if err != nil {
					return nil, err
				}
				if len(snaps) == 0 {
					return &core.Result{Text: "No snapshots of " + ds + " yet.", Data: []system.Snapshot{}}, nil
				}
				var lines []string
				for _, s := range snaps {
					line := fmt.Sprintf("%-44s %s", s.Name, s.Created.Local().Format("Jan _2 2006 15:04"))
					if s.Label != "" {
						line += "  " + s.Label
					}
					lines = append(lines, line)
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: snaps}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "snapshot create",
				Summary: "Save a snapshot of people's files to go back to later",
				Args: []registry.Arg{
					{Name: "label", Kind: registry.String, Positional: true,
						Help: "a description, such as \"Before trying the beta\""},
					datasetArg(),
				},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				ds, err := snapshotDataset(sys, a)
				if err != nil {
					return nil, err
				}
				// Name snapshots by time so they sort and never collide.
				name := ds + "@" + core.CLIName + "-" + time.Now().UTC().Format("20060102-150405")
				done := "Created snapshot " + name
				if l := a.String("label"); l != "" {
					done += fmt.Sprintf(" (%s)", l)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindSnapshot, Target: name, To: effect.Is(a.String("label"))}},
					Done:    done,
					Data:    map[string]string{"name": name},
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "snapshot delete",
				Summary: "Delete a snapshot, freeing the space it holds",
				Args: []registry.Arg{
					{Name: "name", Kind: registry.String, Required: true, Positional: true,
						Help: "the snapshot, as shown by snapshot list"},
				},
				Tier: registry.TierSystem, Changes: true, Destructive: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				if !strings.Contains(name, "@") {
					return nil, core.Usage("Use the full name from 'snapshot list', such as zroot/home@ut-20261216-120000.",
						"%q isn't a snapshot name.", name)
				}
				st, err := snapshotHandler{sys}.Read(name)
				if err != nil {
					return nil, err
				}
				if !st.Present {
					return nil, core.NotFound("There is no snapshot %s.", name)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindSnapshot, Target: name, To: effect.Absent}},
					Done:    "Deleted snapshot " + name,
				}, nil
			},
		},
	}
}
