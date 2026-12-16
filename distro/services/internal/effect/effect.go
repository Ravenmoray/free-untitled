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

// Reversible reports whether an effect can be undone.
func (s Set) Reversible(e Effect) bool {
	h, err := s.Handler(e.Kind)
	if err != nil {
		return false
	}
	return h.CanRestore(e.After, e.Before)
}
