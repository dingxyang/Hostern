package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	palettematch "github.com/dingxyang/localterm/internal/palette"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func TestSplitPaneTreeLifecycle(t *testing.T) {
	e := store.Entry{ID: "local-1", Kind: store.Local, Name: "Work", Path: t.TempDir()}
	s := &session{entryID: e.ID, name: e.Name, kind: e.Kind, launchEntry: e}
	root := s.ensureRootPane()
	if s.paneCount() != 1 || s.activePaneNode() != root {
		t.Fatalf("expected single root pane, got count=%d", s.paneCount())
	}

	leaf2 := newLeafPane(e, nil)
	split1 := &paneNode{id: "s1", axis: splitHorizontal, size: 300, first: root, second: leaf2}
	s.rootPane = split1
	s.setActivePane(leaf2)
	if s.paneCount() != 2 || s.activePaneNode() != leaf2 {
		t.Fatalf("expected 2 panes, got %d", s.paneCount())
	}

	leaf3 := newLeafPane(e, nil)
	split2 := &paneNode{id: "s2", axis: splitVertical, size: 200, first: leaf2, second: leaf3}
	if !s.rootPane.replace(leaf2, split2) {
		t.Fatal("replace failed")
	}
	s.setActivePane(leaf3)
	if s.paneCount() != 3 {
		t.Fatalf("expected 3 panes, got %d", s.paneCount())
	}

	next, ok := s.rootPane.removeLeaf(leaf3)
	if !ok {
		t.Fatal("removeLeaf failed")
	}
	s.rootPane = next
	if s.paneCount() != 2 {
		t.Fatalf("expected 2 panes after removal, got %d", s.paneCount())
	}
}

func TestCloseShortcutClosesPaneBeforeTab(t *testing.T) {
	left := newLeafPane(store.Entry{}, nil)
	right := newLeafPane(store.Entry{}, nil)
	tab := &session{
		name:       "Terminal",
		rootPane:   &paneNode{id: "split", axis: splitHorizontal, size: 240, first: left, second: right},
		activePane: right,
	}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
	}
	view := ui.NewTester(app.view, 800, 530)

	view.Key(ui.Super, ui.KeyW)
	if len(app.workspace.tabs) != 1 || app.workspace.active != tab {
		t.Fatal("closing a split pane removed its tab")
	}
	if tab.rootPane != left || tab.activePane != left {
		t.Fatal("closing the active pane did not leave its sibling active")
	}

	view.Key(ui.Super, ui.KeyW)
	if len(app.workspace.tabs) != 0 || app.workspace.active != nil {
		t.Fatal("closing a single-pane tab did not remove the tab")
	}
}

func TestTabReorderAndNavigation(t *testing.T) {
	t1 := &session{name: "Pinned", pinned: true}
	t2 := &session{name: "Tab A"}
	t3 := &session{name: "Tab B"}
	t4 := &session{name: "Tab C"}
	app := &localTerm{
		workspace: workspaceState{
			tabs:   []*session{t1, t2, t3, t4},
			active: t2,
		},
	}

	// Cannot reorder across pinned boundary.
	app.reorderTab(t2, t1, false)
	if app.workspace.tabs[0] != t1 {
		t.Fatal("unpinned tab crossed pinned boundary")
	}

	// Move Tab C before Tab A.
	app.reorderTab(t4, t2, false)
	want := []*session{t1, t4, t2, t3}
	if !slices.Equal(app.workspace.tabs, want) {
		t.Fatalf("unexpected order after reorder: %+v", app.workspace.tabs)
	}

	// Cycle & index activation.
	app.activateVisibleTab(0)
	if app.workspace.active != t1 {
		t.Fatal("activateVisibleTab(0) did not activate t1")
	}
	app.cycleVisibleTab(-1)
	if app.workspace.active != t3 {
		t.Fatal("cycleVisibleTab(-1) did not wrap to last tab")
	}
	app.cycleVisibleTab(1)
	if app.workspace.active != t1 {
		t.Fatal("cycleVisibleTab(1) did not wrap to first tab")
	}
}

