// Command ut is the command line for the system's services.  It knows no
// commands itself: it asks the daemon, utd, for the command registry and
// sends requests, so it can do exactly what the desktop can.
//
// Secrets such as passwords are never taken from the command line: ut
// asks for them on the terminal, or reads them from standard input.
//
// Exit status: 0 success, 1 failure, 2 usage error, 3 needs approval or
// --confirm, 4 can't undo (changed since, already undone, or permanent),
// 5 busy: another change is in progress, so try again later.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/cli"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

const (
	exitOK       = 0
	exitFailed   = 1
	exitUsage    = 2
	exitNeeds    = 3
	exitConflict = 4
	exitBusy     = 5
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(argv []string, stdout, stderr io.Writer) int {
	const name = core.CLIName
	opts, words, err := cli.SplitOptions(argv)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return exitUsage
	}
	socket := opts.Socket
	if socket == "" {
		socket = os.Getenv("UT_SOCKET")
	}
	if socket == "" {
		socket = protocol.DefaultSocket
	}
	c, err := cli.Dial(socket)
	if err != nil {
		fmt.Fprintf(stderr, "%s: can't reach the system services at %s: %v\n", name, socket, err)
		fmt.Fprintf(stderr, "Check that they're running: service utd status\n")
		return exitFailed
	}
	defer c.Close()
	specs, err := c.Registry()
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return exitFailed
	}

	if len(words) == 0 || words[0] == "help" {
		topic := words
		if len(topic) > 0 {
			topic = topic[1:]
		}
		return help(stdout, stderr, specs, topic, opts.JSON)
	}
	if words[0] == "watch" {
		return watch(c, stdout, stderr, words[1:], opts.JSON)
	}
	if len(words) == 1 && words[0] == "setup" && !opts.Help {
		return runSetup(c, specs, stdout)
	}

	spec, rest, ok := cli.Match(specs, words)
	if !ok {
		if hasArea(specs, words[0]) {
			fmt.Fprint(stderr, cli.Overview(name, specs, words[0]))
		} else {
			fmt.Fprintf(stderr, "%s: there's no command %q. Run '%s help' to list them.\n",
				name, strings.Join(words, " "), name)
		}
		return exitUsage
	}
	if opts.Help {
		fmt.Fprint(stdout, cli.Detail(name, spec))
		return exitOK
	}
	args, err := cli.ParseArgs(spec, rest)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\nUsage: %s\n", name, err, cli.Usage(name, spec))
		return exitUsage
	}

	if err := cli.ReadFiles(spec, args, os.Stdin); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return exitUsage
	}
	for _, a := range cli.SecretsToAsk(spec, args) {
		if opts.DryRun {
			// A preview never uses the secret, so don't ask for it.
			args[a.Name] = "(dry run)"
			continue
		}
		label := strings.ReplaceAll(a.Name, "-", " ")
		if who := args["name"]; who != "" {
			label += " for " + who
		}
		v, err := readSecret(label, a.Twice, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", name, err)
			return exitUsage
		}
		args[a.Name] = v
	}

	resp, err := c.Do(protocol.Request{
		Op: protocol.OpCall, Command: spec.Name, Args: args,
		DryRun: opts.DryRun, Confirm: opts.Confirm, Reason: opts.Reason,
	})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", name, err)
		return exitFailed
	}
	if opts.JSON {
		writeJSON(stdout, resp)
		return exitCode(resp)
	}
	if resp.OK {
		if resp.Text != "" {
			fmt.Fprintln(stdout, resp.Text)
		}
		// Someone at a terminal checks they've written a new recovery
		// key down; a script or the agent gets it in --json's data.
		if key := shownRecoveryKey(resp.Data); key != "" {
			if in := typeBackInput(); in != nil {
				checkWrittenDown(c, in, stdout, args["name"], key)
			}
		}
		return exitOK
	}
	if resp.Error.Code == protocol.ErrApproval && len(resp.Plan) > 0 {
		fmt.Fprintln(stderr, "This would:")
		for _, s := range resp.Plan {
			fmt.Fprintf(stderr, "  - %s\n", s.Description)
		}
	}
	fmt.Fprintln(stderr, resp.Error.Message)
	if resp.Error.Fix != "" {
		fmt.Fprintln(stderr, resp.Error.Fix)
	}
	return exitCode(resp)
}

