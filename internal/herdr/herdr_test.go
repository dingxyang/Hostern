package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

type mockHerdrServer struct {
	mu          sync.Mutex
	terminals   map[string]TerminalInfo
	lastResize  [2]uint16
	receivedIn  bytes.Buffer
	creditTotal uint32
	closedCh    bool
}

func startMockHerdrServer(t *testing.T) (*mockHerdrServer, *Client) {
	t.Helper()
	s := &mockHerdrServer{
		terminals: map[string]TerminalInfo{
			"t1": {
				Address: "t1",
				Title:   "claude",
				CWD:     "/tmp/demo",
				Argv:    []string{"claude"},
				State:   "live",
				Status:  &Status{State: "working", Msg: "editing"},
				Cols:    80,
				Rows:    24,
			},
		},
	}
	client := &Client{
		DialFunc: func(_ context.Context, _ bool) (io.ReadWriteCloser, error) {
			c1, c2 := net.Pipe()
			go s.handleConn(c2)
			return c1, nil
		},
	}
	return s, client
}

func (s *mockHerdrServer) handleConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return
	}
	writePlain := func(result any, rpcErr *rpcError) {
		var raw json.RawMessage
		if result != nil {
			raw, _ = json.Marshal(result)
		}
		idRaw, _ := json.Marshal(req.ID)
		resp, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", ID: idRaw, Result: raw, Error: rpcErr})
		_, _ = conn.Write(append(resp, '\n'))
	}
	switch req.Method {
	case "server.status":
		s.mu.Lock()
		live := 0
		for _, term := range s.terminals {
			if term.State == "live" {
				live++
			}
		}
		s.mu.Unlock()
		writePlain(ServerStatus{
			Core:    CoreInfo{ID: "mock-core", Name: "test"},
			Version: "0.1.21-mock",
			PID:     4242,
			Live:    live,
		}, nil)
	case "terminal.list":
		s.mu.Lock()
		list := make([]TerminalInfo, 0, len(s.terminals))
		for _, term := range s.terminals {
			list = append(list, term)
		}
		s.mu.Unlock()
		writePlain(ListResult{Terminals: list}, nil)
	case "terminal.run":
		b, _ := json.Marshal(req.Params)
		var opts RunOptions
		_ = json.Unmarshal(b, &opts)
		term := TerminalInfo{
			Address: "t2",
			Title:   opts.Name,
			CWD:     opts.CWD,
			Argv:    opts.Argv,
			Labels:  opts.Labels,
			State:   "live",
			Cols:    80,
			Rows:    24,
		}
		s.mu.Lock()
		s.terminals[term.Address] = term
		s.mu.Unlock()
		writePlain(term, nil)
	case "terminal.kill":
		b, _ := json.Marshal(req.Params)
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(b, &p)
		s.mu.Lock()
		term, ok := s.terminals[p.Terminal]
		if ok {
			term.State = "finished"
			s.terminals[p.Terminal] = term
		}
		s.mu.Unlock()
		if !ok {
			writePlain(nil, &rpcError{Code: -32000, Message: "not found"})
			return
		}
		writePlain(term, nil)
	case "hello":
		writePlain(helloResult{Version: "0.1.21-mock", Framed: true}, nil)
		s.handleFramed(conn, br)
	}
}

