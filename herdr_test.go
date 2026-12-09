package main

import (
	"path/filepath"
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
