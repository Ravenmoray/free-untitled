// Package cli turns a command line into a request, using the command
// registry fetched from the daemon, and formats help.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

// Options are the flags every command accepts.
type Options struct {
	JSON    bool   // print structured output
	DryRun  bool   // show what would change
	Confirm bool   // accept that a change can't be undone
	Reason  string // recorded in history
	Socket  string // daemon socket, for testing
	Help    bool   // -h or --help
}

// SplitOptions removes the global flags from args.
func SplitOptions(args []string) (Options, []string, error) {
	var o Options
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(a, "=")
		needValue := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch name {
		case "--json":
			o.JSON = true
		case "--dry-run", "-n":
			o.DryRun = true
		case "--confirm":
			o.Confirm = true
		case "-h", "--help":
			o.Help = true
		case "--reason":
			o.Reason, err = needValue()
		case "--socket":
			o.Socket, err = needValue()
		case "--":
			rest = append(rest, args[i+1:]...)
			return o, rest, nil
		default:
			rest = append(rest, a)
		}
		if err != nil {
			return o, nil, err
		}
	}
	return o, rest, nil
}

// Match finds the command named by the start of words: the longest spec
// whose words are a prefix of them.  It returns the spec and the words
// left over.
func Match(specs []registry.Spec, words []string) (registry.Spec, []string, bool) {
	best, bestLen := registry.Spec{}, 0
	for _, s := range specs {
		w := s.Words()
		if len(w) > len(words) || len(w) <= bestLen {
			continue
		}
		match := true
		for i := range w {
			if words[i] != w[i] {
				match = false
				break
			}
		}
		if match {
			best, bestLen = s, len(w)
		}
	}
	return best, words[bestLen:], bestLen > 0
}

// ParseArgs reads a command's arguments: positional ones in order, the
// others as --name value, --name=value, or --name alone for booleans.
func ParseArgs(spec registry.Spec, rest []string) (map[string]string, error) {
	args := map[string]string{}
	positionals := spec.Positionals()
	next := 0
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if strings.HasPrefix(tok, "--") && len(tok) > 2 {
			name, value, hasValue := strings.Cut(tok[2:], "=")
			a, ok := spec.Arg(name)
			if !ok {
				return nil, fmt.Errorf("%s has no option --%s", spec.Name, name)
			}
			if a.Kind == registry.Secret {
				if hasValue {
					return nil, fmt.Errorf("--%s can't be given on the command line, where shell history and other people can see it; leave the value off and you'll be asked for it", name)
				}
				args[name] = AskSecret
				continue
			}
			if !hasValue {
				if a.Kind == registry.Bool {
					value = "true"
				} else if i+1 < len(rest) {
					i++
					value = rest[i]
				} else {
					return nil, fmt.Errorf("--%s needs a value", name)
				}
			}
			args[name] = value
			continue
		}
		if next >= len(positionals) {
			return nil, fmt.Errorf("%s doesn't take %q", spec.Name, tok)
		}
		args[positionals[next].Name] = tok
		next++
	}
	return args, nil
}

// AskSecret is what ParseArgs puts in place of a secret, such as a
// password, that the user should be asked for.
const AskSecret = "\x00ask"

// MaxFile is the most ReadFiles reads of a file argument.
const MaxFile = 64 << 10

// ReadFiles replaces each file argument's name with what's in the file,
// read as the person running the CLI; "-" is standard input.  It
// refuses a file that holds a private key, so one is never sent
// anywhere by mistake.
func ReadFiles(spec registry.Spec, args map[string]string, stdin io.Reader) error {
	for _, a := range spec.Args {
		name, ok := args[a.Name]
		if a.Kind != registry.File || !ok {
			continue
		}
		var r io.Reader = stdin
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				return fmt.Errorf("can't read %s: %w", name, errors.Unwrap(err))
			}
			defer f.Close()
			r = f
		}
		b, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
		if err != nil {
			return fmt.Errorf("can't read %s: %w", name, err)
		}
		if len(b) > MaxFile {
			return fmt.Errorf("%s is larger than %d KB, too large for --%s", name, MaxFile>>10, a.Name)
		}
		if registry.HoldsPrivateKey(string(b)) {
			return fmt.Errorf("%s holds a private key, which should stay where it is; give the public key instead", name)
		}
		args[a.Name] = string(b)
	}
	return nil
}

