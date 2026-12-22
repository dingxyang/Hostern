package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func TestHerdrCountsAndAttachedTracking(t *testing.T) {
	leafAttached := newLeafPane(store.Entry{Kind: store.Local, Name: "Claude"}, nil)
	leafAttached.herdrAddress = "t1"
	s := &session{
		name:       "Claude",
		kind:       store.Local,
		rootPane:   leafAttached,
		activePane: leafAttached,
	}
	app := &localTerm{
		workspace: workspaceState{
			tabs:   []*session{s},
			active: s,
		},
		herdr: herdrState{
			connected: true,
			terminals: []herdr.TerminalInfo{
				{Address: "t1", State: "live", Status: &herdr.Status{State: "working"}},
				{Address: "t2", State: "live", Status: &herdr.Status{State: "blocked"}},
				{Address: "t3", State: "live"},
				{Address: "t4", State: "finished"},
			},
		},
	}

	total, detached, blocked := app.herdrCounts()
	if total != 3 {
		t.Fatalf("expected total=3 live terminals, got %d", total)
	}
	if detached != 2 {
		t.Fatalf("expected detached=2 background terminals, got %d", detached)
	}
	if blocked != 1 {
		t.Fatalf("expected blocked=1 awaiting input, got %d", blocked)
	}
	if !s.isHerdrBacked() {
		t.Fatalf("expected session to report isHerdrBacked()=true")
	}
	if s.hasNonPersistentRunningProcess() {
		t.Fatalf("expected herdr-backed session to report hasNonPersistentRunningProcess()=false")
	}
	if app.hasAnyNonPersistentRunningSession() {
		t.Fatalf("expected hasAnyNonPersistentRunningSession()=false when only herdr-backed sessions exist")
	}
}

func TestHerdrCloseTabSkipsConfirmModal(t *testing.T) {
	leaf := newLeafPane(store.Entry{Kind: store.Local, Name: "Codex"}, nil)
	leaf.herdrAddress = "t9"
	s := &session{
		name:       "Codex",
		kind:       store.Local,
		rootPane:   leaf,
		activePane: leaf,
	}
	app := &localTerm{
		settings: settingsState{
			prefs: store.Preferences{
				ConfirmCloseActive: true,
				HerdrCore:          true,
			},
		},
		workspace: workspaceState{
			tabs:   []*session{s},
			active: s,
		},
		herdr: herdrState{
			loading: true, // prevent background refresh goroutine in unit test
		},
	}

	app.requestCloseTab(s)
	if app.modals.confirmCloseOpen {
		t.Fatalf("expected herdr-backed tab to detach without opening confirmCloseOpen modal")
	}
	if len(app.workspace.tabs) != 0 {
		t.Fatalf("expected tab to be closed after detach, got %d tabs", len(app.workspace.tabs))
	}
}

func TestHerdrDisplayAndEnv(t *testing.T) {
	th := &terminal.Theme{
		Foreground: ui.Hex("#e5e5e5"),
		Background: ui.Hex("#1e1e1e"),
		Cursor:     ui.Hex("#ffffff"),
	}
	d := herdrDisplayFor(th)
	if d == nil || d.FG != "#e5e5e5" || d.BG != "#1e1e1e" || d.Cursor != "#ffffff" {
		t.Fatalf("unexpected display: %+v", d)
	}
	env := herdrRunEnv([]string{"HTTP_PROXY=http://127.0.0.1:7890"})
	if env["TERM"] != "xterm-256color" || env["COLORTERM"] != "truecolor" || env["HTTP_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected env: %+v", env)
	}
}

func TestHerdrPreferencesPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	prefs := store.Preferences{
		HerdrCore:     true,
		HerdrCorePath: " /Users/dxy/.local/bin/hc ",
	}.WithDefaults("13")
	if err := store.SavePreferences(path, prefs); err != nil {
		t.Fatalf("SavePreferences: %v", err)
	}
	loaded, err := store.LoadPreferences(path, "13")
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if !loaded.HerdrCore {
		t.Fatalf("expected HerdrCore=true after reload")
	}
	if loaded.HerdrCorePath != "/Users/dxy/.local/bin/hc" {
		t.Fatalf("expected trimmed HerdrCorePath, got %q", loaded.HerdrCorePath)
	}
}

