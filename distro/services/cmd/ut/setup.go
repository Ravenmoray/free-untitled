package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

// The setup assistant.  It knows no steps of its own: it asks the
// services for them ('setup steps') and, for each, asks the questions
// and runs the commands they name, as the desktop's assistant does.
// Everything it changes is an ordinary command, so it's in the history
// and can be undone like any other change.

// caller sends requests to the services: a connection to utd, or the
// engine itself in tests.
type caller interface {
	Do(req protocol.Request) (protocol.Response, error)
}

type assistant struct {
	c     caller
	specs []registry.Spec
	in    *bufio.Reader
	out   io.Writer
	// secret asks for a secret without showing it as it's typed; twice
	// for a new one, which it then checks was typed the same both times.
	secret func(prompt string, twice bool) (string, error)
	// answers holds each finished step's arguments, for later steps'
	// From fields.  Passwords among them stay in memory only.
	answers map[string]map[string]string
}

// errStopped is returned when the person ends the input (Control-D).
var errStopped = errors.New("stopped")

// errMismatch is returned when a new secret was typed differently twice.
var errMismatch = errors.New("the two didn't match")

func runSetup(c caller, specs []registry.Spec, stdout io.Writer) int {
	a := &assistant{c: c, specs: specs, in: bufio.NewReader(os.Stdin), out: stdout,
		answers: map[string]map[string]string{}}
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		a.secret = func(prompt string, twice bool) (string, error) {
			read := func(p string) (string, error) {
				fmt.Fprint(a.out, p)
				b, err := term.ReadPassword(fd)
				fmt.Fprintln(a.out)
				if err != nil {
					return "", errStopped
				}
				return string(b), nil
			}
			first, err := read(prompt + ": ")
			if err != nil || !twice || first == "" {
				return first, err
			}
			again, err := read("Type it again: ")
			if err != nil {
				return "", err
			}
			if first != again {
				return "", errMismatch
			}
			return first, nil
		}
	} else {
		a.secret = a.lineSecret
	}
	return a.run()
}

// lineSecret reads a secret as a line, for input that isn't a terminal.
func (a *assistant) lineSecret(prompt string, twice bool) (string, error) {
	fmt.Fprint(a.out, prompt+": ")
	first, err := a.line()
	if err != nil || !twice || first == "" {
		fmt.Fprintln(a.out)
		return first, err
	}
	fmt.Fprint(a.out, "\nType it again: ")
	again, err := a.line()
	fmt.Fprintln(a.out)
	if err != nil {
		return "", err
	}
	if first != again {
		return "", errMismatch
	}
	return first, nil
}

func (a *assistant) run() int {
	resp, err := a.call("setup steps", nil)
	if err != nil {
		fmt.Fprintf(a.out, "%s: %v\n", "ut", err)
		return exitFailed
	}
	if !resp.OK {
		a.showError(resp)
		return exitCode(resp)
	}
	var steps []protocol.SetupStep
	if err := json.Unmarshal(resp.Data, &steps); err != nil {
		fmt.Fprintf(a.out, "ut: can't read the setup steps: %v\n", err)
		return exitFailed
	}

	fmt.Fprintln(a.out, "Welcome.  Let's set up this computer.")
	fmt.Fprintln(a.out, "Press Return to take the answer in [brackets], or type another.")
	err = a.steps(steps)
	if errors.Is(err, errStopped) {
		fmt.Fprintln(a.out, "\nThe setup assistant stopped.  What it changed so far stays changed.")
		return exitFailed
	}

	fmt.Fprintln(a.out)
	resp, err = a.call("setup finish", nil)
	if err != nil {
		fmt.Fprintf(a.out, "ut: %v\n", err)
		return exitFailed
	}
	if !resp.OK {
		a.showError(resp)
		return exitCode(resp)
	}
	fmt.Fprintln(a.out, withoutUndoHint(resp.Text))
	fmt.Fprintln(a.out, "Each change is in the history ('ut history'), and can be undone from there.")
	if who := a.answers["account"]["name"]; who != "" {
		fmt.Fprintf(a.out, "Sign in as %s.\n", who)
	}
	return exitOK
}

