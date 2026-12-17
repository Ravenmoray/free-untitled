// Package protocol defines the messages exchanged with the service
// daemon over its UNIX socket.  Each message is one line of JSON.
//
// A client sends a Request and reads one Response, except for "watch",
// after which the daemon sends Events until the client disconnects.
package protocol

import (
	"encoding/json"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
)

// DefaultSocket is where the daemon listens.
const DefaultSocket = "/var/run/utd.sock"

// Operations.
const (
	OpRegistry = "registry" // list every command's Spec
	OpCall     = "call"     // run a command
	OpWatch    = "watch"    // stream change events
)

// Request is sent by clients.
type Request struct {
	Op      string            `json:"op"`
	Command string            `json:"command,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	// DryRun shows what a command would change without changing it.
	DryRun bool `json:"dry_run,omitempty"`
	// Confirm acknowledges that a destructive change can't be undone.
	Confirm bool `json:"confirm,omitempty"`
	// Reason is recorded in history; the AI agent always gives one.
	Reason string `json:"reason,omitempty"`
	// Area limits OpWatch to one area, such as "service".
	Area string `json:"area,omitempty"`
}

// Step is one planned or applied change, in plain words.
type Step struct {
	Description string       `json:"description"`
	Kind        string       `json:"kind"`
	Target      string       `json:"target"`
	Before      effect.State `json:"before"`
	After       effect.State `json:"after"`
	Reversible  bool         `json:"reversible"`
	Destroys    bool         `json:"destroys,omitempty"`
}

// Needs says what a change still needs before it can be made.
const (
	NeedsNothing      = ""
	NeedsConfirmation = "confirmation" // destroys data: re-run with confirm
	NeedsApproval     = "approval"     // an administrator must approve
)

// Error codes.  Clients map them to exit statuses.
const (
	ErrUsage         = "usage"          // bad command or arguments
	ErrNotFound      = "not_found"      // no such service, snapshot, ...
	ErrApproval      = "needs_approval" // caller lacks the permission
	ErrConfirmation  = "needs_confirmation"
	ErrConflict      = "conflict"       // changed since; cannot undo
	ErrAlreadyUndone = "already_undone" // the change was undone already
	ErrNotUndoable   = "not_undoable"   // the change can't be undone at all
	ErrFailed        = "failed"         // the system refused the change
	ErrBusy          = "busy"           // another change is in progress; try again later
	ErrInternal      = "internal"
)

// Error explains a failure and, where possible, how to fix it.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Response answers a Request.
type Response struct {
	OK bool `json:"ok"`
	// Text is the result in plain words, for people.
	Text string `json:"text,omitempty"`
	// Data is the result as structured data, for programs.
	Data json.RawMessage `json:"data,omitempty"`
	// Plan lists what a change did, or would do with DryRun.
	Plan []Step `json:"plan,omitempty"`
	// Needs is set on dry runs when the change would need more.
	Needs string `json:"needs,omitempty"`
	// Change is the recorded change, when something changed.
	Change *journal.Change `json:"change,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Event is sent to watchers.
type Event struct {
	Type   string          `json:"type"` // "change"
	Change *journal.Change `json:"change,omitempty"`
	Text   string          `json:"text"`
}