// Exercise startup through the normal window entry point, including the hc
// handshake and replay, with a server that has recycled one saved address.
func TestRestoreLiveSplitWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("requires libghostty-vt")
	}
	dir := t.TempDir()
	infos := []herdr.TerminalInfo{
		{Address: "t1", State: "live", CreatedMS: 10, CWD: dir, Cols: 100, Rows: 30},
		{Address: "t2", State: "live", CreatedMS: 20, CWD: dir, Cols: 60, Rows: 30, Status: &herdr.Status{State: "blocked"}},
		{Address: "t3", State: "live", CreatedMS: 99, CWD: dir},
	}
	client := &herdr.Client{DialFunc: func(ctx context.Context, _ bool) (io.ReadWriteCloser, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			r := bufio.NewReader(peer)
			var req struct {
				Method string
				ID     int
			}
			line, err := r.ReadBytes('\n')
			if err != nil || json.Unmarshal(line, &req) != nil {
				return
			}
			reply := func(result any) { _ = json.NewEncoder(peer).Encode(map[string]any{"id": req.ID, "result": result}) }
			switch req.Method {
			case "server.status":
				reply(herdr.ServerStatus{Version: "test"})
			case "terminal.list":
				reply(herdr.ListResult{Terminals: infos})
			case "hello":
				reply(map[string]bool{"framed": true})
				var hdr [9]byte
				if _, err := io.ReadFull(r, hdr[:]); err != nil {
					return
				}
				payload := make([]byte, binary.LittleEndian.Uint32(hdr[5:]))
				if _, err := io.ReadFull(r, payload); err != nil {
					return
				}
				var attach struct {
					ID     int
					Params herdr.AttachOptions
				}
				if json.Unmarshal(payload, &attach) != nil {
					return
				}
				for _, info := range infos {
					if info.Address != attach.Params.Terminal {
						continue
					}
					result, _ := json.Marshal(map[string]any{"id": attach.ID, "result": herdr.AttachResult{Channel: 7, Terminal: info}})
					binary.LittleEndian.PutUint32(hdr[5:], uint32(len(result)))
					_, _ = peer.Write(hdr[:])
					_, _ = peer.Write(result)
					_, _ = io.Copy(io.Discard, r)
					return
				}
			}
		}()
		return local, nil
	}}
	saved := store.WorkspaceTab{Name: "build", ManualTitle: true, Pinned: true, Focus: "t2", Active: true, Root: &store.WorkspacePane{Axis: "horizontal", Size: 360,
		First: &store.WorkspacePane{Address: "t1", CreatedMS: 10}, Second: &store.WorkspacePane{Axis: "vertical", Size: 200, First: &store.WorkspacePane{Address: "t2", CreatedMS: 20}, Second: &store.WorkspacePane{Address: "t3", CreatedMS: 30}}}}
	app := &localTerm{herdr: herdrState{client: client}, settings: settingsState{prefs: store.Preferences{HerdrCore: true}, statePath: filepath.Join(dir, "state.json"), state: store.AppState{Workspace: []store.WorkspaceTab{saved}}}, workspace: workspaceState{openOnStart: true}}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 900, 600)
	view.Frame()
	tab := app.workspace.active
	if len(app.workspace.tabs) != 1 || tab == nil || tab.name != "build" || !tab.pinned || tab.paneCount() != 2 || tab.rootPane.axis != splitHorizontal || tab.rootPane.size != 360 || tab.activePane.herdrAddress != "t2" || tab.rootPane.first.term == nil || tab.rootPane.second.term == nil {
		t.Fatalf("workspace restoration failed: tabs=%d active=%+v", len(app.workspace.tabs), tab)
	}
	if st := app.tabHerdrStatus(tab); st == nil || st.State != "blocked" {
		t.Fatalf("tab status=%v", st)
	}
	app.closeSessions()
	state, _, err := store.LoadAppState(app.settings.statePath, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Workspace) != 1 || state.Workspace[0].Focus != "t2" || state.Workspace[0].Root.Second.Address != "t2" {
		t.Fatalf("saved layout=%+v", state.Workspace)
	}
}

func TestHerdrStopDaemon(t *testing.T) {
	stopped := false
	app := &localTerm{
		herdr: herdrState{
			client: &herdr.Client{
				StopFunc: func(context.Context) error {
					stopped = true
					return nil
				},
			},
			connected:   true,
			confirmStop: true,
			version:     "0.1.21",
			terminals:   []herdr.TerminalInfo{{Address: "t1", State: "live"}},
			statuses:    map[string]*herdr.Status{"t1": {State: "working"}},
		},
	}

	app.stopHerdrDaemon()
	if !stopped {
		t.Fatal("expected StopServer to be invoked")
	}
	if app.herdr.connected || app.herdr.confirmStop || app.herdr.version != "" || len(app.herdr.terminals) != 0 || len(app.herdr.statuses) != 0 || app.herdr.lastErr != "" {
		t.Fatalf("unexpected herdr state after stop: %+v", app.herdr)
	}

	app.herdr.connected = true
	app.herdr.client.StopFunc = func(context.Context) error { return errors.New("boom") }
	app.stopHerdrDaemon()
	if !app.herdr.connected {
		t.Fatal("expected connected to remain true when stop fails")
	}
	if app.herdr.lastErr != "boom" {
		t.Fatalf("expected lastErr=boom, got %q", app.herdr.lastErr)
	}
}