func (a *assistant) steps(steps []protocol.SetupStep) error {
	for i, s := range steps {
		fmt.Fprintf(a.out, "\n%s  (%d of %d)\n", s.Title, i+1, len(steps))
		fmt.Fprintln(a.out, wrap(s.Explain, 72))
		if s.Current != "" {
			fmt.Fprintf(a.out, "Now: %s\n", s.Current)
		}
		if missing := a.missing(s); missing != "" {
			fmt.Fprintf(a.out, "Skipped, because the %s step was.\n", missing)
			continue
		}
		if s.Ask != "" {
			yes, err := a.yesNo(s.Ask, s.AskDefault)
			if err != nil {
				return err
			}
			if !yes {
				continue
			}
		}
		for {
			args, err := a.fill(s)
			if err != nil {
				return err
			}
			if shown, ok := a.runStep(s, args); ok {
				a.answers[s.ID] = args
				key := shown[s.TypeBack]
				switch {
				case s.TypeBack != "" && key != "":
					// Typing the key's end back is how to go on.
					fmt.Fprintln(a.out, "\n"+wrap(s.Pause, 72))
					if _, err := checkWrittenDown(a.c, a.in, a.out, args["name"], key); err != nil {
						return err
					}
				case s.Pause != "":
					fmt.Fprint(a.out, "\n"+wrap(s.Pause, 72)+" ")
					if _, err := a.line(); err != nil {
						return err
					}
				}
				break
			}
			again, err := a.yesNo("Try again?", true)
			if err != nil {
				return err
			}
			if !again {
				break
			}
		}
	}
	return nil
}

// missing names the earlier step a step depends on, through a From
// field, when that step was skipped.
func (a *assistant) missing(s protocol.SetupStep) string {
	for _, f := range s.Fields {
		if f.From == "" {
			continue
		}
		step, _, _ := strings.Cut(f.From, ".")
		if _, ok := a.answers[step]; !ok {
			return step
		}
	}
	return ""
}

// fill asks for the values of a step's fields.
func (a *assistant) fill(s protocol.SetupStep) (map[string]string, error) {
	args := map[string]string{}
	for _, f := range s.Fields {
		var v string
		var err error
		switch {
		case f.Value != "":
			v = f.Value
		case f.From != "":
			step, arg, _ := strings.Cut(f.From, ".")
			v = a.answers[step][arg]
		case f.Secret:
			v, err = a.askSecret(f)
		case f.Choices != "":
			v, err = a.choose(f)
		default:
			def := f.Default
			if f.Suggest != "" && args[f.SuggestFrom] != "" {
				if r, err := a.call(f.Suggest, map[string]string{f.SuggestFrom: args[f.SuggestFrom]}); err == nil && r.OK {
					def = r.Text
				}
			}
			v, err = a.ask(f.Prompt, def, f.Optional)
		}
		if err != nil {
			return nil, err
		}
		if v != "" {
			args[f.Arg] = v
		}
	}
	return args, nil
}

func (a *assistant) askSecret(f protocol.SetupField) (string, error) {
	for {
		v, err := a.secret(f.Prompt, f.Twice)
		if errors.Is(err, errMismatch) {
			fmt.Fprintln(a.out, "The two didn't match.  Try again.")
			continue
		}
		if err != nil {
			return "", err
		}
		if v == "" && !f.Optional {
			fmt.Fprintln(a.out, "This is needed.")
			continue
		}
		return v, nil
	}
}

type choice struct{ value, label string }

