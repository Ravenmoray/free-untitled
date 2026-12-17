// Package journal keeps the history of changes made through the
// services: who made each one, why, and exactly what it changed, so it
// can be shown and undone.
//
// The journal is an append-only file of JSON lines, one change per line.
package journal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

// Actor is who asked for a change.
type Actor struct {
	UID  int    `json:"uid"`
	User string `json:"user"`
	// Kind is "person" or "agent".
	Kind string `json:"kind"`
}

func (a Actor) String() string {
	if a.Kind == "agent" {
		return a.User + " (agent)"
	}
	return a.User
}

// Change is one recorded change.
type Change struct {
	ID      int               `json:"id"`
	Time    time.Time         `json:"time"`
	Actor   Actor             `json:"actor"`
	Command string            `json:"command"`
	Args    map[string]string `json:"args,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Summary string            `json:"summary"`
	Tier    registry.Tier     `json:"tier"`
	Effects []effect.Effect   `json:"effects"`
	// Version is the version of the system (boot environment) that was
	// running.  History is shared by all versions, but most settings
	// belong to the version they were changed in.
	Version string `json:"version,omitempty"`
	// Undoes is the ID of the change this one reversed, if any.
	Undoes int `json:"undoes,omitempty"`
	// UndoneBy is the ID of the change that reversed this one.  It is
	// not stored; it is worked out from later changes' Undoes.
	UndoneBy int `json:"undone_by,omitempty"`
}

// Journal is the history of changes.
type Journal struct {
	mu      sync.Mutex
	path    string
	changes []Change // in ID order; IDs start at 1
}

// Open reads the journal at path, creating it if needed.  An empty path
// keeps the journal in memory only, for tests.
func Open(path string) (*Journal, error) {
	j := &Journal{path: path}
	if path == "" {
		return j, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for line := 1; sc.Scan(); line++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var c Change
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if c.ID != len(j.changes)+1 {
			return nil, fmt.Errorf("%s:%d: change %d out of order", path, line, c.ID)
		}
		j.add(c)
	}
	return j, sc.Err()
}

func (j *Journal) add(c Change) {
	c.UndoneBy = 0
	j.changes = append(j.changes, c)
	if c.Undoes > 0 && c.Undoes <= len(j.changes) {
		j.changes[c.Undoes-1].UndoneBy = c.ID
	}
}

// NextID returns the ID the next change will get.
func (j *Journal) NextID() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.changes) + 1
}

// Append records a change, giving it the next ID, and returns it.
func (j *Journal) Append(c Change) (Change, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	c.ID = len(j.changes) + 1
	c.UndoneBy = 0
	if j.path != "" {
		b, err := json.Marshal(c)
		if err != nil {
			return Change{}, err
		}
		f, err := os.OpenFile(j.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
		if err != nil {
			return Change{}, err
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			f.Close()
			return Change{}, err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return Change{}, err
		}
		if err := f.Close(); err != nil {
			return Change{}, err
		}
	}
	j.add(c)
	return c, nil
}

// Get returns the change with the given ID.
func (j *Journal) Get(id int) (Change, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if id < 1 || id > len(j.changes) {
		return Change{}, false
	}
	return j.changes[id-1], true
}

// Active reports whether a change's effects are in place: it was never
// undone, or the change that undid it was itself undone.
func (j *Journal) Active(id int) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.active(id)
}

func (j *Journal) active(id int) bool {
	for id >= 1 && id <= len(j.changes) {
		undoer := j.changes[id-1].UndoneBy
		if undoer == 0 {
			return true
		}
		if j.changes[undoer-1].UndoneBy == 0 {
			return false
		}
		id = j.changes[undoer-1].UndoneBy
	}
	return true
}

// Recent returns up to n changes, newest first.  n <= 0 means all.
func (j *Journal) Recent(n int) []Change {
	j.mu.Lock()
	defer j.mu.Unlock()
	if n <= 0 || n > len(j.changes) {
		n = len(j.changes)
	}
	out := make([]Change, 0, n)
	for i := len(j.changes) - 1; i >= len(j.changes)-n; i-- {
		out = append(out, j.changes[i])
	}
	return out
}

// After returns the changes made after the given one that touched any
// of the given targets, oldest first.
func (j *Journal) After(id int, targets map[string]bool) []Change {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Change
	for i := id; i < len(j.changes); i++ {
		for _, e := range j.changes[i].Effects {
			if targets[e.Kind+":"+e.Target] {
				out = append(out, j.changes[i])
				break
			}
		}
	}
	return out
}