func TestHerdrModalStopButton(t *testing.T) {
	stopCount := 0
	app := &localTerm{
		settings: settingsState{
			prefs: store.Preferences{Language: "en"}.WithDefaults("13"),
		},
		herdr: herdrState{
			client: &herdr.Client{
				StopFunc: func(context.Context) error {
					stopCount++
					return nil
				},
			},
			connected: true,
			version:   "0.1.21",
			modalOpen: true,
		},
	}

	// 1. No running terminals: clicking Stop stops immediately.
	view := ui.NewTester(app.herdrModalView, 800, 600)
	view.Frame()
	if err := view.Click("Stop herdr-core"); err != nil {
		t.Fatalf("click Stop herdr-core: %v", err)
	}
	if stopCount != 1 || app.herdr.connected {
		t.Fatalf("expected immediate stop, stopCount=%d connected=%v", stopCount, app.herdr.connected)
	}

	// 2. With live terminals: first click asks for confirmation, cancel aborts, confirm stops.
	app.herdr.connected = true
	app.herdr.terminals = []herdr.TerminalInfo{{Address: "t1", State: "live"}}
	view.Frame()
	if err := view.Click("Stop herdr-core"); err != nil {
		t.Fatalf("click Stop herdr-core with live terminals: %v", err)
	}
	if stopCount != 1 || !app.herdr.confirmStop {
		t.Fatalf("expected confirmation prompt instead of immediate stop, stopCount=%d confirmStop=%v", stopCount, app.herdr.confirmStop)
	}
	view.Frame()
	if err := view.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	if app.herdr.confirmStop || stopCount != 1 {
		t.Fatalf("expected Cancel to clear confirmStop, confirmStop=%v stopCount=%d", app.herdr.confirmStop, stopCount)
	}

	view.Frame()
	if err := view.Click("Stop herdr-core"); err != nil {
		t.Fatalf("click Stop herdr-core after cancel: %v", err)
	}
	view.Frame()
	if err := view.Click("Confirm Stop"); err != nil {
		t.Fatalf("click Confirm Stop: %v", err)
	}
	if stopCount != 2 || app.herdr.connected || app.herdr.confirmStop {
		t.Fatalf("expected daemon stopped after confirmation, stopCount=%d connected=%v confirmStop=%v", stopCount, app.herdr.connected, app.herdr.confirmStop)
	}
}

func TestHerdrRefreshSilentDoesNotToggleLoadingOrShowOfflineError(t *testing.T) {
	var seenLoading, seenRefreshing bool
	dialErr := &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ENOENT)}
	var app *localTerm
	app = &localTerm{
		herdr: herdrState{
			modalOpen: true,
			client: &herdr.Client{
				DialFunc: func(context.Context, bool) (io.ReadWriteCloser, error) {
					seenLoading = app.herdr.loading
					seenRefreshing = app.herdr.refreshing
					return nil, dialErr
				},
			},
		},
	}

	// Background/silent refresh must not toggle loading (prevents button flicker)
	// and must not surface a red error banner when the daemon is simply offline.
	app.refreshHerdrState()
	if seenLoading {
		t.Fatal("expected silent refreshHerdrState not to set loading=true")
	}
	if !seenRefreshing {
		t.Fatal("expected silent refreshHerdrState to set refreshing=true while in flight")
	}
	if app.herdr.loading || app.herdr.refreshing {
		t.Fatalf("expected loading/refreshing cleared after refresh, got loading=%v refreshing=%v", app.herdr.loading, app.herdr.refreshing)
	}
	if app.herdr.lastErr != "" {
		t.Fatalf("expected no lastErr when daemon is not running, got %q", app.herdr.lastErr)
	}

	// Unexpected transport/protocol errors should still surface in the modal.
	dialErr = &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.EACCES)}
	app.refreshHerdrState()
	if app.herdr.lastErr == "" {
		t.Fatal("expected unexpected error to populate lastErr")
	}

	// Interactive refresh toggles loading and clears stale lastErr when daemon is merely offline.
	dialErr = &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ENOENT)}
	seenLoading = false
	app.refreshHerdrStateInteractive()
	if !seenLoading {
		t.Fatal("expected refreshHerdrStateInteractive to set loading=true")
	}
	if app.herdr.loading || app.herdr.refreshing {
		t.Fatalf("expected loading/refreshing cleared after interactive refresh, got loading=%v refreshing=%v", app.herdr.loading, app.herdr.refreshing)
	}
	if app.herdr.lastErr != "" {
		t.Fatalf("expected interactive refresh to clear stale error when offline, got %q", app.herdr.lastErr)
	}
}
