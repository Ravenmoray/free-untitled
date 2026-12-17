// Package core runs commands: it checks permissions, turns a command's
// plan into effects, applies them all or none, records the change in the
// journal, and tells watchers.  Undo and history are built in.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

// CLIName is the command people type.  A placeholder, like the
// distribution's name.
const CLIName = "ut"

// Actor is the caller, as the daemon sees it.
type Actor struct {
	journal.Actor
	// Root is true for uid 0.
	Root bool
}

// Args are a command's validated arguments.
type Args map[string]string

func (a Args) String(name string) string { return a[name] }
func (a Args) Bool(name string) bool     { return a[name] == "true" }
func (a Args) Int(name string) int {
	n, _ := strconv.Atoi(a[name])
	return n
}

// Context is passed to commands.
type Context struct {
	Actor  Actor
	DryRun bool
}

// Result is what a read-only command returns.
type Result struct {
	Text string
	Data any
}

// Intent asks for one target to be put into a state.  The engine reads
// the current state itself, so commands only say what they want.
type Intent struct {
	Kind   string
	Target string
	To     effect.State
	// Secret is passed to the handler and never recorded.
	Secret string
}

// Plan is what a changing command wants to do.
type Plan struct {
	Intents []Intent
	// Tier raises the permission needed above the command's own, for
	// example when enabling a remote-access service.
	Tier registry.Tier
	// Destructive marks a plan that destroys data although its command
	// doesn't always, such as one that deletes snapshots on the way.
	Destructive bool
	// Done describes the change once made, such as "Enabled sshd".  It
	// is also the change's summary in history.
	Done string
	// Note is shown after Done when the change is made, but not kept in
	// history: a hint about what to do next, for example.
	Note string
	// Detail is shown under the steps of a dry run and after Done, but
	// not kept in history: the packages an update installs, for
	// example.
	Detail string
	// Unchanged is the message when nothing needs to change.
	Unchanged string
	Data      any
	// Undoes is set by undo to the change it reverses.
	Undoes int
	// Area overrides the command's area for watchers (used by undo).
	Area string
}

// Command is a registered command.  Exactly one of Query (for commands
// that only read) or Plan (for commands that change things) is set.
type Command struct {
	registry.Spec
	Query func(ctx *Context, a Args) (*Result, error)
	Plan  func(ctx *Context, a Args) (*Plan, error)
}

// Policy configures what the AI agent may do.
type Policy struct {
	// AgentUsers are the accounts the AI agent runs as.
	AgentUsers map[string]bool
	// AgentNeedsApproval lists areas where the agent may not make even
	// reversible system changes on its own.
	AgentNeedsApproval map[string]bool
}

// Engine runs commands.
type Engine struct {
	mu      sync.Mutex // serializes changes
	stopped bool       // set by Stop, under mu
	// BusyWait is how long a change waits for the one in progress
	// before it gives up and says what's in the way.
	BusyWait time.Duration
	busyMu   sync.Mutex
	busy     *busyWith // the change in progress, under busyMu
	commands map[string]*Command
	effects  effect.Set
	journal  *journal.Journal
	policy   Policy
	guards   []Guard
	version  func() string
	bus      *Bus
	Now      func() time.Time
}

// busyWith describes the change in progress.
type busyWith struct {
	command string
	actor   string
	since   time.Time
}

// lock takes the change lock, waiting at most BusyWait.  Changes such as
// installing updates can take minutes; rather than hang that long, a
// second change gives up and says what's in progress, so a person or the
// agent can decide what to do.
func (e *Engine) lock(cmd string, a Actor) bool {
	deadline := time.Now().Add(e.BusyWait)
	for !e.mu.TryLock() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.busyMu.Lock()
	e.busy = &busyWith{command: cmd, actor: a.User, since: time.Now()}
	e.busyMu.Unlock()
	return true
}

func (e *Engine) unlock() {
	e.busyMu.Lock()
	e.busy = nil
	e.busyMu.Unlock()
	e.mu.Unlock()
}

func (e *Engine) busyError() *protocol.Error {
	e.busyMu.Lock()
	b := e.busy
	e.busyMu.Unlock()
	msg := "Another change is in progress, so nothing was changed."
	if b != nil {
		msg = fmt.Sprintf("Another change is in progress (%s %s, by %s, for %s), so nothing was changed.",
			CLIName, b.command, b.actor, time.Since(b.since).Round(time.Second))
	}
	return &protocol.Error{Code: protocol.ErrBusy, Message: msg, Fix: "Try again once it's done."}
}

// A Guard checks a change as a whole before it is made, whatever planned
// it, undo included, and returns an error to stop it.  Guards keep
// changes from breaking what the system relies on, such as having an
// administrator: a command can check that itself, but undo replays
// effects without the command's checks.
type Guard func(effects []effect.Effect) error