func (s *mockHerdrServer) handleFramed(conn net.Conn, br *bufio.Reader) {
	ch, kind, payload, err := readFrame(br)
	if err != nil || ch != 0 || kind != frameData {
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(payload, &req); err != nil || req.Method != "terminal.attach" {
		return
	}
	b, _ := json.Marshal(req.Params)
	var opts AttachOptions
	_ = json.Unmarshal(b, &opts)

	s.mu.Lock()
	term := s.terminals[opts.Terminal]
	s.mu.Unlock()

	const streamCh uint32 = 7
	resRaw, _ := json.Marshal(AttachResult{
		Channel:  streamCh,
		Terminal: term,
	})
	idRaw, _ := json.Marshal(req.ID)
	respPayload, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", ID: idRaw, Result: resRaw})
	_ = writeFrame(conn, streamCh, frameData, []byte("hello-first-paint\r\n"))
	if err := writeFrame(conn, 0, frameData, respPayload); err != nil {
		return
	}

	// Send first paint + large chunk to trigger credit replenishment.
	_ = writeFrame(conn, streamCh, frameData, bytes.Repeat([]byte("A"), 20<<10))

	for {
		c, k, p, err := readFrame(br)
		if err != nil {
			return
		}
		if c != streamCh {
			continue
		}
		switch k {
		case frameData:
			s.mu.Lock()
			s.receivedIn.Write(p)
			s.mu.Unlock()
		case frameResize:
			if len(p) == 4 {
				s.mu.Lock()
				s.lastResize = [2]uint16{
					binary.LittleEndian.Uint16(p[0:2]),
					binary.LittleEndian.Uint16(p[2:4]),
				}
				s.mu.Unlock()
			}
		case frameCredit:
			if len(p) == 4 {
				s.mu.Lock()
				s.creditTotal += binary.LittleEndian.Uint32(p[0:4])
				s.mu.Unlock()
			}
		case frameClose:
			s.mu.Lock()
			s.closedCh = true
			s.mu.Unlock()
			return
		}
	}
}

func TestClientRPCAndFramedAttach(t *testing.T) {
	srv, client := startMockHerdrServer(t)
	ctx := context.Background()

	status, err := client.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if status.Version != "0.1.21-mock" || status.Live != 1 {
		t.Fatalf("unexpected status: %+v", status)
	}

	list, err := client.List(ctx, false)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list.Terminals) != 1 || list.Terminals[0].Address != "t1" {
		t.Fatalf("unexpected list: %+v", list)
	}

	created, err := client.Run(ctx, RunOptions{
		CWD:      "/tmp/work",
		Line:     "codex",
		Labels:   map[string]string{"hostern.name": "Codex"},
		NoParent: true,
		NoNotify: true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if created.Address != "t2" || created.DisplayName() != "Codex" {
		t.Fatalf("unexpected created: %+v", created)
	}

	attachCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ac, err := client.Attach(attachCtx, AttachOptions{
		Terminal: "t1",
		Cols:     120,
		Rows:     40,
		History:  5000,
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	cancel()
	if ac.Address() != "t1" {
		t.Fatalf("expected address t1, got %q", ac.Address())
	}

	// Read first paint + 20 KiB payload.
	wantLen := len("hello-first-paint\r\n") + (20 << 10)
	got := make([]byte, wantLen)
	if _, err := io.ReadFull(ac, got); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if !bytes.HasPrefix(got, []byte("hello-first-paint\r\n")) {
		t.Fatalf("unexpected prefix: %q", got[:32])
	}

	if _, err := ac.Write([]byte("ls -la\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := ac.Resize(140, 48); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Wait for credit replenishment before closing.
	creditDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(creditDeadline) {
		srv.mu.Lock()
		ok := srv.creditTotal >= (20 << 10)
		srv.mu.Unlock()
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := ac.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		done := srv.closedCh && srv.creditTotal >= (20<<10) && srv.lastResize == [2]uint16{140, 48} && srv.receivedIn.String() == "ls -la\r"
		srv.mu.Unlock()
		if done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	srv.mu.Lock()
	if srv.receivedIn.String() != "ls -la\r" {
		t.Fatalf("expected input %q, got %q", "ls -la\r", srv.receivedIn.String())
	}
	if srv.lastResize != [2]uint16{140, 48} {
		t.Fatalf("expected resize [140 48], got %v", srv.lastResize)
	}
	if srv.creditTotal < (20 << 10) {
		t.Fatalf("expected credit >= %d, got %d", 20<<10, srv.creditTotal)
	}
	if !srv.closedCh {
		t.Fatalf("expected server to receive frameClose on detach")
	}
	srv.mu.Unlock()

	killed, err := client.Kill(ctx, "t2")
	if err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if killed.State != "finished" {
		t.Fatalf("expected finished state, got %q", killed.State)
	}
}

func TestSilentPeerCancellation(t *testing.T) {
	for _, method := range []string{"rpc", "attach"} {
		t.Run(method, func(t *testing.T) {
			local, peer := net.Pipe()
			defer peer.Close()
			client := &Client{DialFunc: func(context.Context, bool) (io.ReadWriteCloser, error) { return local, nil }}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if method == "rpc" {
					_, err := client.ServerStatus(ctx)
					done <- err
				} else {
					_, err := client.Attach(ctx, AttachOptions{})
					done <- err
				}
			}()
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := bufio.NewReader(peer).ReadBytes('\n'); err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case err := <-done:
				if err != context.Canceled {
					t.Fatalf("got %v, want cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("blocked after cancellation")
			}
		})
	}
}

func TestClientStopServer(t *testing.T) {
	called := false
	client := &Client{
		StopFunc: func(context.Context) error {
			called = true
			return nil
		},
	}
	if err := client.StopServer(context.Background()); err != nil {
		t.Fatalf("StopServer: %v", err)
	}
	if !called {
		t.Fatal("expected StopFunc to be called")
	}

	wantErr := errors.New("stop failed")
	client.StopFunc = func(context.Context) error { return wantErr }
	if err := client.StopServer(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

func TestStopServerUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	if err := StopServer(context.Background(), "", ""); err == nil {
		t.Fatal("expected error when binary is empty")
	}

	dir := t.TempDir()
	sock := filepath.Join(dir, "hc.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	argsLog := filepath.Join(dir, "args.txt")
	script := filepath.Join(dir, "fake-hc")
	body := "#!/bin/sh\necho \"$@\" > " + argsLog + "\nrm -f \"$HC_SOCKET\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	if err := StopServer(context.Background(), sock, script); err != nil {
		t.Fatalf("StopServer: %v", err)
	}
	gotArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	if string(bytes.TrimSpace(gotArgs)) != "server stop" {
		t.Fatalf("expected 'server stop', got %q", string(gotArgs))
	}
}

func TestIsNotRunning(t *testing.T) {
	if IsNotRunning(nil) {
		t.Fatal("nil error should not report not running")
	}
	for _, err := range []error{
		os.ErrNotExist,
		&net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ENOENT)},
		&net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		errors.New("herdr-core (hc) not found"),
	} {
		if !IsNotRunning(err) {
			t.Fatalf("expected IsNotRunning(%v) == true", err)
		}
	}
	for _, err := range []error{
		errors.New("boom"),
		&net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.EACCES)},
	} {
		if IsNotRunning(err) {
			t.Fatalf("expected IsNotRunning(%v) == false", err)
		}
	}
}