// SecretsToAsk lists the secrets to ask the user for: the required ones,
// and the optional ones they asked to give.
func SecretsToAsk(spec registry.Spec, args map[string]string) []registry.Arg {
	var out []registry.Arg
	for _, a := range spec.Args {
		if a.Kind == registry.Secret && (a.Needed(args) || args[a.Name] == AskSecret) {
			out = append(out, a)
		}
	}
	return out
}

// Usage is a command's one-line synopsis, such as
// "service enable NAME".
func Usage(cli string, s registry.Spec) string {
	parts := []string{cli, s.Name}
	for _, a := range s.Args {
		if a.Positional {
			p := strings.ToUpper(a.Name)
			if !a.Required {
				p = "[" + p + "]"
			}
			parts = append(parts, p)
		}
	}
	for _, a := range s.Args {
		if a.Positional {
			continue
		}
		if a.Kind == registry.Secret && a.Required && a.Unless == "" {
			continue // always asked for
		}
		opt := "--" + a.Name
		if a.Kind == registry.File {
			opt += " FILE"
		} else if a.Kind != registry.Bool && a.Kind != registry.Secret {
			opt += " " + strings.ToUpper(a.Name)
		}
		if !a.Required || a.Unless != "" {
			opt = "[" + opt + "]"
		}
		parts = append(parts, opt)
	}
	return strings.Join(parts, " ")
}

// Overview lists commands grouped by area, optionally for one area.
func Overview(cli string, specs []registry.Spec, area string) string {
	byArea := map[string][]registry.Spec{}
	for _, s := range specs {
		if area == "" || s.Area() == area {
			byArea[s.Area()] = append(byArea[s.Area()], s)
		}
	}
	areas := make([]string, 0, len(byArea))
	for a := range byArea {
		areas = append(areas, a)
	}
	sort.Strings(areas)

	var b strings.Builder
	if area == "" {
		fmt.Fprintf(&b, "Usage: %s COMMAND [ARGUMENTS] [--dry-run] [--json] [--reason TEXT]\n", cli)
	}
	const maxWidth = 40
	width := 0
	for _, list := range byArea {
		for _, s := range list {
			if n := len(Usage(cli, s)) - len(cli) - 1; n > width && n <= maxWidth {
				width = n
			}
		}
	}
	for _, a := range areas {
		b.WriteString("\n")
		for _, s := range byArea[a] {
			usage := strings.TrimPrefix(Usage(cli, s), cli+" ")
			if len(usage) > width {
				fmt.Fprintf(&b, "  %s\n  %-*s %s\n", usage, width, "", s.Summary)
			} else {
				fmt.Fprintf(&b, "  %-*s %s\n", width, usage, s.Summary)
			}
		}
	}
	if area == "" {
		fmt.Fprintf(&b, "\nRun '%s help COMMAND' for details, or '%s help --json' for all of them as data.\n", cli, cli)
		b.WriteString("Changes can be previewed with --dry-run and reversed with undo.\n")
	}
	return b.String()
}

// Detail describes one command fully.
func Detail(cli string, s registry.Spec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s\n\n%s.\n", Usage(cli, s), s.Summary)
	if len(s.Args) > 0 {
		b.WriteString("\n")
		for _, a := range s.Args {
			name := strings.ToUpper(a.Name)
			if !a.Positional {
				name = "--" + a.Name
			}
			help := a.Help
			if a.Default != "" {
				help += fmt.Sprintf(" (default: %s)", a.Default)
			}
			if a.Kind == registry.Secret {
				help += " (asked for, or read from standard input; never given on the command line)"
			}
			if a.Kind == registry.File {
				help += " (a file's name, or - for standard input)"
			}
			if a.Unless != "" {
				help += fmt.Sprintf(" (not needed with --%s)", a.Unless)
			}
			fmt.Fprintf(&b, "  %-14s %s\n", name, help)
		}
	}
	b.WriteString("\n")
	switch {
	case !s.Changes:
		b.WriteString("Only reads; changes nothing.\n")
	case s.Destructive:
		b.WriteString("Destroys data and can't be undone, so it asks for --confirm.\n")
	case s.NotUndoable:
		b.WriteString("Can be previewed with --dry-run, but can't be undone.\n")
	default:
		fmt.Fprintf(&b, "Can be previewed with --dry-run and reversed with '%s undo'.\n", cli)
	}
	switch s.Tier {
	case registry.TierOwn:
		b.WriteString("Anyone may do this to their own account; for anyone else's it needs administrator approval.\n")
	case registry.TierSystem:
		b.WriteString("Needs administrator approval.\n")
	case registry.TierSecurity:
		b.WriteString("Security-sensitive: needs administrator approval every time.\n")
	}
	return b.String()
}
