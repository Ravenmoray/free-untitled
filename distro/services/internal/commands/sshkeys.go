package commands

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// KindSSHKeys is an account's SSH keys file: its keys, one per line, or
// Absent when there are none.
const KindSSHKeys = "ssh-keys"

type sshKeysHandler struct{ sys system.System }

func (h sshKeysHandler) Read(name string) (effect.State, error) {
	lines, err := h.sys.SSHKeys(name)
	if err != nil || len(lines) == 0 {
		return effect.Absent, err
	}
	return effect.Is(strings.Join(lines, "\n")), nil
}

func (h sshKeysHandler) Apply(name string, to effect.State) error {
	if !to.Present {
		return h.sys.SetSSHKeys(name, nil)
	}
	return h.sys.SetSSHKeys(name, strings.Split(to.Value, "\n"))
}

func (sshKeysHandler) Describe(name string, from, to effect.State) string {
	before, after := keysOf(from), keysOf(to)
	var added, removed []string
	for fp, k := range after {
		if _, ok := before[fp]; !ok {
			added = append(added, k.Label())
		}
	}
	for fp, k := range before {
		if _, ok := after[fp]; !ok {
			removed = append(removed, k.Label())
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, fmt.Sprintf("Let %s sign in as %s over SSH", joinSorted(added), name))
	}
	if len(removed) > 0 {
		parts = append(parts, fmt.Sprintf("Stop %s signing in as %s over SSH", joinSorted(removed), name))
	}
	if len(parts) == 0 {
		return "Rewrite " + name + "'s SSH keys"
	}
	return strings.Join(parts, "; ")
}

func (sshKeysHandler) CanRestore(from, to effect.State) bool { return true }

// keysOf reads a state's keys, by fingerprint.
func keysOf(s effect.State) map[string]system.SSHKey {
	out := map[string]system.SSHKey{}
	if !s.Present {
		return out
	}
	for _, l := range strings.Split(s.Value, "\n") {
		if k, err := system.ParseSSHKey(l); err == nil {
			out[k.Fingerprint] = k
		}
	}
	return out
}

func joinSorted(labels []string) string {
	sort.Strings(labels)
	if len(labels) == 1 {
		return "the key " + labels[0]
	}
	return "the keys " + strings.Join(labels, ", ")
}

// accountKeys reads an account's keys, in the file's order.
func accountKeys(sys system.System, name string) ([]system.SSHKey, error) {
	lines, err := sys.SSHKeys(name)
	if err != nil {
		return nil, err
	}
	var keys []system.SSHKey
	for _, l := range lines {
		if k, err := system.ParseSSHKey(l); err == nil {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func keyLines(keys []system.SSHKey) effect.State {
	if len(keys) == 0 {
		return effect.Absent
	}
	var lines []string
	for _, k := range keys {
		lines = append(lines, k.Line)
	}
	return effect.Is(strings.Join(lines, "\n"))
}

const sshKeysHelp = "Keys are kept in /etc/ssh/keys, outside home folders, so signing in with one works while an encrypted home folder is locked; " +
	"~/.ssh/authorized_keys isn't read."

func sshKeyCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "ssh-keys list",
				Summary: "Show the keys that can sign in to an account over SSH",
				Args:    []registry.Arg{userArg()},
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				name := a.String("name")
				if _, err := personAccount(sys, name); err != nil {
					return nil, err
				}
				keys, err := accountKeys(sys, name)
				if err != nil {
					return nil, err
				}
				if keys == nil {
					keys = []system.SSHKey{}
				}
				if len(keys) == 0 {
					return &core.Result{Text: fmt.Sprintf("No SSH keys can sign in as %s. Add one with: %s ssh-keys add %s ~/.ssh/id_ed25519.pub",
						name, core.CLIName, name), Data: keys}, nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "These keys can sign in as %s over SSH:\n", name)
				for _, k := range keys {
					fmt.Fprintf(&b, "  %s  %s  %s\n", k.Fingerprint, k.Type, k.Comment)
				}
				return &core.Result{Text: strings.TrimRight(b.String(), "\n"), Data: keys}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "ssh-keys add",
				Summary: "Let a key sign in to an account over SSH",
				Args: []registry.Arg{
					userArg(),
					{Name: "public-key", Kind: registry.File, Required: true, Positional: true,
						Help: "the public key, such as ~/.ssh/id_ed25519.pub on the computer you'll sign in from, or an authorized_keys file"},
				},
				Tier: registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				if _, err := personAccount(sys, name); err != nil {
					return nil, err
				}
				adding, err := system.ParseSSHKeys(a.String("public-key"))
				if err != nil {
					return nil, core.Usage("Give a public key, the .pub file ssh-keygen made.",
						"That isn't an SSH public key: %v.", err)
				}
				keys, err := accountKeys(sys, name)
				if err != nil {
					return nil, err
				}
				have := map[string]bool{}
				for _, k := range keys {
					have[k.Fingerprint] = true
				}
				var labels []string
				for _, k := range adding {
					if !have[k.Fingerprint] {
						have[k.Fingerprint] = true
						keys = append(keys, k)
						labels = append(labels, k.Label())
					}
				}
				if len(labels) == 0 {
					return &core.Plan{Unchanged: fmt.Sprintf("That key can already sign in as %s.", name)}, nil
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindSSHKeys, Target: name, To: keyLines(keys)}},
					// A key is a way in: someone else's account, or the
					// agent, needs an administrator.
					Tier: homeTier(ctx, name),
					Done: fmt.Sprintf("Let %s sign in as %s over SSH", joinSorted(labels), name),
					Note: sshKeysHelp,
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "ssh-keys remove",
				Summary: "Stop a key signing in to an account over SSH",
				Args: []registry.Arg{
					userArg(),
					{Name: "key", Kind: registry.String, Required: true, Positional: true,
						Help: "the key's fingerprint or comment, as 'ssh-keys list' shows them"},
				},
				Tier: registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name, which := a.String("name"), a.String("key")
				if _, err := personAccount(sys, name); err != nil {
					return nil, err
				}
				keys, err := accountKeys(sys, name)
				if err != nil {
					return nil, err
				}
				var kept []system.SSHKey
				var gone []string
				for _, k := range keys {
					if k.Fingerprint == which || strings.TrimPrefix(k.Fingerprint, "SHA256:") == which ||
						(k.Comment != "" && k.Comment == which) {
						gone = append(gone, k.Label())
						continue
					}
					kept = append(kept, k)
				}
				if len(gone) == 0 {
					return nil, core.NotFound("No SSH key of %s's has the fingerprint or comment %q. Run '%s ssh-keys list %s' to see them.",
						name, which, core.CLIName, name)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindSSHKeys, Target: name, To: keyLines(kept)}},
					Tier:    homeTier(ctx, name),
					Done:    fmt.Sprintf("Stopped %s signing in as %s over SSH", joinSorted(gone), name),
				}, nil
			},
		},
	}
}