// choices runs a choices query and reads its list.
func (a *assistant) choices(f protocol.SetupField, search string) ([]choice, error) {
	var args map[string]string
	if search != "" {
		if spec, ok := a.spec(f.Choices); ok {
			if pos := spec.Positionals(); len(pos) > 0 {
				args = map[string]string{pos[0].Name: search}
			}
		}
	}
	resp, err := a.call(f.Choices, args)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error.Message)
	}
	var rows []map[string]any
	if err := json.Unmarshal(resp.Data, &rows); err != nil {
		return nil, fmt.Errorf("can't read the choices: %v", err)
	}
	var out []choice
	for _, r := range rows {
		c := choice{value: fmt.Sprint(r[f.ChoiceKey])}
		if l, ok := r["label"].(string); ok && l != "" {
			c.label = l
		} else {
			c.label = c.value
		}
		out = append(out, c)
	}
	return out, nil
}

// choose asks the person to pick one of a list, by number or name, or,
// for a long list, to search it first.
func (a *assistant) choose(f protocol.SetupField) (string, error) {
	if f.Search {
		return a.search(f)
	}
	list, err := a.choices(f, "")
	if err != nil {
		fmt.Fprintf(a.out, "Couldn't list them: %v\n", err)
		return a.ask(f.Prompt, f.Default, f.Optional)
	}
	if len(list) == 0 {
		fmt.Fprintln(a.out, "There's nothing to choose from.")
		return a.ask(f.Prompt, f.Default, f.Optional)
	}
	printChoices(a.out, list)
	def := ""
	for _, c := range list {
		if c.value == f.Default {
			def = c.label
		}
	}
	for {
		v, err := a.ask(f.Prompt+" (a number or a name)", def, f.Optional)
		if err != nil || v == "" {
			return v, err
		}
		if c, ok := pick(list, v); ok {
			return c.value, nil
		}
		fmt.Fprintln(a.out, "That isn't one of them.")
	}
}

func (a *assistant) search(f protocol.SetupField) (string, error) {
	words, err := a.ask(f.Prompt+" (type a place or country to look for it)", f.Default, f.Optional)
	for err == nil && words != "" && words != f.Default {
		list, lerr := a.choices(f, words)
		if lerr != nil {
			fmt.Fprintf(a.out, "Couldn't look: %v\n", lerr)
			return a.ask(f.Prompt, f.Default, f.Optional)
		}
		for _, c := range list {
			if strings.EqualFold(c.value, words) {
				return c.value, nil
			}
		}
		switch len(list) {
		case 0:
			fmt.Fprintf(a.out, "Nothing matches %q.\n", words)
			words, err = a.ask("Look for", f.Default, f.Optional)
		case 1:
			yes, yerr := a.yesNo("Use "+list[0].label+"?", true)
			if yerr != nil || yes {
				return list[0].value, yerr
			}
			words, err = a.ask("Look for", f.Default, f.Optional)
		default:
			const most = 20
			shown := list
			if len(shown) > most {
				shown = shown[:most]
			}
			printChoices(a.out, shown)
			if len(list) > most {
				fmt.Fprintf(a.out, "... and %d more.\n", len(list)-most)
			}
			v, verr := a.ask("A number, or other words to look for", "", false)
			if verr != nil {
				return "", verr
			}
			if n, nerr := strconv.Atoi(v); nerr == nil && n >= 1 && n <= len(shown) {
				return shown[n-1].value, nil
			}
			words = v
		}
	}
	return words, err
}

// pick finds a choice by its number, value or label.
func pick(list []choice, v string) (choice, bool) {
	if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= len(list) {
		return list[n-1], true
	}
	for _, c := range list {
		if strings.EqualFold(c.value, v) || strings.EqualFold(c.label, v) {
			return c, true
		}
	}
	return choice{}, false
}