// Guard adds guards, which every change must pass.
func (e *Engine) Guard(g ...Guard) { e.guards = append(e.guards, g...) }

// Stop waits for the change in progress, if any, to finish, and refuses
// changes from then on.  utd calls it before it exits, so stopping it
// never leaves a change half made or made but missing from history.
func (e *Engine) Stop() {
	e.mu.Lock()
	e.stopped = true
	e.mu.Unlock()
}

// SystemVersion tells the engine how to find the running version of the
// system, which each change records.
func (e *Engine) SystemVersion(f func() string) { e.version = f }

func (e *Engine) currentVersion() string {
	if e.version == nil {
		return ""
	}
	return e.version()
}

// New returns an engine with the built-in history and undo commands.
func New(j *journal.Journal, effects effect.Set, policy Policy) *Engine {
	e := &Engine{
		commands: map[string]*Command{},
		effects:  effects,
		journal:  j,
		policy:   policy,
		bus:      NewBus(),
		Now:      time.Now,
		BusyWait: 2 * time.Second,
	}
	e.Register(e.historyCommand(), e.undoCommand())
	return e
}

// Register adds commands.  It panics on mistakes in their declarations,
// which are programming errors.
func (e *Engine) Register(cmds ...*Command) {
	for _, c := range cmds {
		if _, dup := e.commands[c.Name]; dup {
			panic("duplicate command " + c.Name)
		}
		if c.Changes != (c.Plan != nil) || (c.Query != nil) == (c.Plan != nil) {
			panic("command " + c.Name + " must have Plan if it changes things, else Query")
		}
		e.commands[c.Name] = c
	}
}

