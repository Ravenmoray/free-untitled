// Command ut is the command line for the system's services.  It knows no
// commands itself: it asks the daemon, utd, for the command registry and
// sends requests, so it can do exactly what the desktop can.
//
// Exit status: 0 success, 1 failure, 2 usage error, 3 needs approval or
// --confirm, 4 can't undo (changed since, or already undone).
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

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

func exitCode(resp protocol.Response) int {
	if resp.OK {
		return exitOK
	}
	switch resp.Error.Code {
	case protocol.ErrUsage:
		return exitUsage
	case protocol.ErrApproval, protocol.ErrConfirmation:
		return exitNeeds
	case protocol.ErrConflict, protocol.ErrAlreadyUndone:
		return exitConflict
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
		fmt.Fprintf(stdout, "\nAlso: %s watch [AREA]   Show changes as they happen\n", name)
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
