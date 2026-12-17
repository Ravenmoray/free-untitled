package commands

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Effect kinds for updates.
const (
	KindBootEnv  = "boot-env"  // a version of the system; present when it exists
	KindNextBoot = "next-boot" // which version starts at the next restart; target "system"
)

// People see boot environments as versions of the system.

// bootEnvHandler creates a version of the system with updates installed,
// or deletes one.  An update's version stays when the update is undone:
// undo starts the previous version again, and the updated one can't be
// deleted while it runs.
type bootEnvHandler struct{ sys system.System }

func (h bootEnvHandler) Read(name string) (effect.State, error) {
	envs, err := h.sys.BootEnvs()
	if err != nil {
		return effect.Absent, err
	}
	if slices.ContainsFunc(envs, func(e system.BootEnv) bool { return e.Name == name }) {
		return effect.Is(""), nil
	}
	return effect.Absent, nil
}

func (h bootEnvHandler) Apply(name string, to effect.State) error {
	if !to.Present {
		return h.sys.DestroyBootEnv(name)
	}
	if err := h.sys.CreateBootEnv(name); err != nil {
		return err
	}
	if err := h.sys.UpgradeBootEnv(name); err != nil {
		// Leave nothing half updated behind.
		h.sys.DestroyBootEnv(name)
		return err
	}
	return nil
}

func (bootEnvHandler) Describe(name string, from, to effect.State) string {
	if to.Present {
		return fmt.Sprintf("Copy the system to a new version, %s, and install the updates in the copy", name)
	}
	return fmt.Sprintf("Delete %s, a version of the system", name)
}

// A deleted version can't be brought back.
func (bootEnvHandler) CanRestore(from, to effect.State) bool { return !to.Present }

func (bootEnvHandler) Destroys(from, to effect.State) bool { return from.Present && !to.Present }

func (bootEnvHandler) KeptOnUndo(from, to effect.State) bool { return !from.Present && to.Present }

func (bootEnvHandler) SharedByVersions() bool { return true }

// nextBootHandler's value is the version that starts at the next restart.
type nextBootHandler struct{ sys system.System }

func (h nextBootHandler) Read(string) (effect.State, error) {
	envs, err := h.sys.BootEnvs()
	if err != nil {
		return effect.Absent, err
	}
	for _, e := range envs {
		if e.Next {
			return effect.Is(e.Name), nil
		}
	}
	return effect.Absent, nil
}

func (h nextBootHandler) Apply(_ string, to effect.State) error {
	if !to.Present {
		return errors.New("some version of the system has to start next")
	}
	return h.sys.ActivateBootEnv(to.Value)
}

func (nextBootHandler) Describe(_ string, from, to effect.State) string {
	if from.Present {
		return fmt.Sprintf("Start %s at the next restart, instead of %s", to.Value, from.Value)
	}
	return fmt.Sprintf("Start %s at the next restart", to.Value)
}

func (nextBootHandler) CanRestore(from, to effect.State) bool { return to.Present }

func (nextBootHandler) SharedByVersions() bool { return true }

// runningVersion returns the name of the running boot environment, or ""
// if there are none.
func runningVersion(sys system.System) func() string {
	return func() string {
		envs, err := sys.BootEnvs()
		if err != nil {
			return ""
		}
		for _, e := range envs {
			if e.Running {
				return e.Name
			}
		}
		return ""
	}
}

// updatesError turns "not set up" errors into advice.
func updatesError(err error) error {
	switch {
	case errors.Is(err, system.ErrNoPackages):
		return &protocol.Error{Code: protocol.ErrFailed,
			Message: "Software updates aren't set up: the package manager, pkg, isn't installed yet.",
			Fix:     "Set it up as root with: pkg bootstrap"}
	case errors.Is(err, system.ErrNoBootEnvs):
		return &protocol.Error{Code: protocol.ErrFailed,
			Message: "This system doesn't run from a ZFS boot environment, so updates can't be installed in a copy that can be gone back from."}
	}
	return err
}

