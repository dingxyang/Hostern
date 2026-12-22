package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Wire frame kinds for herdr-core framed mode.
const (
	frameData           uint8 = 0
	frameCredit         uint8 = 1
	frameClose          uint8 = 2
	frameResize         uint8 = 3
	frameFocus          uint8 = 4
	frameFacts          uint8 = 5
	frameAutomaticInput uint8 = 6
)

const maxFramePayload = 16 << 20 // 16 MiB protocol cap

// Display describes the viewer's terminal colors and cell size.
type Display struct {
	BG     string  `json:"bg,omitempty"`
	FG     string  `json:"fg,omitempty"`
	Cursor string  `json:"cursor,omitempty"`
	Cell   *[2]int `json:"cell,omitempty"`
}

// InitialSize sets the initial columns and rows for a new terminal.
type InitialSize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// Status is an OSC 7501 Program Status Protocol record reported by a program.
type Status struct {
	State    string  `json:"state"`
	App      string  `json:"app,omitempty"`
	Title    string  `json:"title,omitempty"`
	Msg      string  `json:"msg,omitempty"`
	Kind     *string `json:"kind,omitempty"`
	Progress *int    `json:"progress,omitempty"`
}

// Foreground describes the currently running foreground process in a terminal.
type Foreground struct {
	PID  int      `json:"pid"`
	Name string   `json:"name"`
	Argv []string `json:"argv"`
	CWD  string   `json:"cwd"`
}

// TerminalInfo represents a terminal entry returned by herdr-core.
type TerminalInfo struct {
	Address    string            `json:"address"`
	Name       *string           `json:"name,omitempty"`
	Title      string            `json:"title,omitempty"`
	CWD        string            `json:"cwd"`
	Argv       []string          `json:"argv"`
	State      string            `json:"state"` // "live" or "finished"
	Status     *Status           `json:"status,omitempty"`
	Foreground *Foreground       `json:"foreground,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Cols       int               `json:"cols"`
	Rows       int               `json:"rows"`
	CreatedMS  uint64            `json:"created_ms"`
	ExitCode   *int              `json:"exit_code,omitempty"`
	Reason     *string           `json:"reason,omitempty"`
}

// DisplayName returns the best human-readable label for a herdr-core terminal.
func (t TerminalInfo) DisplayName() string {
	if t.Labels != nil {
		if n := strings.TrimSpace(t.Labels["hostern.name"]); n != "" {
			return n
		}
	}
	if t.Name != nil && strings.TrimSpace(*t.Name) != "" {
		return strings.TrimSpace(*t.Name)
	}
	if s := strings.TrimSpace(t.Title); s != "" {
		return s
	}
	if t.Foreground != nil && strings.TrimSpace(t.Foreground.Name) != "" {
		return strings.TrimSpace(t.Foreground.Name)
	}
	if len(t.Argv) > 0 && strings.TrimSpace(t.Argv[0]) != "" {
		return strings.TrimSpace(t.Argv[0])
	}
	return t.Address
}

// IsLive reports whether the terminal is still running.
func (t TerminalInfo) IsLive() bool {
	return t.State == "live"
}

// ListResult is the result of `terminal.list`.
type ListResult struct {
	Terminals      []TerminalInfo `json:"terminals"`
	HiddenFinished int            `json:"hidden_finished"`
}

// CoreInfo identifies a running herdr-core instance.
type CoreInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServerStatus is the result of `server.status`.
type ServerStatus struct {
	Core     CoreInfo `json:"core"`
	Version  string   `json:"version"`
	PID      uint32   `json:"pid"`
	UptimeMS uint64   `json:"uptime_ms"`
	Live     int      `json:"live"`
	Finished int      `json:"finished"`
}

// RunOptions configures `terminal.run`.
type RunOptions struct {
	Argv     []string          `json:"argv,omitempty"`
	Line     string            `json:"line,omitempty"`
	CWD      string            `json:"cwd,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Name     string            `json:"name,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Size     *InitialSize      `json:"size,omitempty"`
	Display  *Display          `json:"display,omitempty"`
	NoParent bool              `json:"no_parent,omitempty"`
	NoNotify bool              `json:"no_notify,omitempty"`
}

// AttachOptions configures `terminal.attach`.
type AttachOptions struct {
	Terminal            string   `json:"terminal"`
	Cols                int      `json:"cols"`
	Rows                int      `json:"rows"`
	History             int      `json:"history,omitempty"`
	Observe             bool     `json:"observe,omitempty"`
	ResizeNotifications bool     `json:"resize_notifications,omitempty"`
	Resumed             bool     `json:"resumed,omitempty"`
	Display             *Display `json:"display,omitempty"`
}

