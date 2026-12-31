package main

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func TestEmptyWorkspaceAndToolbarInteractions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	updates := make(chan func(), 8)
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json")),
		workspace: workspaceState{sidebar: 270},
		update:    func(fn func()) { updates <- fn },
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 900, 580)

	// Empty sidebar shows onboarding card; empty workspace shows quick actions.
	if !view.HasText("尚未添加连接或目录") || !view.HasText("打开本地终端") || !view.HasText("快速启动器") {
		t.Fatalf("missing empty sidebar or empty workspace onboarding; texts=%v", view.Texts())
	}

	// Toolbar ⌘K pill opens Command Palette.
	click(t, view, "快速启动器 (⌘K)")
	if !app.modals.palette.open {
		t.Fatal("clicking toolbar ⌘K button did not open command palette")
	}
	view.Key(0, ui.KeyEscape)
	if app.modals.palette.open {
		t.Fatal("Escape did not close command palette")
	}

	// Right-clicking the sidebar toggle button switches workspace view mode directly.
	if err := view.RightClick("隐藏侧栏"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("项目视图"); err != nil {
		t.Fatal(err)
	}
	if app.currentViewMode() != viewModeProjects {
		t.Fatalf("view mode = %q, want %q", app.currentViewMode(), viewModeProjects)
	}

	// Single-clicking the '+' button directly launches a terminal in 1 click.
	click(t, view, "新建终端")
	if len(app.workspace.tabs) != 1 || app.workspace.active == nil {
		t.Fatalf("single click on '+' should launch a terminal immediately, tabs=%d", len(app.workspace.tabs))
	}
}