// Specs lists every command but the internal ones, sorted by name.
func (e *Engine) Specs() []registry.Spec {
	out := make([]registry.Spec, 0, len(e.commands))
	for _, c := range e.commands {
		if !c.Internal {
			out = append(out, c.Spec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Subscribe streams change events, optionally for one area only.
func (e *Engine) Subscribe(area string) (<-chan protocol.Event, func()) {
	return e.bus.Subscribe(area)
}

// Call runs a command for an actor.
func (e *Engine) Call(a Actor, req protocol.Request) protocol.Response {
	cmd, ok := e.commands[req.Command]
	if !ok {
		return fail(&protocol.Error{
			Code:    protocol.ErrUsage,
			Message: fmt.Sprintf("There is no command %q.", req.Command),
			Fix:     fmt.Sprintf("Run '%s help' to list commands.", CLIName),
		})
	}
	if cmd.Internal && !a.Root {
		return fail(&protocol.Error{
			Code:    protocol.ErrApproval,
			Message: fmt.Sprintf("%s is run by the system itself, not by people or the agent.", cmd.Name),
		})
	}
	args, err := cmd.Validate(req.Args)
	if err != nil {
		return fail(&protocol.Error{
			Code:    protocol.ErrUsage,
			Message: err.Error(),
			Fix:     fmt.Sprintf("Run '%s help %s'.", CLIName, cmd.Name),
		})
	}
	ctx := &Context{Actor: a, DryRun: req.DryRun}

	if !cmd.Changes {
		if perr := e.authorize(a, cmd.Area(), cmd.Tier, true, false); perr != nil {
			return fail(perr)
		}
		res, err := cmd.Query(ctx, args)
		if err != nil {
			return fail(asError(err))
		}
		return success(res.Text, res.Data)
	}

	if !e.lock(cmd.Name, a) {
		return fail(e.busyError())
	}
	defer e.unlock()
	if e.stopped {
		return fail(&protocol.Error{
			Code:    protocol.ErrBusy,
			Message: "The system services are stopping, so nothing was changed.",
			Fix:     "Try again once they have started again.",
		})
	}
	plan, err := cmd.Plan(ctx, args)
	if err != nil {
		return fail(asError(err))
	}
	effects, err := e.resolve(plan.Intents)
	if err != nil {
		return fail(asError(err))
	}
	if len(effects) == 0 {
		msg := plan.Unchanged
		if msg == "" {
			msg = "Nothing needs to change."
		}
		return success(msg, plan.Data)
	}
	for _, g := range e.guards {
		if err := g(effects); err != nil {
			return fail(asError(err))
		}
	}
	return e.commit(a, req, cmd, args, plan, effects)
}

// resolve reads each target's current state and drops intents that are
// already satisfied.
func (e *Engine) resolve(intents []Intent) ([]effect.Effect, error) {
	var out []effect.Effect
	for _, in := range intents {
		h, err := e.effects.Handler(in.Kind)
		if err != nil {
			return nil, err
		}
		before, err := h.Read(in.Target)
		if err != nil {
			return nil, err
		}
		// A secret, such as a new password, always changes its target.
		if in.Secret == "" && before.Equal(in.To) {
			continue
		}
		out = append(out, effect.Effect{Kind: in.Kind, Target: in.Target, Before: before, After: in.To, Secret: in.Secret})
	}
	return out, nil
}

func (e *Engine) steps(effects []effect.Effect) []protocol.Step {
	out := make([]protocol.Step, len(effects))
	for i, ef := range effects {
		out[i] = protocol.Step{
			Description: e.effects.Describe(ef),
			Kind:        ef.Kind,
			Target:      ef.Target,
			Before:      ef.Before,
			After:       ef.After,
			Reversible:  e.effects.Reversible(ef),
			Destroys:    e.effects.Destroys(ef),
		}
	}
	return out
}

func (e *Engine) commit(a Actor, req protocol.Request, cmd *Command, args Args, plan *Plan, effects []effect.Effect) protocol.Response {
	tier := max(cmd.Tier, plan.Tier)
	area := cmd.Area()
	if plan.Area != "" {
		area = plan.Area
	}
	for i, ef := range effects {
		// A step with a secret can't be taken back if a later step
		// fails, so it has to come last.
		if ef.Secret != "" && i != len(effects)-1 {
			return fail(&protocol.Error{Code: protocol.ErrInternal,
				Message: cmd.Name + " puts a secret before other steps."})
		}
	}
	steps := e.steps(effects)
	undoable, destructive := !cmd.NotUndoable, cmd.Destructive || plan.Destructive
	for _, s := range steps {
		undoable = undoable && s.Reversible
		destructive = destructive || s.Destroys
	}

	needs, perr := protocol.NeedsNothing, e.authorize(a, area, tier, undoable, destructive)
	if perr != nil {
		needs = protocol.NeedsApproval
	} else if destructive && !req.Confirm {
		needs = protocol.NeedsConfirmation
		perr = &protocol.Error{
			Code:    protocol.ErrConfirmation,
			Message: "This destroys data and can't be undone:\n" + bullets(steps),
			Fix:     "If you're sure, run it again with --confirm.",
		}
	}
	if req.DryRun {
		text := "Would:\n" + bullets(steps)
		if plan.Detail != "" {
			text += "\n\n" + plan.Detail
		}
		switch needs {
		case protocol.NeedsApproval:
			text += "\n" + perr.Message
		case protocol.NeedsConfirmation:
			text += "\nThis destroys data and can't be undone, so it needs --confirm."
		}
		resp := success(text, plan.Data)
		resp.Plan, resp.Needs = steps, needs
		return resp
	}
	if perr != nil {
		resp := fail(perr)
		resp.Plan = steps
		return resp
	}

	if err := e.apply(effects); err != nil {
		resp := fail(asError(err))
		resp.Plan = steps
		return resp
	}
	recorded := make([]effect.Effect, len(effects))
	for i, ef := range effects {
		ef.Secret = ""
		recorded[i] = ef
	}
	change, err := e.journal.Append(journal.Change{
		Time:    e.Now().UTC(),
		Actor:   a.Actor,
		Command: cmd.Name,
		Args:    redact(cmd.Spec, args),
		Reason:  req.Reason,
		Summary: plan.Done,
		Tier:    tier,
		Effects: recorded,
		Version: e.currentVersion(),
		Undoes:  plan.Undoes,
	})
	if err != nil {
		// A change that is not in history could not be undone, which
		// the design promises, so take it back.
		msg := "Couldn't record the change in history, so it was not made: " + err.Error()
		if rerr := e.revert(effects, len(effects)); rerr != nil {
			msg = "Couldn't record the change in history, and taking it back failed too: " + rerr.Error()
		}
		return fail(&protocol.Error{Code: protocol.ErrInternal, Message: msg})
	}

	text := plan.Done + "."
	if plan.Detail != "" {
		text += "\n\n" + plan.Detail + "\n"
	}
	if plan.Note != "" {
		text += "\n" + plan.Note
	}
	if !undoable {
		text += fmt.Sprintf("\nChange %d. It can't be undone.", change.ID)
	} else {
		text += fmt.Sprintf("\nChange %d. To undo it: %s undo %d", change.ID, CLIName, change.ID)
	}
	e.bus.Publish(area, protocol.Event{Type: "change", Change: &change, Text: describeChange(change)})
	resp := success(text, plan.Data)
	resp.Plan, resp.Change = steps, &change
	return resp
}

// apply makes the effects in order.  If one fails, the ones already made
// are reversed, so a change happens completely or not at all.  A handler
// that fails with a *protocol.Error, such as a usage error for a wrong
// password, has its error passed on as it is once that's done.
func (e *Engine) apply(effects []effect.Effect) error {
	for i, ef := range effects {
		if err := e.effects.Apply(ef); err != nil {
			var perr *protocol.Error
			if errors.As(err, &perr) {
				if rerr := e.revert(effects, i); rerr != nil {
					return fmt.Errorf("%s Taking back the earlier steps failed: %v", perr.Message, rerr)
				}
				return perr
			}
			msg := fmt.Sprintf("Couldn't %s: %v", lowerFirst(e.effects.Describe(ef)), err)
			if rerr := e.revert(effects, i); rerr != nil {
				return fmt.Errorf("%s. Taking back the earlier steps also failed: %v", msg, rerr)
			}
			if i > 0 {
				msg += ". The earlier steps were taken back"
			}
			return errors.New(msg + ".")
		}
		if ef.Secret != "" {
			// The state a secret leads to, such as a password's
			// fingerprint, is only known once it's applied.
			h, err := e.effects.Handler(ef.Kind)
			if err == nil {
				err = func() error {
					now, err := h.Read(ef.Target)
					effects[i].After = now
					return err
				}()
			}
			if err != nil {
				return fmt.Errorf("%s, but reading the result failed: %v", e.effects.Describe(ef), err)
			}
		}
	}
	return nil
}

// revert reverses the first n effects, last first.
func (e *Engine) revert(effects []effect.Effect, n int) error {
	var errs []error
	for i := n - 1; i >= 0; i-- {
		ef := effects[i]
		h, err := e.effects.Handler(ef.Kind)
		if err == nil {
			err = h.Apply(ef.Target, ef.Before)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ef.Target, err))
		}
	}
	return errors.Join(errs...)
}

// authorize applies the permission tiers in distro/DESIGN.md.
func (e *Engine) authorize(a Actor, area string, tier registry.Tier, undoable, destructive bool) *protocol.Error {
	agent := a.Kind == "agent"
	if agent && destructive {
		return &protocol.Error{
			Code:    protocol.ErrApproval,
			Message: "This destroys data, so a person has to do it.",
			Fix:     "Ask the user to run it.",
		}
	}
	if agent && !undoable {
		return &protocol.Error{
			Code:    protocol.ErrApproval,
			Message: "This change can't be undone, so the agent needs approval for it.",
			Fix:     "Ask the user to run it.",
		}
	}
	switch tier {
	case registry.TierRead, registry.TierOwn:
		return nil
	case registry.TierSystem:
		if a.Root {
			return nil
		}
		if agent {
			if !e.policy.AgentNeedsApproval[area] {
				return nil
			}
			return &protocol.Error{
				Code:    protocol.ErrApproval,
				Message: fmt.Sprintf("The agent needs approval for %s changes on this system.", area),
				Fix:     "Ask the user to run it.",
			}
		}
		return &protocol.Error{
			Code:    protocol.ErrApproval,
			Message: "Changing system settings needs administrator approval.",
			Fix:     "Run it as root, for example with sudo.",
		}
	default: // security-sensitive
		if a.Root && !agent {
			return nil
		}
		if agent {
			return &protocol.Error{
				Code:    protocol.ErrApproval,
				Message: "This is security-sensitive, so it needs administrator approval, and the agent can't approve its own requests.",
				Fix:     "Ask the user to run it.",
			}
		}
		return &protocol.Error{
			Code:    protocol.ErrApproval,
			Message: "This is security-sensitive, so it needs administrator approval.",
			Fix:     "Run it as root, for example with sudo.",
		}
	}
}

// redact hides secret arguments, such as passwords, before a change is
// recorded or returned.
func redact(spec registry.Spec, args Args) Args {
	out := make(Args, len(args))
	for k, v := range args {
		if a, ok := spec.Arg(k); ok && a.Kind == registry.Secret {
			v = "(hidden)"
		}
		out[k] = v
	}
	return out
}

func asError(err error) *protocol.Error {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return perr
	}
	return &protocol.Error{Code: protocol.ErrFailed, Message: err.Error()}
}

func success(text string, data any) protocol.Response {
	resp := protocol.Response{OK: true, Text: text}
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return fail(&protocol.Error{Code: protocol.ErrInternal, Message: err.Error()})
		}
		resp.Data = b
	}
	return resp
}

func fail(err *protocol.Error) protocol.Response {
	return protocol.Response{OK: false, Error: err}
}

func bullets(steps []protocol.Step) string {
	var b strings.Builder
	for i, s := range steps {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("  - " + s.Description)
	}
	return b.String()
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// NotFound, Usage and Failed build errors for commands to return.
func NotFound(format string, a ...any) error {
	return &protocol.Error{Code: protocol.ErrNotFound, Message: fmt.Sprintf(format, a...)}
}

func Usage(fix, format string, a ...any) error {
	return &protocol.Error{Code: protocol.ErrUsage, Message: fmt.Sprintf(format, a...), Fix: fix}
}
