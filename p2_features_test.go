package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func TestP2_SFTPBuiltInEditAndExternalEditorLiveSync(t *testing.T) {
	_, remoteDir, f := newTestSFTPSession(t)
	confPath := filepath.Join(remoteDir, "app.yaml")
	if err := os.WriteFile(confPath, []byte("port: 8080\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	rDir, rItems, err := (sftpfs.Location{Client: f.client, Dir: remoteDir}).ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	f.remote.Show(rDir, rItems)

	var externalPath string
	source := &session{name: "SFTP · LiveEdit", files: f}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{source}, active: source, sidebarHidden: true},
		openExternalEditor: func(localPath string) error {
			externalPath = localPath
			return nil
		},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 960, 580)

	// 1. Open directly in built-in Edit mode from context menu and save with Cmd+S.
	if err := view.RightClick("app.yaml"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("编辑文件"); err != nil {
		t.Fatal(err)
	}
	previewTab := app.workspace.active
	if previewTab == nil || previewTab.preview == nil || !previewTab.preview.editing {
		t.Fatal("expected preview tab to open directly in edit mode")
	}
	view.Key(ui.Super, ui.KeyA)
	view.Type("port: 9090\nenv: prod\n")
	if !view.HasText("● 未保存") {
		t.Fatal("expected unsaved indicator after modifying draft")
	}
	view.Key(ui.Super, ui.KeyS)
	if !view.HasText("已保存") {
		t.Fatalf("Cmd+S did not save remote file; texts=%v", view.Texts())
	}
	gotData, err := os.ReadFile(confPath)
	if err != nil || string(gotData) != "port: 9090\nenv: prod\n" {
		t.Fatalf("remote file after built-in save = %q (%v)", gotData, err)
	}
	if st, err := os.Stat(confPath); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("remote file perm = %o, want 0640", st.Mode().Perm())
	}

	// 2. External editor live-edit auto-upload & cleanup on close.
	click(t, view, "返回文件列表")
	var mu sync.Mutex
	var updates []func()
	app.update = func(fn func()) {
		mu.Lock()
		updates = append(updates, fn)
		mu.Unlock()
	}
	// Trigger openRemoteFileInLocalEditor synchronously for initial setup, then let watcher run.
	app.update = nil
	if err := view.RightClick("app.yaml"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("用本地编辑器打开"); err != nil {
		t.Fatal(err)
	}
	if externalPath == "" {
		t.Fatal("external editor hook was not invoked")
	}
	tmpDir := filepath.Dir(externalPath)
	// Modify the local temp file to simulate saving in VS Code / Zed.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(externalPath, []byte("port: 7070\nlive: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(externalPath, now, now)

	deadline := time.Now().Add(3 * time.Second)
	synced := false
	for time.Now().Before(deadline) {
		data, rerr := os.ReadFile(confPath)
		if rerr == nil && string(data) == "port: 7070\nlive: true\n" {
			synced = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !synced {
		got, _ := os.ReadFile(confPath)
		t.Fatalf("live-edit watcher did not auto-upload changes; remote=%q", got)
	}

	// Closing fileSession removes temporary live-edit directory.
	f.close()
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("live-edit temp dir %q was not cleaned up on close", tmpDir)
	}
}

func TestP2_VisualTunnelBuilderAndLiveControlMasterTunnels(t *testing.T) {
	host := store.Entry{
		ID:           "bastion",
		Kind:         store.Host,
		Name:         "Bastion",
		Host:         "bastion.example.com",
		PortForwards: "-L 8080:127.0.0.1:80",
	}
	var calls []string
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json"), host),
		workspace: workspaceState{sidebar: 270},
		sshControlForward: func(_ context.Context, _, action, flag, value, targetHost string) error {
			calls = append(calls, action+":"+flag+":"+value+":"+targetHost)
			return nil
		},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 1080, 680)

	// 1. Visual Tunnel Builder inside connection editor.
	app.editEntry("bastion")
	view.Frame()
	click(t, view, "隧道配置")
	if !view.HasText("可视化添加端口转发") || !view.HasText("本机 8080 → 远端 127.0.0.1:80") {
		t.Fatalf("existing tunnel rule not rendered visually; texts=%v", view.Texts())
	}
	click(t, view, "复制地址")
	if got := view.Clipboard(); got != "http://127.0.0.1:8080" {
		t.Fatalf("copied URL = %q, want http://127.0.0.1:8080", got)
	}
	click(t, view, "动态 SOCKS (-D)")
	tabTo(t, view, "本机端口 / 地址")
	view.Type("1080")
	click(t, view, "＋ 添加规则")
	if !strings.Contains(app.modals.editor.entry.PortForwards, "-D 1080") {
		t.Fatalf("visual builder did not append SOCKS rule: %q", app.modals.editor.entry.PortForwards)
	}
	click(t, view, "保存")

	// 2. Live SSH ControlMaster dynamic tunnel toggle.
	updatedHost := app.tree.byID("bastion")
	master, release, err := app.acquireMaster(updatedHost)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	tab := &session{
		master:        master,
		releaseMaster: func() {},
		entryID:       updatedHost.ID,
		name:          updatedHost.Name,
		kind:          store.Host,
		launchEntry:   updatedHost,
	}
	app.workspace.tabs = []*session{tab}
	app.activate(tab)
	app.openTunnelManager(tab)
	view.Frame()

	if !view.HasText("管理 SSH 动态隧道") {
		t.Fatal("tunnel manager modal did not open")
	}
	// Add a new live forward (-L 9090:127.0.0.1:9000) without reconnecting!
	click(t, view, "本地端口 (如 8080)")
	view.Type("9090")
	click(t, view, "目标主机:端口 (如 127.0.0.1:80)")
	view.Type("127.0.0.1:9000")
	click(t, view, "立即开启")
	if !slices.Contains(calls, "forward:-L:9090:127.0.0.1:9000:bastion.example.com") {
		t.Fatalf("expected live forward call, got %v", calls)
	}

	// Stop the first tunnel (-L 8080:127.0.0.1:80), then re-enable it.
	click(t, view, "停止")
	if !slices.Contains(calls, "cancel:-L:8080:127.0.0.1:80:bastion.example.com") {
		t.Fatalf("expected live cancel call, got %v", calls)
	}
	click(t, view, "恢复开启")
	if len(calls) != 3 || calls[2] != "forward:-L:8080:127.0.0.1:80:bastion.example.com" {
		t.Fatalf("expected re-enable forward call, got %v", calls)
	}
}

func readPipeBytes(r io.Reader, wait time.Duration) string {
	ch := make(chan string, 1)
	go func() {
		buf := make([]byte, 512)
		n, _ := r.Read(buf)
		ch <- string(buf[:n])
	}()
	select {
	case s := <-ch:
		return s
	case <-time.After(wait):
		return ""
	}
}

func TestP2_ParameterizedQuickCommands(t *testing.T) {
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })

	leaf := newLeafPane(store.Entry{Kind: store.Local, Name: "Shell"}, term)
	tab := &session{name: "Shell", rootPane: leaf, activePane: leaf, term: term}
	cmd := store.QuickCommand{
		Name:        "View Container Logs",
		Command:     "docker logs --tail={{lines=100}} {{service}}",
		AutoExecute: true,
	}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		settings:  settingsState{prefs: store.Preferences{QuickCommands: []store.QuickCommand{cmd}}},
	}
	view := ui.NewTester(app.view, 860, 540)

	app.runQuickCommand(tab, cmd)
	view.Frame()
	if app.modals.quickCommandVars == nil || !app.modals.quickCommandVars.open {
		t.Fatal("parameterized quick command did not open variable prompt modal")
	}
	if !view.HasText("docker logs --tail=100 ") {
		t.Fatalf("default parameter value not reflected in live preview; texts=%v", view.Texts())
	}
	// Tab to second input ('service') and fill 'api-server', then submit!
	tabTo(t, view, "service")
	view.Type("api-server")
	if !view.HasText("docker logs --tail=100 api-server") {
		t.Fatalf("updated parameter not reflected in live preview; texts=%v", view.Texts())
	}

	var received strings.Builder
	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		buf := make([]byte, 256)
		for !strings.Contains(received.String(), "\r") {
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			n, rerr := peer.Read(buf)
			if n > 0 {
				received.Write(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	click(t, view, "立即执行")
	<-doneRead
	if got := received.String(); got != "docker logs --tail=100 api-server\r" {
		t.Fatalf("terminal received %q, want %q", got, "docker logs --tail=100 api-server\r")
	}
}

func TestP2_MultiTerminalBroadcastAndSessionLogging(t *testing.T) {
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

	left := newLeafPane(store.Entry{Kind: store.Local, Name: "Node1"}, term1)
	right := newLeafPane(store.Entry{Kind: store.Local, Name: "Node2"}, term2)
	tab := &session{
		name:       "Cluster",
		rootPane:   &paneNode{id: "b-split", axis: splitHorizontal, size: 380, first: left, second: right},
		activePane: left,
		term:       term1,
	}
	logFile := filepath.Join(t.TempDir(), "session-audit.log")
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		pickSessionLogPath: func(_ string) (string, error) {
			return logFile, nil
		},
	}
	view := ui.NewTester(app.view, 860, 540)
	view.Frame()

	// 1. Enable broadcast across panes via Cmd+Shift+I.
	view.Key(ui.Super|ui.Shift, ui.KeyI)
	if app.activeBroadcastCount() != 2 || !view.HasText("正在向 2 个终端同步广播输入") {
		t.Fatalf("Cmd+Shift+I did not start 2-pane broadcast; texts=%v", view.Texts())
	}

	// Execute a quick command and verify BOTH peer1 and peer2 receive it!
	var out1, out2 string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); out1 = readPipeBytes(peer1, time.Second) }()
	go func() { defer wg.Done(); out2 = readPipeBytes(peer2, time.Second) }()

	app.executeResolvedQuickCommand(tab, "uptime", false)
	wg.Wait()
	if out1 != "uptime" || out2 != "uptime" {
		t.Fatalf("broadcast mismatch: peer1=%q peer2=%q, want both 'uptime'", out1, out2)
	}

	// Stop broadcast via banner button.
	click(t, view, "退出广播")
	if app.activeBroadcastCount() != 0 || view.HasText("正在向 2 个终端同步广播输入") {
		t.Fatal("Stop Broadcast did not exit broadcast mode")
	}

	// 2. Session Output Logging.
	app.toggleSessionLogging(tab, left)
	if term1.LogPath() != logFile {
		t.Fatalf("LogPath() = %q, want %q", term1.LogPath(), logFile)
	}
	term1.Feed([]byte("deploy completed ok\r\n"))
	app.toggleSessionLogging(tab, left)
	if term1.LogPath() != "" {
		t.Fatal("second toggleSessionLogging did not stop logging")
	}
	recorded, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(recorded), "deploy completed ok") {
		t.Fatalf("recorded log = %q, err = %v", recorded, err)
	}
}

