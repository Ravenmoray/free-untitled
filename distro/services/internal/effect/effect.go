// Package effect models changes to the system as data, so they can be
// shown before they happen, recorded, and reversed later.
//
// Every effect sets one target (an rc.conf variable, a service, a ZFS
// snapshot, ...) from one state to another.  Because both states are
// recorded, undoing an effect means setting its target back, and it is
// safe to do only while the target is still in the state the effect left
// it in.
package effect

import "fmt"

// State is what a target looks like: whether it exists, and its value.
type State struct {
	Present bool   `json:"present"`
	Value   string `json:"value,omitempty"`
}

// Absent is the state of a target that does not exist.
var Absent = State{}

// Is returns the state of a target that exists with the given value.
func Is(value string) State {
	return State{Present: true, Value: value}
}

// Equal reports whether two states are the same.  The values of absent
// targets are ignored.
func (s State) Equal(o State) bool {
	if s.Present != o.Present {
		return false
	}
	return !s.Present || s.Value == o.Value
}

func (s State) String() string {
	if !s.Present {
		return "absent"
	}
	return fmt.Sprintf("%q", s.Value)
}

// Effect is one change to one target.
type Effect struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Before State  `json:"before"`
	After  State  `json:"after"`
	// Secret is passed to handlers that need one, such as a new
	// password.  It is never stored or sent anywhere.
	Secret string `json:"-"`
}

// Handler knows how to read and change one kind of target.
type Handler interface {
	// Read returns the target's current state.
	Read(target string) (State, error)
	// Apply puts the target into the given state.
	Apply(target string, to State) error
	// Describe says in plain words what changing the target does.
	Describe(target string, from, to State) string
	// CanRestore reports whether a target in state from can be put back
	// into state to faithfully.  A deleted snapshot, for example, cannot
	// be recreated with its old contents.
	CanRestore(from, to State) bool
}

// SecretApplier is implemented by handlers whose changes need a secret,
// such as a password, that must not be part of the recorded state.
type SecretApplier interface {
	ApplySecret(target string, to State, secret string) error
}

// Destroyer is implemented by handlers whose changes can destroy data,
// such as deleting a snapshot.
type Destroyer interface {
	Destroys(from, to State) bool
}

// Keeper is implemented by handlers whose effects stay when a change is
// undone.  An update's boot environment is one: undoing the update
// starts the previous system again and keeps the updated copy, which
// can't be removed while it is running and can be switched back to.
// Undo neither checks nor reverses a kept effect.
type Keeper interface {
	KeptOnUndo(from, to State) bool
}

// Sharer is implemented by handlers whose targets live outside the
// versions of the system (ZFS boot environments), so every version sees
// the same state: snapshots, and the boot environments themselves.
// Everything else, such as rc.conf or accounts, belongs to the version
// it was changed in.
type Sharer interface {
	SharedByVersions() bool
}

// Set is the collection of handlers, by kind.
type Set map[string]Handler

// Handler returns the handler for a kind, or an error naming it.
func (s Set) Handler(kind string) (Handler, error) {
	h, ok := s[kind]
	if !ok {
		return nil, fmt.Errorf("no handler for effect kind %q", kind)
	}
	return h, nil
}

// Describe describes an effect using its kind's handler.
func (s Set) Describe(e Effect) string {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return fmt.Sprintf("%s %s: %s -> %s", e.Kind, e.Target, e.Before, e.After)
	}
	return h.Describe(e.Target, e.Before, e.After)
}

// Apply makes an effect, passing its secret if it has one.
func (s Set) Apply(e Effect) error {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return err
	}
	if e.Secret != "" {
		sa, ok := h.(SecretApplier)
		if !ok {
			return fmt.Errorf("%s changes don't take secrets", e.Kind)
		}
		return sa.ApplySecret(e.Target, e.After, e.Secret)
	}
	return h.Apply(e.Target, e.After)
}

// Destroys reports whether an effect destroys data.
func (s Set) Destroys(e Effect) bool {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return false
	}
	d, ok := h.(Destroyer)
	return ok && d.Destroys(e.Before, e.After)
}

// Kept reports whether an effect stays when its change is undone.
func (s Set) Kept(e Effect) bool {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return false
	}
	k, ok := h.(Keeper)
	return ok && k.KeptOnUndo(e.Before, e.After)
}

// Shared reports whether every version of the system sees the effect's
// target the same way.
func (s Set) Shared(e Effect) bool {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return false
	}
	sh, ok := h.(Sharer)
	return ok && sh.SharedByVersions()
}

// Reversible reports whether an effect can be undone.  A kept effect
// doesn't stand in the way: undo leaves it as it is.
func (s Set) Reversible(e Effect) bool {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return false
	}
	if k, ok := h.(Keeper); ok && k.KeptOnUndo(e.Before, e.After) {
		return true
	}
	return h.CanRestore(e.After, e.Before)
}