// readSecret asks for a secret such as a password.  On a terminal it is
// typed without being shown, twice if it's a new one; otherwise it is the
// first line of standard input, so scripts can pipe it in.
var readSecret = func(label string, twice bool, prompt io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := readLine(os.Stdin)
		if err != nil {
			return "", fmt.Errorf("couldn't read the %s from standard input: %v", label, err)
		}
		return line, nil
	}
	ask := func(p string) (string, error) {
		fmt.Fprint(prompt, p)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(prompt)
		return string(b), err
	}
	if !twice {
		return ask(strings.ToUpper(label[:1]) + label[1:] + ": ")
	}
	first, err := ask("New " + label + ": ")
	if err != nil {
		return "", err
	}
	again, err := ask("Type it again: ")
	if err != nil {
		return "", err
	}
	if first != again {
		return "", fmt.Errorf("the two didn't match, so nothing was changed")
	}
	return first, nil
}

// readLine reads up to the first line break, a byte at a time so nothing
// after it is consumed.
func readLine(r io.Reader) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			b = append(b, one[0])
		}
		if err == io.EOF {
			if len(b) == 0 {
				return "", fmt.Errorf("nothing was given")
			}
			break
		}
		if err != nil {
			return "", err
		}
	}
	return strings.TrimSuffix(string(b), "\r"), nil
}

func exitCode(resp protocol.Response) int {
	if resp.OK {
		return exitOK
	}
	switch resp.Error.Code {
	case protocol.ErrUsage:
		return exitUsage
	case protocol.ErrApproval, protocol.ErrConfirmation:
		return exitNeeds
	case protocol.ErrConflict, protocol.ErrAlreadyUndone, protocol.ErrNotUndoable:
		return exitConflict
	case protocol.ErrBusy:
		return exitBusy
	}
	return exitFailed
}

func hasArea(specs []registry.Spec, area string) bool {
	for _, s := range specs {
		if s.Area() == area {
			return true
		}
	}
	return false
}

func help(stdout, stderr io.Writer, specs []registry.Spec, topic []string, asJSON bool) int {
	const name = core.CLIName
	if asJSON {
		writeJSON(stdout, specs)
		return exitOK
	}
	if len(topic) == 0 {
		fmt.Fprint(stdout, cli.Overview(name, specs, ""))
		fmt.Fprintf(stdout, "\nAlso: %s setup          Run the setup assistant\n", name)
		fmt.Fprintf(stdout, "      %s watch [AREA]   Show changes as they happen\n", name)
		return exitOK
	}
	if spec, rest, ok := cli.Match(specs, topic); ok && len(rest) == 0 {
		fmt.Fprint(stdout, cli.Detail(name, spec))
		return exitOK
	}
	if len(topic) == 1 && hasArea(specs, topic[0]) {
		fmt.Fprint(stdout, cli.Overview(name, specs, topic[0]))
		return exitOK
	}
	fmt.Fprintf(stderr, "%s: no help for %q\n", name, strings.Join(topic, " "))
	return exitUsage
}

func watch(c *cli.Client, stdout, stderr io.Writer, args []string, asJSON bool) int {
	area := ""
	if len(args) > 0 {
		area = args[0]
	}
	err := c.Watch(area, func(ev protocol.Event) bool {
		if asJSON {
			b, _ := json.Marshal(ev)
			fmt.Fprintln(stdout, string(b))
		} else {
			fmt.Fprintln(stdout, ev.Text)
		}
		return true
	})
	if err != nil && err != io.EOF {
		fmt.Fprintf(stderr, "%s: %v\n", core.CLIName, err)
		return exitFailed
	}
	return exitOK
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