func TestTabPinProtectionAndDoubleClickRename(t *testing.T) {
	pinned := &session{name: "PinnedTab", pinned: true}
	normal := &session{name: "NormalTab"}
	app := &localTerm{
		workspace: workspaceState{
			tabs:          []*session{pinned, normal},
			active:        normal,
			sidebarHidden: true,
		},
	}
	view := ui.NewTester(app.view, 760, 480)

	// Pinned tab must hide its close button to prevent accidental clicks, while normal tab shows it.
	if _, ok := view.Find("关闭 PinnedTab"); ok {
		t.Fatal("pinned tab should not render an inline close button")
	}
	if _, ok := view.Find("关闭 NormalTab"); !ok {
		t.Fatal("unpinned tab should render its inline close button")
	}

	// Double-clicking a tab title opens the rename modal, and Enter submits immediately.
	r, ok := view.Find("NormalTab")
	if !ok {
		t.Fatal("missing NormalTab")
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	view.Press(cx, cy)
	view.Release(cx, cy)
	view.Press(cx, cy)
	view.Release(cx, cy)
	if app.modals.tabTitle == nil || !app.modals.tabTitle.open {
		t.Fatal("double-clicking tab title did not open rename dialog")
	}
	view.Key(ui.Super, ui.KeyA)
	view.Type("Server Alpha")
	view.Key(0, ui.KeyEnter)
	if app.modals.tabTitle.open || normal.name != "Server Alpha" || !normal.manualTitle {
		t.Fatalf("Enter in rename modal did not save title: open=%v name=%q", app.modals.tabTitle.open, normal.name)
	}
}

func TestSplitPaneDirectionalNavMaximizeAndZoom(t *testing.T) {
	conn1, peer1 := net.Pipe()
	conn2, peer2 := net.Pipe()
	t.Cleanup(func() {
		_ = conn1.Close()
		_ = peer1.Close()
		_ = conn2.Close()
		_ = peer2.Close()
	})
	term1, err := terminal.New(terminal.Options{Conn: conn1})
	if err != nil {
		t.Fatal(err)
	}
	term2, err := terminal.New(terminal.Options{Conn: conn2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = term1.Close()
		_ = term2.Close()
	})

	left := newLeafPane(store.Entry{Kind: store.Local, Name: "Left"}, term1)
	right := newLeafPane(store.Entry{Kind: store.Local, Name: "Right"}, term2)
	tab := &session{
		name:       "SplitSession",
		rootPane:   &paneNode{id: "root", axis: splitHorizontal, size: 380, first: left, second: right},
		activePane: left,
		term:       term1,
	}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
	}
	view := ui.NewTester(app.view, 800, 520)
	view.Frame()

	// Directional navigation: Cmd+Alt+Right moves focus from left pane to right pane.
	view.Key(ui.Super|ui.Alt, ui.KeyRight)
	if tab.activePaneNode() != right {
		t.Fatal("Cmd+Alt+Right did not focus the right split pane")
	}
	view.Key(ui.Super|ui.Alt, ui.KeyLeft)
	if tab.activePaneNode() != left {
		t.Fatal("Cmd+Alt+Left did not focus the left split pane")
	}

	// Cycle pane with Cmd+]
	view.Key(ui.Super, ui.KeyBracketRight)
	if tab.activePaneNode() != right {
		t.Fatal("Cmd+] did not cycle to the next split pane")
	}

	// Maximize active pane with Cmd+Shift+Enter and restore via banner button.
	view.Key(ui.Super|ui.Shift, ui.KeyEnter)
	if tab.zoomedPane != right || !view.HasText("当前分屏已临时最大化") {
		t.Fatal("Cmd+Shift+Enter did not maximize active pane")
	}
	click(t, view, "还原分屏")
	if tab.zoomedPane != nil || view.HasText("当前分屏已临时最大化") {
		t.Fatal("Restore Split button did not unzoom the pane")
	}

	// Terminal font zoom shortcuts: Cmd+=, Cmd+-, Cmd+0.
	view.Key(ui.Super, ui.KeyEqual)
	if right.zoomDelta != 1 {
		t.Fatalf("zoomDelta after Cmd+= = %v, want 1", right.zoomDelta)
	}
	view.Key(ui.Super, ui.KeyMinus)
	view.Key(ui.Super, ui.KeyMinus)
	if right.zoomDelta != -1 {
		t.Fatalf("zoomDelta after two Cmd+- = %v, want -1", right.zoomDelta)
	}
	view.Key(ui.Super, ui.Key0)
	if right.zoomDelta != 0 {
		t.Fatalf("zoomDelta after Cmd+0 = %v, want 0", right.zoomDelta)
	}

	// Case-sensitive search option on Terminal.
	term1.Feed([]byte("AlphaCase\r\nalphacase\r\n"))
	allMatches, err := term1.SearchWithOptions("AlphaCase", false, false)
	if err != nil || len(allMatches) != 2 {
		t.Fatalf("case-insensitive SearchWithOptions = %d matches (%v), want 2", len(allMatches), err)
	}
	exactMatches, err := term1.SearchWithOptions("AlphaCase", false, true)
	if err != nil || len(exactMatches) != 1 {
		t.Fatalf("case-sensitive SearchWithOptions = %d matches (%v), want 1", len(exactMatches), err)
	}
}

func TestSettingsDirtyGuardAndBuiltInShortcuts(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	app := &localTerm{
		workspace: workspaceState{sidebar: 270},
		settings:  settingsState{path: settingsPath},
	}
	view := ui.NewTester(app.view, 860, 620)

	click(t, view, "设置")
	click(t, view, "快捷键")
	if !view.HasText("内置工作区与终端快捷键") || !view.HasText("⌘K") || !view.HasText("⌘⇧↩") {
		t.Fatalf("built-in shortcuts section missing in settings; texts=%v", view.Texts())
	}

	// Modify a setting so draft becomes dirty.
	click(t, view, "外观")
	click(t, view, "仅打开主窗口")
	if !view.HasText("有未保存的更改") {
		t.Fatal("dirty indicator should appear when settings draft has unsaved changes")
	}

	// Clicking Back prompts before discarding changes.
	click(t, view, "返回")
	if !app.settings.open || !app.settings.confirmDiscard || !view.HasText("放弃未保存的更改？") {
		t.Fatal("clicking Back with unsaved changes should show confirmation modal")
	}
	click(t, view, "继续编辑")
	if !app.settings.open || app.settings.confirmDiscard {
		t.Fatal("Keep Editing should close confirmation modal and stay in settings")
	}

	// Escape also triggers confirmation, and Discard exits without saving.
	view.Key(0, ui.KeyEscape)
	if !app.settings.confirmDiscard {
		t.Fatal("Escape with unsaved changes should open confirmation modal")
	}
	click(t, view, "放弃更改")
	if app.settings.open || app.settings.prefs.SkipStartupTerminal {
		t.Fatal("Discard should close settings and revert unsaved changes")
	}
}