func TestP2_BlockedAgentToolbarPillAndGeneralWorkspaceRestore(t *testing.T) {
	// 1. Blocked Agent toolbar pill jumps directly to background blocked tab.
	fgLeaf := newLeafPane(store.Entry{Kind: store.Local, Name: "Main"}, nil)
	fgTab := &session{name: "Main", rootPane: fgLeaf, activePane: fgLeaf}

	bgLeaf := newLeafPane(store.Entry{Kind: store.Local, Name: "Claude Code"}, nil)
	bgLeaf.herdrAddress = "hc-agent-1"
	bgTab := &session{name: "Claude Code", rootPane: bgLeaf, activePane: bgLeaf}

	app := &localTerm{
		workspace: workspaceState{
			tabs:          []*session{fgTab, bgTab},
			active:        fgTab,
			sidebarHidden: true,
		},
		herdr: herdrState{
			connected: true,
			statuses: map[string]*herdr.Status{
				"hc-agent-1": {State: "blocked", Msg: "Approve bash command?"},
			},
		},
	}
	view := ui.NewTester(app.view, 900, 540)
	if !view.HasText("⚠ Claude Code 等待确认 →") {
		t.Fatalf("expected blocked agent pill in toolbar; texts=%v", view.Texts())
	}
	click(t, view, "⚠ Claude Code 等待确认 →")
	if app.workspace.active != bgTab {
		t.Fatal("clicking blocked agent pill did not activate the blocked Agent tab")
	}

	// 2. General Workspace Snapshot & Restore across restart.
	dirA := t.TempDir()
	dirB := t.TempDir()
	statePath := filepath.Join(t.TempDir(), "state.json")
	connPath := filepath.Join(t.TempDir(), "connections.json")
	hostEntry := store.Entry{ID: "ssh-prod", Kind: store.Host, Name: "Prod", Host: "prod.example.com"}

	p1 := newLeafPane(store.Entry{Kind: store.Local, Name: "RepoA", Path: dirA}, nil)
	p2 := newLeafPane(store.Entry{Kind: store.Local, Name: "RepoB", Path: dirB}, nil)
	splitTab := &session{
		name:        "Custom Split",
		manualTitle: true,
		pinned:      true,
		tabColor:    ui.Hex("#588BD4"),
		rootPane:    &paneNode{id: "sp", axis: splitHorizontal, size: 320, first: p1, second: p2},
		activePane:  p1,
	}
	sshLeaf := newLeafPane(hostEntry, nil)
	sshTab := &session{
		entryID:     hostEntry.ID,
		name:        hostEntry.Name,
		kind:        store.Host,
		launchEntry: hostEntry,
		rootPane:    sshLeaf,
		activePane:  sshLeaf,
	}

	srcApp := &localTerm{
		tree:      newTestTreeState(t, connPath, hostEntry),
		workspace: workspaceState{tabs: []*session{splitTab, sshTab}, active: sshTab},
		settings: settingsState{
			statePath: statePath,
			prefs:     store.Preferences{RestoreWorkspace: true},
		},
	}
	srcApp.closeSessions()

	loadedState, _, err := store.LoadAppState(statePath, "")
	if err != nil || len(loadedState.SavedSession) != 2 {
		t.Fatalf("saved workspace tabs = %+v, err = %v", loadedState.SavedSession, err)
	}

	// Simulate fresh app launch with RestoreWorkspace: true (async update queue so no real SSH/PTY needed).
	var pending []func()
	dstApp := &localTerm{
		tree: newTestTreeState(t, connPath, hostEntry),
		workspace: workspaceState{
			sidebar:     270,
			openOnStart: true,
		},
		settings: settingsState{
			statePath: statePath,
			prefs:     store.Preferences{RestoreWorkspace: true},
			state:     loadedState,
		},
		update: func(fn func()) { pending = append(pending, fn) },
	}
	t.Cleanup(dstApp.closeSessions)
	dstView := ui.NewTester(dstApp.view, 900, 560)
	dstView.Frame()

	if len(dstApp.workspace.tabs) != 2 {
		t.Fatalf("restored tabs = %d, want 2", len(dstApp.workspace.tabs))
	}
	restoredSplit := dstApp.workspace.tabs[0]
	restoredSSH := dstApp.workspace.tabs[1]
	if restoredSplit.name != "Custom Split" || !restoredSplit.pinned || !restoredSplit.manualTitle ||
		restoredSplit.tabColor != ui.Hex("#588BD4") || restoredSplit.paneCount() != 2 {
		t.Fatalf("restored split tab metadata mismatch: %+v (panes=%d)", restoredSplit, restoredSplit.paneCount())
	}
	if restoredSSH.entryID != "ssh-prod" || dstApp.workspace.active != restoredSSH {
		t.Fatalf("restored active SSH tab mismatch: active=%+v ssh=%+v", dstApp.workspace.active, restoredSSH)
	}
}
