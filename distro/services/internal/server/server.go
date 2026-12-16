// Package server serves the engine on a UNIX socket.  It identifies each
// caller by the kernel's record of who opened the connection, never by
// anything the caller says about itself.
package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/user"
	"strconv"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/journal"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
)

// Server answers requests on a UNIX socket.
type Server struct {
	Engine *core.Engine
	// AgentUsers are the accounts the AI agent runs as.
	AgentUsers map[string]bool
	Log        *log.Logger
}

// Listen creates the socket.  Anyone may connect; what each caller may do
// is decided per request from their identity.
func Listen(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve accepts connections until the listener is closed.
func (s *Server) Serve(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(conn.(*net.UnixConn))
	}
}

func (s *Server) logf(format string, a ...any) {
	if s.Log != nil {
		s.Log.Printf(format, a...)
	}
}

func (s *Server) actor(conn *net.UnixConn) (core.Actor, error) {
	uid, err := peerUID(conn)
	if err != nil {
		return core.Actor{}, err
	}
	a := core.Actor{Actor: journal.Actor{UID: uid, User: strconv.Itoa(uid), Kind: "person"}, Root: uid == 0}
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		a.User = u.Username
	}
	if s.AgentUsers[a.User] && !a.Root {
		a.Kind = "agent"
	}
	return a, nil
}

func (s *Server) handle(conn *net.UnixConn) {
	defer conn.Close()
	actor, err := s.actor(conn)
	if err != nil {
		s.logf("rejecting connection: can't identify caller: %v", err)
		return
	}
	r := bufio.NewReader(conn)
	enc := json.NewEncoder(conn)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			if !errors.Is(err, io.EOF) {
				s.logf("%s: read: %v", actor.User, err)
			}
			return
		}
		var req protocol.Request
		if jerr := json.Unmarshal(line, &req); jerr != nil {
			enc.Encode(protocol.Response{Error: &protocol.Error{
				Code: protocol.ErrUsage, Message: "Bad request: " + jerr.Error()}})
			return
		}
		switch req.Op {
		case protocol.OpRegistry:
			specs, _ := json.Marshal(s.Engine.Specs())
			enc.Encode(protocol.Response{OK: true, Data: specs})
		case protocol.OpCall:
			resp := s.Engine.Call(actor, req)
			if resp.Change != nil {
				s.logf("change %d by %s: %s", resp.Change.ID, actor.Actor, resp.Change.Summary)
			}
			enc.Encode(resp)
		case protocol.OpWatch:
			s.watch(conn, enc, req.Area)
			return
		default:
			enc.Encode(protocol.Response{Error: &protocol.Error{
				Code: protocol.ErrUsage, Message: fmt.Sprintf("Unknown operation %q.", req.Op)}})
		}
		if err != nil {
			return
		}
	}
}

// watch streams events until the client goes away.
func (s *Server) watch(conn *net.UnixConn, enc *json.Encoder, area string) {
	events, cancel := s.Engine.Subscribe(area)
	defer cancel()
	enc.Encode(protocol.Response{OK: true, Text: "Watching for changes."})
	gone := make(chan struct{})
	go func() {
		io.Copy(io.Discard, conn)
		close(gone)
	}()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return
			}
			if err := enc.Encode(ev); err != nil {
				return
			}
		case <-gone:
			return
		}
	}
}
