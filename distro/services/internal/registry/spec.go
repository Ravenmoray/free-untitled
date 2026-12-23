// Package registry describes commands: their names, arguments, the
// permission they need and whether they change the system.  The same
// descriptions drive CLI parsing and help, the desktop's bindings, the
// AI agent's tool list and the parity tests, so a command is declared
// exactly once.
package registry

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Tier is the permission a command needs.  See distro/DESIGN.md.
type Tier int

const (
	TierRead     Tier = iota // status and lists: never asks
	TierOwn                  // the caller's own settings: never asks
	TierSystem               // system-wide changes: administrator approval
	TierSecurity             // users, credentials, firewall, remote access
)

var tierNames = []string{"read", "own", "system", "security"}

func (t Tier) String() string {
	if t >= 0 && int(t) < len(tierNames) {
		return tierNames[t]
	}
	return fmt.Sprintf("tier(%d)", int(t))
}

func (t Tier) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.String())
}

func (t *Tier) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	for i, n := range tierNames {
		if n == s {
			*t = Tier(i)
			return nil
		}
	}
	return fmt.Errorf("unknown tier %q", s)
}

// Kind is the type of an argument's value.
type Kind string

const (
	String Kind = "string"
	Bool   Kind = "bool"
	Int    Kind = "int"
	// Secret is a string, such as a password, that is never taken from
	// the command line, recorded in history or shown in output.  The CLI
	// asks for it, or reads it from standard input.
	Secret Kind = "secret"
	// File is a file's contents, such as a public key.  On the command
	// line it's the file's name, which the CLI reads as the person
	// running it, so their own permissions decide what it can read; it
	// sends the contents.  It's never a secret: the CLI refuses a file
	// that holds a private key.
	File Kind = "file"
)

// Arg describes one argument.  Positional arguments are given in order
// without a name on the command line; the others as --name value, or as
// --name alone for booleans.
type Arg struct {
	Name       string `json:"name"`
	Kind       Kind   `json:"kind"`
	Help       string `json:"help"`
	Required   bool   `json:"required,omitempty"`
	Positional bool   `json:"positional,omitempty"`
	Default    string `json:"default,omitempty"`
	// Unless names a boolean argument that makes this one unnecessary
	// when it's true: a required argument isn't required then, and the
	// CLI doesn't ask for it.
	Unless string `json:"unless,omitempty"`
	// Twice marks a secret that is new, such as a new password, so
	// people type it twice to catch a mistake.
	Twice bool `json:"twice,omitempty"`
}

// Needed reports whether a required argument has to be given, which it
// doesn't when its Unless argument is true.
func (a Arg) Needed(args map[string]string) bool {
	return a.Required && (a.Unless == "" || args[a.Unless] != "true")
}

// Spec is the serializable description of a command.
type Spec struct {
	// Name is the command's words, such as "service enable".  The first
	// word is its area.
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Args    []Arg  `json:"args,omitempty"`
	// Tier is the least permission the command needs; a particular
	// invocation may need more (enabling sshd is security-sensitive).
	Tier Tier `json:"tier"`
	// Changes is true for commands that change the system.  Those
	// support --dry-run and are recorded in history.
	Changes bool `json:"changes"`
	// NotUndoable marks commands whose changes can't be undone, such as
	// setting a password.  The AI agent needs approval for these.
	NotUndoable bool `json:"not_undoable,omitempty"`
	// Destructive marks commands that destroy data, such as deleting a
	// snapshot.  They can't be undone, they always ask for confirmation,
	// and only a person can run them.
	Destructive bool `json:"destructive,omitempty"`
	// CLIOnly marks commands that deliberately have no desktop control,
	// such as low-level diagnostics.  Everything else must have one.
	CLIOnly bool `json:"cli_only,omitempty"`
	// Internal marks commands the system runs itself, such as the one
	// that encrypts a home folder at sign-in.  They aren't listed for
	// the CLI, the desktop or the agent, and only root may run them.
	Internal bool `json:"internal,omitempty"`
}

// Area is the first word of the command's name.
func (s Spec) Area() string {
	area, _, _ := strings.Cut(s.Name, " ")
	return area
}

// Words splits the command's name into its words.
func (s Spec) Words() []string {
	return strings.Fields(s.Name)
}

// Arg returns the argument with the given name.
func (s Spec) Arg(name string) (Arg, bool) {
	for _, a := range s.Args {
		if a.Name == name {
			return a, true
		}
	}
	return Arg{}, false
}

// Positionals returns the positional arguments in order.
func (s Spec) Positionals() []Arg {
	var out []Arg
	for _, a := range s.Args {
		if a.Positional {
			out = append(out, a)
		}
	}
	return out
}

// HoldsPrivateKey reports whether text holds a private key: PEM, OpenSSH
// and PuTTY's formats.
func HoldsPrivateKey(text string) bool {
	return strings.Contains(text, "PRIVATE KEY-----") ||
		strings.Contains(text, "PuTTY-User-Key-File") ||
		strings.Contains(text, "Private-Lines:")
}

// Validate checks a set of argument values against the spec, fills in
// defaults, and returns the completed set.
func (s Spec) Validate(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(s.Args))
	for name, v := range in {
		a, ok := s.Arg(name)
		if !ok {
			return nil, fmt.Errorf("%s has no argument %q", s.Name, name)
		}
		switch a.Kind {
		case Bool:
			if v != "true" && v != "false" {
				return nil, fmt.Errorf("%s must be true or false, not %q", name, v)
			}
		case Int:
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil || fmt.Sprint(n) != v {
				return nil, fmt.Errorf("%s must be a whole number, not %q", name, v)
			}
		case File:
			// Whatever the client, a private key goes no further.
			if HoldsPrivateKey(v) {
				return nil, fmt.Errorf("%s holds a private key, which should stay where it is; give the public key instead", name)
			}
		}
		out[name] = v
	}
	for _, a := range s.Args {
		if _, ok := out[a.Name]; !ok && a.Default != "" {
			out[a.Name] = a.Default
		}
	}
	for _, a := range s.Args {
		if _, ok := out[a.Name]; !ok && a.Needed(out) {
			return nil, fmt.Errorf("%s needs %s (%s)", s.Name, a.Name, a.Help)
		}
	}
	return out, nil
}