func printChoices(w io.Writer, list []choice) {
	// Two columns when the labels are short enough.
	width := 0
	for _, c := range list {
		width = max(width, len(c.label))
	}
	if width > 30 || len(list) < 8 {
		for i, c := range list {
			fmt.Fprintf(w, "%3d. %s\n", i+1, c.label)
		}
		return
	}
	half := (len(list) + 1) / 2
	for i := 0; i < half; i++ {
		left := fmt.Sprintf("%3d. %-*s", i+1, width, list[i].label)
		if j := i + half; j < len(list) {
			fmt.Fprintf(w, "%s   %3d. %s\n", left, j+1, list[j].label)
		} else {
			fmt.Fprintln(w, strings.TrimRight(left, " "))
		}
	}
}

// runStep runs a step's command, then its Then commands, and says how
// it went.  It returns the string values in their data, for TypeBack.
func (a *assistant) runStep(s protocol.SetupStep, args map[string]string) (map[string]string, bool) {
	shown := map[string]string{}
	for _, cmd := range append([]string{s.Command}, s.Then...) {
		resp, err := a.call(cmd, a.argsFor(cmd, args))
		if err != nil {
			fmt.Fprintf(a.out, "ut: %v\n", err)
			return nil, false
		}
		if !resp.OK {
			a.showError(resp)
			return nil, false
		}
		if text := withoutUndoHint(resp.Text); text != "" {
			fmt.Fprintln(a.out, text)
		}
		var data map[string]any
		if json.Unmarshal(resp.Data, &data) == nil {
			for k, v := range data {
				if s, ok := v.(string); ok {
					shown[k] = s
				}
			}
		}
	}
	return shown, true
}

// withoutUndoHint drops the line that says how to undo a change, which
// every step would repeat; the assistant says it once at the end.
func withoutUndoHint(text string) string {
	var kept []string
	for _, l := range strings.Split(text, "\n") {
		if !undoHint.MatchString(l) {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "\n")
}

var undoHint = regexp.MustCompile(`^Change \d+\. To undo it: `)

// argsFor keeps the arguments a command takes, so one step can run
// several commands with the same answers.
func (a *assistant) argsFor(cmd string, args map[string]string) map[string]string {
	spec, ok := a.spec(cmd)
	if !ok {
		return args
	}
	out := map[string]string{}
	for k, v := range args {
		if _, ok := spec.Arg(k); ok {
			out[k] = v
		}
	}
	return out
}

func (a *assistant) spec(name string) (registry.Spec, bool) {
	for _, s := range a.specs {
		if s.Name == name {
			return s, true
		}
	}
	return registry.Spec{}, false
}

func (a *assistant) call(cmd string, args map[string]string) (protocol.Response, error) {
	return a.c.Do(protocol.Request{Op: protocol.OpCall, Command: cmd, Args: args})
}

func (a *assistant) showError(resp protocol.Response) {
	if resp.Error == nil {
		return
	}
	fmt.Fprintln(a.out, resp.Error.Message)
	if resp.Error.Fix != "" {
		fmt.Fprintln(a.out, resp.Error.Fix)
	}
}

// line reads a line of input, without its line break.
func (a *assistant) line() (string, error) {
	s, err := a.in.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", errStopped
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// ask asks a question; Return alone gives def.  Unless the answer is
// optional, it asks again until there is one.
func (a *assistant) ask(prompt, def string, optional bool) (string, error) {
	for {
		if def != "" {
			fmt.Fprintf(a.out, "%s [%s]: ", prompt, def)
		} else {
			fmt.Fprintf(a.out, "%s: ", prompt)
		}
		v, err := a.line()
		if err != nil {
			return "", err
		}
		v = strings.TrimSpace(v)
		if v == "" {
			v = def
		}
		if v != "" || optional {
			return v, nil
		}
		fmt.Fprintln(a.out, "This is needed.")
	}
}

func (a *assistant) yesNo(question string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	for {
		fmt.Fprintf(a.out, "%s %s ", question, hint)
		v, err := a.line()
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(a.out, "Answer yes or no.")
	}
}

// wrap breaks text into lines of at most width characters.
func wrap(text string, width int) string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(text) {
		if line != "" && len(line)+1+len(w) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	if line != "" {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