func TestCommandPaletteFuzzySearchAndMRU(t *testing.T) {
	dir := t.TempDir()
	tree, err := store.NewTree([]store.Entry{
		{ID: "h1", Kind: store.Host, Name: "Production API", Host: "prod.example.com"},
		{ID: "d1", Kind: store.Local, Name: "Hostern Repo", Path: dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	tab := &session{entryID: "h1", name: "Production API", kind: store.Host}
	app := &localTerm{
		tree: treeState{tree: tree},
		workspace: workspaceState{
			tabs:   []*session{tab},
			active: tab,
		},
		settings: settingsState{
			state: store.AppState{RecentConnections: []string{"h1"}},
		},
	}

	items := app.paletteItems("prod")
	if len(items) < 2 {
		t.Fatalf("expected tab + ssh + sftp matches for 'prod', got %d", len(items))
	}
	if _, ok := palettematch.Match("hstrn", "Hostern Repo"); !ok {
		t.Fatal("expected subsequence fuzzy match to succeed")
	}
	if _, ok := palettematch.Match("zzz", "Hostern Repo"); ok {
		t.Fatal("expected non-matching query to fail")
	}
}

func TestAgentStartupCommandAndMigration(t *testing.T) {
	prefs := store.Preferences{
		AgentArguments: [2]string{"--model o3", "--dangerously-skip-permissions"},
		AgentPaths:     map[string]string{"codex": "/opt/bin/codex"},
	}.WithDefaults("13")

	if len(prefs.Agents) != 3 {
		t.Fatalf("expected 3 default agent presets, got %d", len(prefs.Agents))
	}
	if prefs.Agents[0].CustomPath != "/opt/bin/codex" || prefs.Agents[0].Arguments != "--model o3" {
		t.Fatalf("legacy codex config not migrated: %+v", prefs.Agents[0])
	}
	if prefs.Agents[1].Arguments != "--dangerously-skip-permissions" {
		t.Fatalf("legacy claude config not migrated: %+v", prefs.Agents[1])
	}

	cmd := buildAgentStartupCommand("/usr/local/bin/my agent", store.AgentConfig{
		Arguments: "--fast",
		Env:       "FOO=bar baz\nAPI_MODE=dev",
	})
	if !strings.Contains(cmd, "FOO='bar baz'") || !strings.Contains(cmd, "API_MODE=dev") ||
		!strings.Contains(cmd, "'/usr/local/bin/my agent'") || !strings.HasSuffix(cmd, "--fast") {
		t.Fatalf("unexpected agent startup command: %q", cmd)
	}
}

func TestResolveLinkAndGitBranch(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	target, line, col, isLocal := terminal.ResolveLink("main.go:42:7", dir)
	if !isLocal || target != file || line != 42 || col != 7 {
		t.Fatalf("ResolveLink = (%q, %d, %d, %v), want (%q, 42, 7, true)", target, line, col, isLocal, file)
	}
	_, _, _, isLocalURL := terminal.ResolveLink("https://example.com", dir)
	if isLocalURL {
		t.Fatal("HTTPS URL should not be classified as local path")
	}

	// Git branch reader
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feat/m4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sysenv.ReadGitBranch(dir); got != "feat/m4" {
		t.Fatalf("ReadGitBranch = %q, want feat/m4", got)
	}
}

func TestTabBarR4Compliance(t *testing.T) {
	t1 := &session{name: "Tab0"}
	t2 := &session{name: "Tab1"}
	app := &localTerm{
		workspace: workspaceState{
			tabs:          []*session{t1, t2},
			active:        t1,
			sidebarHidden: true,
		},
	}
	view := ui.NewTester(app.view, 800, 480)
	if err := view.RightClick("Tab0"); err != nil {
		t.Fatal(err)
	}
	if len(view.Menu()) == 0 {
		t.Fatalf("Tab0 menu empty on 1st right-click; texts=%v", view.Texts())
	}
}
