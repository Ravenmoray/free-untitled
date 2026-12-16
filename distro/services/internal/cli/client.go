package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

// Client talks to the daemon.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
	enc  *json.Encoder
}

// Dial connects to the daemon's socket.
func Dial(path string) (*Client, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, r: bufio.NewReader(conn), enc: json.NewEncoder(conn)}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// Do sends a request and reads its response.
func (c *Client) Do(req protocol.Request) (protocol.Response, error) {
	var resp protocol.Response
	if err := c.enc.Encode(req); err != nil {
		return resp, err
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return resp, err
	}
	err = json.Unmarshal(line, &resp)
	return resp, err
}

// Registry fetches every command's description.
func (c *Client) Registry() ([]registry.Spec, error) {
	resp, err := c.Do(protocol.Request{Op: protocol.OpRegistry})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("registry: %s", resp.Error.Message)
	}
	var specs []registry.Spec
	err = json.Unmarshal(resp.Data, &specs)
	return specs, err
}

// Watch streams change events to fn until fn returns false or the
// connection ends.
func (c *Client) Watch(area string, fn func(protocol.Event) bool) error {
	resp, err := c.Do(protocol.Request{Op: protocol.OpWatch, Area: area})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("watch: %s", resp.Error.Message)
	}
	for {
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			return err
		}
		var ev protocol.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			return err
		}
		if !fn(ev) {
			return nil
		}
	}
}