func TestCommandPaletteWorkspaceActions(t *testing.T) {
	tab := &session{name: "WorkShell"}
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json")),
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebar: 270},
	}
	view := ui.NewTester(app.view, 860, 560)

	view.Key(ui.Super, ui.KeyK)
	if !app.modals.palette.open {
		t.Fatal("Cmd+K did not open command palette")
	}
	view.Type("项目视图")
	view.Key(0, ui.KeyEnter)
	if app.modals.palette.open || app.currentViewMode() != viewModeProjects {
		t.Fatalf("executing Switch to Project View from palette failed: mode=%q", app.currentViewMode())
	}
}

func TestSFTPBreadcrumbsHistoryMultiSelectDragAndBatchConflicts(t *testing.T) {
	localDir, remoteDir, f := newTestSFTPSession(t)
	subDir := filepath.Join(localDir, "sub")
	if err := os.MkdirAll(filepath.Join(subDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("local-"+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested", "deep.txt"), []byte("deep"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-populate b.txt on remote to trigger batch conflict prompt.
	if err := os.WriteFile(filepath.Join(remoteDir, "b.txt"), []byte("remote-old-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	for pane, location := range map[*filePane]sftpfs.Location{
		&f.local:  {Dir: localDir},
		&f.remote: {Dir: remoteDir, Client: f.client},
	} {
		dir, items, err := location.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		pane.Show(dir, items)
		pane.recordHistory(dir)
	}

	rootLocalDir := f.local.Dir
	tab := &session{entryID: "sftp-ux", name: "SFTP · UX", kind: store.Host, files: f}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
	}
	view := ui.NewTester(app.view, 980, 580)

	// 1. Navigate into sub -> nested, then click breadcrumb "sub/" and use Back/Forward history!
	app.refreshFiles(f, &f.local, "sub", nil)
	app.refreshFiles(f, &f.local, "nested", nil)
	view.Frame()
	view.Frame()
	if filepath.Base(f.local.Dir) != "nested" {
		t.Fatalf("expected nested dir, got %q", f.local.Dir)
	}
	click(t, view, "sub/")
	if filepath.Base(f.local.Dir) != "sub" {
		t.Fatalf("clicking breadcrumb 'sub/' did not navigate, dir=%q", f.local.Dir)
	}
	click(t, view, "后退")
	if filepath.Base(f.local.Dir) != "nested" {
		t.Fatalf("Back button did not return to 'nested', dir=%q", f.local.Dir)
	}
	click(t, view, "前进")
	if filepath.Base(f.local.Dir) != "sub" {
		t.Fatalf("Forward button did not advance to 'sub', dir=%q", f.local.Dir)
	}
	click(t, view, "上一级")
	if f.local.Dir != rootLocalDir {
		t.Fatalf("Parent folder did not return to root localDir, got %q want %q", f.local.Dir, rootLocalDir)
	}

	// 2. Range selection (SelectRange) + Batch Upload Conflict -> Skip Existing & Overwrite All.
	f.local.SelectOnly("a.txt")
	f.local.SelectRange("c.txt")
	view.Frame()
	selectedNames := make([]string, 0)
	for _, it := range f.local.SelectedItems() {
		selectedNames = append(selectedNames, it.Name())
	}
	if !slices.Equal(selectedNames, []string{"a.txt", "b.txt", "c.txt"}) {
		t.Fatalf("SelectRange selected %v, want [a.txt b.txt c.txt]", selectedNames)
	}

	click(t, view, "上传 → (3)")
	if !view.HasText("批量上传名称冲突") {
		t.Fatalf("expected batch upload conflict dialog; texts=%v", view.Texts())
	}
	click(t, view, "跳过冲突")
	if got, err := os.ReadFile(filepath.Join(remoteDir, "a.txt")); err != nil || string(got) != "local-a.txt" {
		t.Fatalf("a.txt not uploaded: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(remoteDir, "b.txt")); err != nil || string(got) != "remote-old-b" {
		t.Fatalf("skipped b.txt should remain untouched: %q, %v", got, err)
	}

	// Drag selected files from Local pane onto Remote pane -> choose Overwrite All!
	aRect, ok := view.Find("a.txt")
	if !ok {
		t.Fatal("missing a.txt in local pane")
	}
	remoteTitle, ok := view.Find("远程")
	if !ok {
		t.Fatal("missing remote pane header")
	}
	view.Press(aRect.X+20, aRect.Y+aRect.H/2)
	view.Move(remoteTitle.X+80, aRect.Y+40)
	view.Release(remoteTitle.X+80, aRect.Y+40)
	if !view.HasText("批量上传名称冲突") {
		t.Fatalf("dragging selected files across panes did not trigger batch conflict dialog; texts=%v", view.Texts())
	}
	click(t, view, "全部覆盖")
	if got, err := os.ReadFile(filepath.Join(remoteDir, "b.txt")); err != nil || string(got) != "local-b.txt" {
		t.Fatalf("Overwrite All did not overwrite remote b.txt: %q, %v", got, err)
	}

	// 3. Local non-empty folder recursive deletion works symmetrically.
	f.local.SelectOnly("sub")
	view.Frame()
	if err := view.RightClick("sub"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("删除…"); err != nil {
		t.Fatal(err)
	}
	click(t, view, "确认删除")
	if _, err := os.Stat(subDir); !os.IsNotExist(err) {
		t.Fatalf("non-empty local folder 'sub' should be recursively deleted, err=%v", err)
	}
}

func TestCloseSplitPaneViaContextMenuAndShortcut(t *testing.T) {
	newSplitApp := func() (*localTerm, *session, *paneNode, *paneNode, *ui.Tester) {
		conn1, peer1 := net.Pipe()
		conn2, peer2 := net.Pipe()
		t.Cleanup(func() {
			_ = conn1.Close()
			_ = peer1.Close()
			_ = conn2.Close()
			_ = peer2.Close()
		})
		term1, err := terminal.New(terminal.Options{Conn: conn1})
		if err != nil {
			t.Fatal(err)
		}
		term2, err := terminal.New(terminal.Options{Conn: conn2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = term1.Close()
			_ = term2.Close()
		})
		left := newLeafPane(store.Entry{Kind: store.Local, Name: "Left"}, term1)
		right := newLeafPane(store.Entry{Kind: store.Local, Name: "Right"}, term2)
		tab := &session{
			name:       "SplitSession",
			rootPane:   &paneNode{id: "root", axis: splitHorizontal, size: 380, first: left, second: right},
			activePane: right,
			term:       term2,
		}
		app := &localTerm{
			workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		}
		view := ui.NewTester(app.view, 800, 520)
		view.Frame()
		return app, tab, left, right, view
	}

	t.Run("contextMenuCloseActivePane", func(t *testing.T) {
		app, tab, left, right, view := newSplitApp()
		view.RightClickAt(right.lastBounds.X+right.lastBounds.W/2, right.lastBounds.Y+right.lastBounds.H/2)
		if err := view.ChooseMenuItem("关闭当前分屏"); err != nil {
			t.Fatalf("choose close active pane: %v", err)
		}
		view.Frame()
		if len(app.workspace.tabs) != 1 || app.workspace.active != tab {
			t.Fatalf("tab should remain open after closing one split pane: tabs=%d active=%v", len(app.workspace.tabs), app.workspace.active)
		}
		if tab.paneCount() != 1 || tab.rootPane != left || tab.activePane != left {
			t.Fatalf("expected left pane to remain active: count=%d root=%v active=%v", tab.paneCount(), tab.rootPane, tab.activePane)
		}
		if tab.activeTerm() != left.term || left.term == nil {
			t.Fatalf("expected left terminal to remain active")
		}
	})

	t.Run("contextMenuCloseLeftPane", func(t *testing.T) {
		app, tab, left, right, view := newSplitApp()
		view.RightClickAt(left.lastBounds.X+left.lastBounds.W/2, left.lastBounds.Y+left.lastBounds.H/2)
		if err := view.ChooseMenuItem("关闭当前分屏"); err != nil {
			t.Fatalf("choose close active pane on left: %v", err)
		}
		view.Frame()
		if len(app.workspace.tabs) != 1 || app.workspace.active != tab {
			t.Fatalf("tab should remain open after closing left split pane: tabs=%d active=%v", len(app.workspace.tabs), app.workspace.active)
		}
		if tab.paneCount() != 1 || tab.rootPane != right || tab.activePane != right {
			t.Fatalf("expected right pane to remain active: count=%d root=%v active=%v", tab.paneCount(), tab.rootPane, tab.activePane)
		}
		if tab.activeTerm() != right.term || right.term == nil {
			t.Fatalf("expected right terminal to remain active")
		}
	})

	t.Run("contextMenuCloseZoomedPane", func(t *testing.T) {
		app, tab, left, right, view := newSplitApp()
		tab.zoomedPane = right
		view.Frame()
		view.Frame()
		view.RightClickAt(right.lastBounds.X+right.lastBounds.W/2, right.lastBounds.Y+right.lastBounds.H/2)
		if err := view.ChooseMenuItem("关闭当前分屏"); err != nil {
			t.Fatalf("choose close active pane while zoomed: %v", err)
		}
		view.Frame()
		if len(app.workspace.tabs) != 1 || app.workspace.active != tab {
			t.Fatalf("tab should remain open after closing zoomed pane: tabs=%d", len(app.workspace.tabs))
		}
		if tab.zoomedPane != nil || tab.paneCount() != 1 || tab.rootPane != left || tab.activePane != left {
			t.Fatalf("expected unzoomed left pane to remain active: zoomed=%v count=%d root=%v active=%v", tab.zoomedPane, tab.paneCount(), tab.rootPane, tab.activePane)
		}
	})

	t.Run("shortcutCloseActivePane", func(t *testing.T) {
		app, tab, left, _, view := newSplitApp()
		view.Key(ui.Super, ui.KeyW)
		view.Frame()
		if len(app.workspace.tabs) != 1 || app.workspace.active != tab {
			t.Fatalf("tab should remain open after Cmd+W on split pane: tabs=%d", len(app.workspace.tabs))
		}
		if tab.paneCount() != 1 || tab.rootPane != left || tab.activePane != left {
			t.Fatalf("expected left pane to remain active after Cmd+W: count=%d root=%v active=%v", tab.paneCount(), tab.rootPane, tab.activePane)
		}
	})
}

func TestCloseSFTPSplitPaneViaContextMenuAndButton(t *testing.T) {
	newTermAndSFTP := func() (*localTerm, *session, *paneNode, *paneNode, *ui.Tester) {
		conn, peer := net.Pipe()
		t.Cleanup(func() {
			_ = conn.Close()
			_ = peer.Close()
		})
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = term.Close() })
		_, remoteDir, files := newTestSFTPSession(t)
		if err := os.WriteFile(filepath.Join(remoteDir, "demo.txt"), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		items, err := os.ReadDir(remoteDir)
		if err != nil {
			t.Fatal(err)
		}
		infos := make([]os.FileInfo, 0, len(items))
		for _, it := range items {
			info, err := it.Info()
			if err == nil {
				infos = append(infos, info)
			}
		}
		files.remote.Show(remoteDir, infos)
		files.localCollapsed = true

		left := newLeafPane(store.Entry{Kind: store.Host, Name: "SSH"}, term)
		right := newFileLeafPane(store.Entry{Kind: store.Host, Name: "SSH"}, files)
		tab := &session{
			kind:       store.Host,
			name:       "SSHWithSFTP",
			rootPane:   &paneNode{id: "root", axis: splitHorizontal, size: 400, first: left, second: right},
			activePane: right,
		}
		app := &localTerm{
			workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		}
		view := ui.NewTester(app.view, 900, 560)
		view.Frame()
		view.Frame()
		return app, tab, left, right, view
	}

	t.Run("closeViaHeaderButton", func(t *testing.T) {
		app, tab, left, _, view := newTermAndSFTP()
		click(t, view, "关闭当前分屏")
		view.Frame()
		if len(app.workspace.tabs) != 1 || tab.paneCount() != 1 || tab.rootPane != left || tab.activePane != left {
			t.Fatalf("closing SFTP split via header button failed: tabs=%d count=%d active=%v", len(app.workspace.tabs), tab.paneCount(), tab.activePane)
		}
	})

	t.Run("closeViaFileRowContextMenu", func(t *testing.T) {
		app, tab, left, _, view := newTermAndSFTP()
		if err := view.RightClick("demo.txt"); err != nil {
			t.Fatalf("right click SFTP file row: %v", err)
		}
		if err := view.ChooseMenuItem("关闭当前分屏"); err != nil {
			t.Fatalf("choose close active pane in SFTP file menu: %v", err)
		}
		view.Frame()
		if len(app.workspace.tabs) != 1 || tab.paneCount() != 1 || tab.rootPane != left || tab.activePane != left {
			t.Fatalf("closing SFTP split via file context menu failed: tabs=%d count=%d active=%v", len(app.workspace.tabs), tab.paneCount(), tab.activePane)
		}
	})
}

func TestCloseSessionsIdempotentPreservesSavedWorkspace(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	workDir := t.TempDir()
	leaf := newLeafPane(store.Entry{Kind: store.Local, Name: "Dev", Path: workDir}, nil)
	tab := &session{
		kind:        store.Local,
		name:        "Dev",
		launchEntry: store.Entry{Kind: store.Local, Name: "Dev", Path: workDir},
		rootPane:    leaf,
		activePane:  leaf,
	}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab},
		settings: settingsState{
			statePath: statePath,
			prefs:     store.Preferences{RestoreWorkspace: true},
		},
	}

	// Simulate win.OnClosed followed by App.OnQuit calling closeSessions twice.
	app.closeSessions()
	app.closeSessions()

	loaded, _, err := store.LoadAppState(statePath, "")
	if err != nil {
		t.Fatalf("LoadAppState: %v", err)
	}
	if len(loaded.SavedSession) != 1 || loaded.SavedSession[0].Name != "Dev" {
		t.Fatalf("expected SavedSession preserved across repeated closeSessions, got %+v", loaded.SavedSession)
	}
}

func TestTerminalCloseStopsLogging(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "session.log")
	if err := term.StartLogging(logPath); err != nil {
		t.Fatalf("StartLogging: %v", err)
	}
	term.Feed([]byte("hello log"))
	if err := term.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := term.LogPath(); got != "" {
		t.Fatalf("LogPath after Close = %q, want empty", got)
	}
	data, err := os.ReadFile(logPath)
	if err != nil || string(data) != "hello log" {
		t.Fatalf("log file contents = %q, err=%v", data, err)
	}
}
