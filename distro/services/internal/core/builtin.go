package core

import (
	"fmt"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

func (e *Engine) historyCommand() *Command {
	return &Command{
		Spec: registry.Spec{
			Name:    "history",
			Summary: "Show recent changes: what changed, who changed it and why",
			Args: []registry.Arg{
				{Name: "limit", Kind: registry.Int, Default: "20", Help: "how many changes to show; 0 for all"},
			},
			Tier: registry.TierRead,
		},
		Query: func(ctx *Context, a Args) (*Result, error) {
			changes := e.journal.Recent(a.Int("limit"))
			if len(changes) == 0 {
				return &Result{Text: "No changes yet.", Data: changes}, nil
			}
			current := e.currentVersion()
			var b strings.Builder
			fmt.Fprintf(&b, "%5s  %-12s  %-16s  %s\n", "ID", "When", "Who", "What")
			for _, c := range changes {
				what := c.Summary
				if e.madeElsewhere(c, current) {
					what += fmt.Sprintf(" (in %s)", c.Version)
				}
				if c.UndoneBy != 0 && !e.journal.Active(c.ID) {
					what += fmt.Sprintf(" (undone by %d)", c.UndoneBy)
				}
				if c.Reason != "" {
					what += " - " + c.Reason
				}
				fmt.Fprintf(&b, "%5d  %-12s  %-16s  %s\n",
					c.ID, c.Time.Local().Format("Jan _2 15:04"), c.Actor, what)
			}
			return &Result{Text: strings.TrimRight(b.String(), "\n"), Data: changes}, nil
		},
	}
}

func (e *Engine) undoCommand() *Command {
	return &Command{
		Spec: registry.Spec{
			Name:    "undo",
			Summary: "Reverse an earlier change",
			Args: []registry.Arg{
				{Name: "change", Kind: registry.Int, Required: true, Positional: true,
					Help: "the change's ID, from history"},
			},
			// The real tier is the original change's; see Plan.
			Tier:    registry.TierRead,
			Changes: true,
		},
		Plan: func(ctx *Context, a Args) (*Plan, error) {
			id := a.Int("change")
			c, ok := e.journal.Get(id)
			if !ok {
				return nil, NotFound("There is no change %d.", id)
			}
			if !e.journal.Active(id) {
				return nil, &protocol.Error{
					Code:    protocol.ErrAlreadyUndone,
					Message: fmt.Sprintf("Change %d was already undone by change %d.", id, c.UndoneBy),
					Fix:     fmt.Sprintf("To redo it, undo change %d.", c.UndoneBy),
				}
			}
			if err := e.checkUndoable(c); err != nil {
				return nil, err
			}
			if err := e.checkUnchanged(c); err != nil {
				return nil, err
			}
			plan := &Plan{
				Tier:   c.Tier,
				Done:   fmt.Sprintf("Undid change %d (%s)", c.ID, c.Summary),
				Undoes: c.ID,
				Area:   areaOf(e, c),
			}
			if current := e.currentVersion(); e.madeElsewhere(c, current) {
				plan.Note = fmt.Sprintf("Change %d was made in %s.  Settings belong to the version of the system they were changed in, so this undoes it in %s, the version running now.",
					c.ID, c.Version, current)
			}
			for i := len(c.Effects) - 1; i >= 0; i-- {
				ef := c.Effects[i]
				if e.effects.Kept(ef) {
					continue
				}
				plan.Intents = append(plan.Intents, Intent{Kind: ef.Kind, Target: ef.Target, To: ef.Before})
			}
			return plan, nil
		},
	}
}

// madeElsewhere reports whether a change touched settings that belong to
// a version of the system other than the current one.
func (e *Engine) madeElsewhere(c journal.Change, current string) bool {
	if c.Version == "" || current == "" || c.Version == current {
		return false
	}
	for _, ef := range c.Effects {
		if !e.effects.Shared(ef) {
			return true
		}
	}
	return false
}

// checkUndoable refuses changes that can't be reversed faithfully, such
// as deleting a snapshot or setting a password.
func (e *Engine) checkUndoable(c journal.Change) error {
	refuse := func(why string) error {
		return &protocol.Error{
			Code:    protocol.ErrNotUndoable,
			Message: fmt.Sprintf("Change %d (%s) can't be undone: %s.", c.ID, c.Summary, why),
		}
	}
	if cmd, ok := e.commands[c.Command]; ok {
		switch {
		case cmd.Destructive:
			return refuse("it destroyed data")
		case cmd.NotUndoable:
			return refuse("this kind of change is permanent")
		}
	}
	for _, ef := range c.Effects {
		if !e.effects.Reversible(ef) {
			return refuse(lowerFirst(e.effects.Describe(ef)) + " can't be reversed")
		}
	}
	return nil
}

// checkUnchanged makes sure every target a change touched is still as the
// change left it.  Otherwise undoing it would overwrite something newer.
func (e *Engine) checkUnchanged(c journal.Change) error {
	var changed []string
	targets := map[string]bool{}
	for _, ef := range c.Effects {
		if e.effects.Kept(ef) {
			continue
		}
		h, err := e.effects.Handler(ef.Kind)
		if err != nil {
			return err
		}
		now, err := h.Read(ef.Target)
		if err != nil {
			return err
		}
		if !now.Equal(ef.After) {
			changed = append(changed, fmt.Sprintf("%s is now %s, not %s", ef.Target, now, ef.After))
			targets[ef.Kind+":"+ef.Target] = true
		}
	}
	if len(changed) == 0 {
		return nil
	}
	msg := fmt.Sprintf("Change %d can't be undone because things it changed have changed since:\n  - %s",
		c.ID, strings.Join(changed, "\n  - "))
	fix := "Change them back first, then undo it."
	var later []string
	for _, l := range e.journal.After(c.ID, targets) {
		if e.journal.Active(l.ID) {
			later = append(later, fmt.Sprint(l.ID))
		}
	}
	if len(later) > 0 {
		fix = fmt.Sprintf("Undo the later changes first: %s.", strings.Join(later, ", "))
	}
	return &protocol.Error{Code: protocol.ErrConflict, Message: msg, Fix: fix}
}

// areaOf is the area a change belongs to, following undos back to the
// original command.
func areaOf(e *Engine, c journal.Change) string {
	for c.Undoes != 0 {
		orig, ok := e.journal.Get(c.Undoes)
		if !ok {
			break
		}
		c = orig
	}
	if cmd, ok := e.commands[c.Command]; ok {
		return cmd.Area()
	}
	area, _, _ := strings.Cut(c.Command, " ")
	return area
}

func describeChange(c journal.Change) string {
	return fmt.Sprintf("Change %d by %s: %s", c.ID, c.Actor, c.Summary)
}