// AttachResult is the JSON-RPC result of `terminal.attach`.
type AttachResult struct {
	Channel             uint32       `json:"channel"`
	Terminal            TerminalInfo `json:"terminal"`
	ResizeNotifications bool         `json:"resize_notifications"`
	AutomaticInput      bool         `json:"automatic_input"`
}

type helloParams struct {
	Framed bool `json:"framed"`
}

type helloResult struct {
	Version string `json:"version"`
	Framed  bool   `json:"framed"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("herdr-core rpc error (%d): %s", e.Code, e.Message)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Client talks to a local herdr-core daemon.
type Client struct {
	SocketPath string
	BinaryPath string
	// DialFunc overrides Dial when non-nil (useful for tests or custom transports).
	DialFunc func(ctx context.Context, autoStart bool) (io.ReadWriteCloser, error)
	// StopFunc overrides StopServer when non-nil (useful for tests).
	StopFunc func(ctx context.Context) error
}

func (c *Client) dial(ctx context.Context, autoStart bool) (io.ReadWriteCloser, error) {
	if c.DialFunc != nil {
		return c.DialFunc(ctx, autoStart)
	}
	return Dial(ctx, c.SocketPath, c.BinaryPath, autoStart)
}

// NewClient constructs a Client using the given custom `hc` binary path (optional).
func NewClient(customBinary string) *Client {
	return &Client{
		BinaryPath: FindBinary(customBinary),
	}
}

// watchHandshake interrupts blocked reads and writes on both sockets and hc pipes.
func watchHandshake(ctx context.Context, conn io.Closer) func() error {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = conn.Close()
	})
	return func() error {
		if !stop() {
			<-done
		}
		return ctx.Err()
	}
}

func (c *Client) call(ctx context.Context, autoStart bool, method string, params any, out any) (err error) {
	conn, err := c.dial(ctx, autoStart)
	if err != nil {
		return err
	}
	defer conn.Close()
	finish := watchHandshake(ctx, conn)
	defer func() {
		if ctxErr := finish(); ctxErr != nil {
			err = ctxErr
		}
	}()

	if params == nil {
		params = struct{}{}
	}
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(conn, 64<<10)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			// Accept response without trailing newline before EOF.
		} else {
			return err
		}
	}
	var resp rpcResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode %s response: %w", method, err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return nil
}

// ServerStatus queries the running herdr-core daemon without auto-starting it.
func (c *Client) ServerStatus(ctx context.Context) (*ServerStatus, error) {
	var res ServerStatus
	if err := c.call(ctx, false, "server.status", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// EnsureRunning ensures the herdr-core daemon is started and returns its status.
func (c *Client) EnsureRunning(ctx context.Context) (*ServerStatus, error) {
	if err := EnsureServer(ctx, c.SocketPath, c.BinaryPath); err != nil {
		return nil, err
	}
	var res ServerStatus
	if err := c.call(ctx, true, "server.status", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// StopServer stops the running herdr-core daemon.
func (c *Client) StopServer(ctx context.Context) error {
	if c.StopFunc != nil {
		return c.StopFunc(ctx)
	}
	return StopServer(ctx, c.SocketPath, c.BinaryPath)
}

// List returns live terminals (and finished terminals when includeAll is true).
// It does not auto-start the daemon if none is running.
func (c *Client) List(ctx context.Context, includeAll bool) (*ListResult, error) {
	var res ListResult
	params := map[string]any{}
	if includeAll {
		params["all"] = true
	}
	if err := c.call(ctx, false, "terminal.list", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Run spawns a new persistent terminal in herdr-core (auto-starting the daemon if needed).
func (c *Client) Run(ctx context.Context, opts RunOptions) (*TerminalInfo, error) {
	var res TerminalInfo
	if err := c.call(ctx, true, "terminal.run", opts, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Kill terminates a running terminal in herdr-core.
func (c *Client) Kill(ctx context.Context, address string) (*TerminalInfo, error) {
	var res TerminalInfo
	params := map[string]any{"terminal": address}
	if err := c.call(ctx, false, "terminal.kill", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Remove deletes a finished terminal record from herdr-core.
func (c *Client) Remove(ctx context.Context, address string) error {
	params := map[string]any{"terminal": address}
	return c.call(ctx, false, "terminal.rm", params, nil)
}
