// Package control connects the CLI to the running server.
//
// The CLI edits files and SQLite itself, so it works with the server down.
// Plugins live inside the server process, though, and may veto or react to a
// change. The server therefore listens on a root-only unix socket that does
// one thing: dispatch a hook event.
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// ErrNotRunning means no server answers on the socket.
var ErrNotRunning = errors.New("gosite server is not running")

type hookRequest struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

type hookResponse struct {
	Result contracts.HookResult `json:"result"`
	Error  *apperror.ErrorBody  `json:"error,omitempty"`
}

// Status describes the running server.
type Status struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
}

// Serve listens on path until ctx ends.
func Serve(ctx context.Context, path, version string, hooks contracts.HookBus) error {
	if path == "" {
		return errors.New("no socket path configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if _, err := NewClient(path).Status(ctx); err == nil {
		return fmt.Errorf("another server already listens on %s", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Status{Version: version, PID: os.Getpid()})
	})
	mux.HandleFunc("POST /hook", func(w http.ResponseWriter, r *http.Request) {
		var req hookRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.Event == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var resp hookResponse
		result, err := hooks.Dispatch(r.Context(), req.Event, req.Payload)
		resp.Result = result
		if err != nil {
			body := apperror.From(err).Body().Error
			resp.Error = &body
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Client talks to the server and is a contracts.HookBus.
type Client struct {
	http *http.Client
	// OnMissed is called for an event no server received.
	OnMissed func(event string)
}

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrNotRunning, err)
			}
			return conn, nil
		},
	}}}
}

// Status asks the server who it is.
func (c *Client) Status(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var out Status
	return out, c.do(ctx, http.MethodGet, "/status", nil, &out)
}

// Dispatch hands an event to the server's plugins. With no server running the
// change goes ahead and OnMissed is told.
func (c *Client) Dispatch(ctx context.Context, event string, payload any) (contracts.HookResult, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return contracts.HookResult{}, err
	}
	var resp hookResponse
	err = c.do(ctx, http.MethodPost, "/hook", hookRequest{Event: event, Payload: raw}, &resp)
	if errors.Is(err, ErrNotRunning) {
		if c.OnMissed != nil {
			c.OnMissed(event)
		}
		return contracts.HookResult{EventName: event}, nil
	}
	if err != nil {
		return contracts.HookResult{}, apperror.Wrap(apperror.CodePluginOperation, "ask server plugins about "+event, err)
	}
	if resp.Error != nil {
		return resp.Result, apperror.New(resp.Error.Code, resp.Error.Message)
	}
	return resp.Result, nil
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://gosite"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