func describeUpdates(list []system.PackageUpdate) string {
	lines := make([]string, len(list))
	for i, u := range list {
		lines[i] = fmt.Sprintf("  %-24s %s -> %s", u.Name, u.Installed, u.Available)
	}
	return strings.Join(lines, "\n")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// pendingVersion returns the version that starts next if it isn't the
// one running: updates waiting for a restart.
func pendingVersion(envs []system.BootEnv) (running, next string) {
	for _, e := range envs {
		if e.Running {
			running = e.Name
		}
		if e.Next {
			next = e.Name
		}
	}
	if next == running {
		next = ""
	}
	return running, next
}

var bootEnvName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// updateName names a new version after the day, adding a number when
// there was an update that day already.
func updateName(envs []system.BootEnv, now time.Time) string {
	base := "update-" + now.Format("2006-01-02")
	name := base
	for n := 2; slices.ContainsFunc(envs, func(e system.BootEnv) bool { return e.Name == name }); n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	return name
}

func versionArg(help string) registry.Arg {
	return registry.Arg{Name: "version", Kind: registry.String, Required: true, Positional: true, Help: help}
}

func findBootEnv(sys system.System, name string) ([]system.BootEnv, system.BootEnv, error) {
	envs, err := sys.BootEnvs()
	if err != nil {
		return nil, system.BootEnv{}, updatesError(err)
	}
	for _, e := range envs {
		if e.Name == name {
			return envs, e, nil
		}
	}
	return envs, system.BootEnv{}, core.NotFound("There is no version of the system called %q. Run '%s update versions' to see them.", name, core.CLIName)
}

func updateCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "update check",
				Summary: "Check for software updates",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				list, err := sys.AvailableUpdates(true)
				if err != nil {
					return nil, updatesError(err)
				}
				var text string
				if len(list) == 0 {
					text = "The software is up to date."
				} else {
					text = fmt.Sprintf("%s available:\n%s\nInstall them with: %s update install",
						plural(len(list), "update is", "updates are"), describeUpdates(list), core.CLIName)
				}
				if envs, err := sys.BootEnvs(); err == nil {
					if _, next := pendingVersion(envs); next != "" {
						text += fmt.Sprintf("\n%s is installed and starts at the next restart.", next)
					}
				}
				return &core.Result{Text: text, Data: list}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "update install",
				Summary: "Install software updates in a new version of the system, used from the next restart",
				Tier:    registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				envs, err := sys.BootEnvs()
				if err != nil {
					return nil, updatesError(err)
				}
				running, next := pendingVersion(envs)
				if next != "" {
					return nil, core.Usage(fmt.Sprintf("Restart to start using it, or keep the running version with: %s update use %s", core.CLIName, running),
						"%s already starts at the next restart.", next)
				}
				list, err := sys.AvailableUpdates(true)
				if err != nil {
					return nil, updatesError(err)
				}
				if len(list) == 0 {
					return &core.Plan{Unchanged: "The software is up to date.", Data: list}, nil
				}
				name := updateName(envs, time.Now())
				return &core.Plan{
					Intents: []core.Intent{
						{Kind: KindBootEnv, Target: name, To: effect.Is("")},
						{Kind: KindNextBoot, Target: "system", To: effect.Is(name)},
					},
					Done:   fmt.Sprintf("Installed %s in %s", plural(len(list), "update", "updates"), name),
					Detail: describeUpdates(list),
					Note:   fmt.Sprintf("Restart to start using them.  Until then the running system is unchanged, and %s stays as it was.", running),
					Data:   map[string]any{"version": name, "updates": list},
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "update versions",
				Summary: "List the versions of the system this computer can start",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				envs, err := sys.BootEnvs()
				if err != nil {
					return nil, updatesError(err)
				}
				var lines []string
				for _, e := range envs {
					var state []string
					if e.Running {
						state = append(state, "running now")
					}
					if e.Next {
						state = append(state, "starts next")
					}
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-28s %-17s %-6s %s", e.Name,
						e.Created.Local().Format("Jan _2 2006 15:04"), e.Space, strings.Join(state, ", ")), " "))
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: envs}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "update use",
				Summary: "Start a version of the system from the next restart on, such as the one before an update",
				Args:    []registry.Arg{versionArg("the version, as shown by update versions")},
				Tier:    registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("version")
				if _, _, err := findBootEnv(sys, name); err != nil {
					return nil, err
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindNextBoot, Target: "system", To: effect.Is(name)}},
					Done:      name + " starts at the next restart",
					Note:      "Each version keeps its own system settings, so changes made in one don't carry over to the other.",
					Unchanged: name + " already starts at the next restart.",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "update remove",
				Summary: "Delete an old version of the system, freeing the space it holds",
				Args:    []registry.Arg{versionArg("the version, as shown by update versions")},
				Tier:    registry.TierSystem, Changes: true, Destructive: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("version")
				_, e, err := findBootEnv(sys, name)
				if err != nil {
					return nil, err
				}
				switch {
				case e.Running:
					return nil, core.Usage("", "%s is running, so it can't be deleted.", name)
				case e.Next:
					return nil, core.Usage(fmt.Sprintf("Choose another version to start next first: %s update use VERSION", core.CLIName),
						"%s starts at the next restart, so it can't be deleted.", name)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindBootEnv, Target: name, To: effect.Absent}},
					Done:    "Deleted " + name,
				}, nil
			},
		},
	}
}
