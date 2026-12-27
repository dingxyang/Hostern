package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

func TestNewTerminalMenuOpensLocalFileManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	folder := filepath.Join(home, "example-folder")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "example.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	terminalTab := &session{name: "Terminal"}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{terminalTab}, active: terminalTab, sidebarHidden: true},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 900, 530)
	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("本地文件管理"); err != nil {
		t.Fatal(err)
	}
	tab := app.workspace.active
	if len(app.workspace.tabs) != 2 || tab == nil || tab.files == nil || !tab.files.localOnly {
		t.Fatal("expected an active local file manager tab")
	}
	if tab.term != nil || tab.files.client != nil || view.HasText("远程") || view.HasText("上传 →") {
		t.Fatal("local file manager showed SSH or transfer controls")
	}
	if err := view.RightClick("example-folder"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("打开目录"); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("example.txt") {
		t.Fatal("the selected folder's contents were not shown")
	}
	view.Key(ui.Super, ui.KeyW)
	if app.workspace.active != terminalTab || tab.files.ctx.Err() != context.Canceled {
		t.Fatal("closing the file manager did not restore the terminal and cancel the file session")
	}
}

func newTestSFTPSession(t *testing.T) (localDir, remoteDir string, f *fileSession) {
	t.Helper()
	localDir, remoteDir = t.TempDir(), t.TempDir()
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	server, err := sftp.NewServer(peer, sftp.WithServerWorkingDirectory(remoteDir))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(func() { _ = server.Close() })
	client, err := sftp.NewClientPipe(conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f = &fileSession{ctx: ctx, cancel: cancel, client: client}
	for pane, location := range map[*filePane]sftpfs.Location{&f.local: {Dir: localDir}, &f.remote: {Dir: remoteDir, Client: client}} {
		dir, items, err := location.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		pane.Show(dir, items)
	}
	return localDir, remoteDir, f
}

func TestSFTPInitialRemoteDirectory(t *testing.T) {
	_, home, f := newTestSFTPSession(t)
	project := filepath.Join(home, "fixture project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	project = filepath.Join(f.remote.Dir, "fixture project")
	for _, tc := range []struct {
		name, requested, want string
		fallback              bool
	}{
		{"current directory", project, project, false},
		{"missing directory", filepath.Join(home, "missing"), f.remote.Dir, true},
		{"no reported directory", "", f.remote.Dir, false},
		{"invalid directory", "/invalid\x00path", f.remote.Dir, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, fallback, err := readInitialRemote(sftpfs.Location{Client: f.client}, tc.requested)
			if err != nil || dir != tc.want || fallback != tc.fallback {
				t.Fatalf("directory = %q, fallback = %v, error = %v", dir, fallback, err)
			}
		})
	}
}

func TestSFTPBrowserMenus(t *testing.T) {
	write := func(dir, name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(dir, name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s contents = %q, error = %v, want %q", name, got, err, want)
		}
	}

	localDir, remoteDir, f := newTestSFTPSession(t)
	write(localDir, "upload.txt", "from local")
	write(remoteDir, "download.txt", "from remote")
	for pane, location := range map[*filePane]sftpfs.Location{&f.local: {Dir: localDir}, &f.remote: {Dir: remoteDir, Client: f.client}} {
		dir, items, err := location.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		pane.Show(dir, items)
	}

	dataDir := t.TempDir()
	settingsPath := filepath.Join(dataDir, "settings.json")
	statePath := filepath.Join(dataDir, "state.json")
	tab := &session{entryID: "server-test", name: "SFTP · Test", kind: store.Host, files: f}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		settings:  settingsState{path: settingsPath, statePath: statePath},
	}
	view := ui.NewTester(app.view, 920, 560)
	left, leftOK := view.Find("upload.txt")
	right, rightOK := view.Find("download.txt")
	if !leftOK || !rightOK || left.X+left.W > right.X {
		t.Fatalf("expected local files left and remote files right: left=%+v right=%+v", left, right)
	}
	choose := func(name, action string) {
		t.Helper()
		if err := view.RightClick(name); err != nil {
			t.Fatal(err)
		}
		if err := view.ChooseMenuItem(action); err != nil {
			t.Fatalf("%s: %v; menu: %v", name, err, view.Menu())
		}
	}
	choose("upload.txt", "上传")
	check(remoteDir, "upload.txt", "from local")
	write(localDir, "upload.txt", "overwrite attempt")
	choose("upload.txt", "上传")
	check(remoteDir, "upload.txt", "from local")
	click(t, view, "自动重命名")
	check(remoteDir, "upload (1).txt", "overwrite attempt")
	choose("upload.txt", "上传")
	click(t, view, "覆盖")
	check(remoteDir, "upload.txt", "overwrite attempt")
	choose("download.txt", "下载")
	check(localDir, "download.txt", "from remote")
	choose("download.txt", "重命名…")
	view.Key(ui.Super, ui.KeyA)
	view.Type("renamed.txt")
	click(t, view, "保存")
	check(localDir, "renamed.txt", "from remote")
	choose("renamed.txt", "复制路径")
	if got, want := view.Clipboard(), filepath.Join(f.local.Dir, "renamed.txt"); got != want {
		t.Fatalf("clipboard = %q, want %q", got, want)
	}
	choose("renamed.txt", "删除…")
	check(localDir, "renamed.txt", "from remote")
	click(t, view, "确认删除")
	if _, err := os.Stat(filepath.Join(localDir, "renamed.txt")); !os.IsNotExist(err) {
		t.Fatalf("deleted file remains: %v", err)
	}
	choose("download.txt", "删除…")
	click(t, view, "确认删除")
	if _, err := os.Lstat(filepath.Join(remoteDir, "download.txt")); !os.IsNotExist(err) {
		t.Fatalf("deleted remote file remains: %v", err)
	}
	choose("upload.txt", "新建文件夹…")
	view.Type("Test folder")
	click(t, view, "创建")
	choose("Test folder", "打开目录")
	if filepath.Base(f.local.Dir) != "Test folder" || !view.HasText("空文件夹") {
		t.Fatalf("opening new folder displayed %q", f.local.Dir)
	}
	write(f.local.Dir, "new local.txt", "created outside the app")
	if err := os.Mkdir(filepath.Join(f.local.Dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	view.RightClickAt(left.X+40, left.Y+100)
	if err := view.ChooseMenuItem("刷新"); err != nil {
		t.Fatal(err)
	}
	if _, ok := view.Find("new local.txt"); !ok {
		t.Fatal("refresh from the empty area did not update the list")
	}
	choose("new local.txt", "收藏此路径")
	click(t, view, "本地 · 收藏路径")
	if err := view.ChooseMenuItem("收藏当前目录"); err != nil {
		t.Fatal(err)
	}
	click(t, view, "远程 · 收藏路径")
	if err := view.ChooseMenuItem("收藏当前目录"); err != nil {
		t.Fatal(err)
	}
	folder := f.local.Dir
	file := filepath.Join(folder, "new local.txt")
	if err := app.flushPersistence(); err != nil {
		t.Fatal(err)
	}
	saved, _, err := store.LoadAppState(statePath, "")
	if err != nil || len(saved.SFTPFavorites[""]) != 2 || len(saved.SFTPFavorites[tab.entryID]) != 1 {
		t.Fatalf("favorites did not persist by pane and connection in state.json: %+v, %v", saved.SFTPFavorites, err)
	}
	// settings.json must not have been written by favorites updates.
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Fatalf("settings.json should remain isolated from favorites persistence: %v", err)
	}
	click(t, view, "上一级")
	click(t, view, "本地 · 收藏路径")
	if err := view.ChooseMenuItem(file); err != nil {
		t.Fatal(err)
	}
	if f.local.Dir != folder || f.local.Selected != "new local.txt" {
		t.Fatalf("favorite did not select its file: %s %s", f.local.Dir, f.local.Selected)
	}
	click(t, view, "本地 · 收藏路径")
	if err := view.ChooseMenuItem("移除收藏", file); err != nil {
		t.Fatal(err)
	}
	click(t, view, "上一级")
	choose("Test folder", "上传")
	check(filepath.Join(remoteDir, "Test folder"), "new local.txt", "created outside the app")
	if info, err := os.Stat(filepath.Join(remoteDir, "Test folder", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty folder was not uploaded: %v", err)
	}
	choose("Test folder", "打开目录")
	choose("Test folder", "删除…")
	click(t, view, "确认删除")
	if _, err := os.Lstat(filepath.Join(remoteDir, "Test folder")); !os.IsNotExist(err) {
		t.Fatalf("deleted remote folder remains: %v", err)
	}
	if len(app.settings.state.SFTPFavorites[""]) != 1 {
		t.Fatal("the chosen favorite was not removed")
	}
}

func TestSFTPDownloadConflictSymmetry(t *testing.T) {
	localDir, remoteDir, f := newTestSFTPSession(t)
	if err := os.WriteFile(filepath.Join(remoteDir, "report.txt"), []byte("remote v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, items, err := (sftpfs.Location{Dir: remoteDir, Client: f.client}).ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	f.remote.Show(dir, items)

	tab := &session{entryID: "server-conflict", name: "SFTP · Conflict", kind: store.Host, files: f}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
	}
	view := ui.NewTester(app.view, 920, 560)

	chooseRemote := func(paneTitle, colTitle, action string) {
		t.Helper()
		remoteHeader, ok := view.Find(paneTitle)
		if !ok {
			t.Fatalf("missing pane %q", paneTitle)
		}
		colRect, ok := view.Find(colTitle)
		if !ok {
			t.Fatalf("missing column %q", colTitle)
		}
		view.RightClickAt(remoteHeader.X+40, colRect.Y+colRect.H+15)
		if err := view.ChooseMenuItem(action); err != nil {
			t.Fatalf("menu %q: %v (items=%v)", action, err, view.Menu())
		}
	}
	checkLocal := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(localDir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}

	// First download succeeds without conflict
	chooseRemote("远程", "大小", "下载")
	checkLocal("report.txt", "remote v1")

	// Update remote file to create conflict
	if err := os.WriteFile(filepath.Join(remoteDir, "report.txt"), []byte("remote v2"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Conflict -> Cancel
	chooseRemote("远程", "大小", "下载")
	if !view.HasText("下载名称冲突") || !view.HasText("本地已存在「report.txt」。") {
		t.Fatalf("missing Chinese download conflict prompt; visible=%v", view.Texts())
	}
	click(t, view, "取消")
	checkLocal("report.txt", "remote v1")

	// Conflict -> Auto Rename
	chooseRemote("远程", "大小", "下载")
	click(t, view, "自动重命名")
	checkLocal("report (1).txt", "remote v2")
	checkLocal("report.txt", "remote v1")

	// Update remote v3 and test English conflict prompt + Overwrite (dst.Client == nil)
	if err := os.WriteFile(filepath.Join(remoteDir, "report.txt"), []byte("remote v3"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.settings.prefs.Language = "en"
	view.Frame()
	chooseRemote("Remote", "Size", "Download")
	if !view.HasText("Download Name Conflict") || !view.HasText("“report.txt” already exists locally.") {
		t.Fatalf("missing English download conflict prompt; visible=%v", view.Texts())
	}
	click(t, view, "Overwrite")
	checkLocal("report.txt", "remote v3")
}

func TestSFTPTransferDoesNotReplaceExistingFile(t *testing.T) {
	source := sftpfs.Location{Dir: t.TempDir()}
	target := sftpfs.Location{Dir: t.TempDir()}
	const name = "conflict.txt"
	if err := os.WriteFile(source.Resolve(name), []byte("new file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target.Resolve(name), []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sftpfs.CopyFile(context.Background(), source, target, name, name, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("copy error = %v, want file exists", err)
	}
	data, err := os.ReadFile(target.Resolve(name))
	if err != nil || string(data) != "existing file" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
	items, err := os.ReadDir(target.Dir)
	if err != nil || len(items) != 1 {
		t.Fatalf("transfer left temporary files: %v, %v", items, err)
	}
}

func TestFilePaneLargeDirectory(t *testing.T) {
	files := fstest.MapFS{}
	for i := range 3000 {
		files[fmt.Sprintf("file-%04d", i)] = &fstest.MapFile{}
	}
	entries, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	items := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, info)
	}
	app := &localTerm{}
	s := &session{files: &fileSession{localOnly: true}}
	pane := &s.files.local
	pane.Show("/test", items)
	view := ui.NewTester(func(c *ui.Context) { app.fileBrowser(c, s) }, 720, 530)
	view.Frame()
	first, last := pane.list.Visible()
	if first != 0 || last < 1 || last > 40 {
		t.Fatalf("visible rows %d..%d of %d", first, last, len(items))
	}
	if _, ok := view.Find("file-2999"); ok {
		t.Fatal("offscreen item rendered")
	}
	before := pane.VisibleItems()
	if &before[0] != &pane.VisibleItems()[0] {
		t.Fatal("unchanged projection rebuilt")
	}
	pane.Filter = "2999"
	view.Frame()
	if _, ok := view.Find("file-2999"); !ok {
		t.Fatal("filtered row not rendered")
	}
}

func TestRemoteHostSplitSFTPMenus(t *testing.T) {
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Feed([]byte("\x1b]7;file://prod/var/www/app\x07"))

	host := store.Entry{ID: "host-1", Kind: store.Host, Name: "Prod", Host: "prod.example.com", User: "deploy"}
	local := store.Entry{ID: "local-1", Kind: store.Local, Name: "LocalTab", Path: t.TempDir()}

	var pending []func()
	app := &localTerm{
		update: func(fn func()) { pending = append(pending, fn) },
	}
	t.Cleanup(app.closeSessions)

	master, releaseMaster, err := app.acquireMaster(host)
	if err != nil {
		t.Fatal(err)
	}
	sshLeaf := newLeafPane(host, term)
	hostTab := &session{
		master:        master,
		releaseMaster: releaseMaster,
		entryID:       host.ID,
		name:          host.Name,
		kind:          store.Host,
		launchEntry:   host,
		term:          term,
		rootPane:      sshLeaf,
		activePane:    sshLeaf,
	}
	localTab := &session{
		entryID:     local.ID,
		name:        local.Name,
		kind:        store.Local,
		launchEntry: local,
	}
	app.workspace = workspaceState{
		tabs:          []*session{hostTab, localTab},
		active:        hostTab,
		sidebarHidden: true,
	}

	view := ui.NewTester(app.view, 960, 560)

	// Local tab menu must not offer SFTP split items.
	if err := view.RightClick("LocalTab"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("向右分屏打开 SFTP"); err == nil {
		t.Fatal("local tab unexpectedly offered SFTP split")
	}

	// SSH terminal right-click menu splits right with SFTP and inherits OSC 7 remote directory.
	if err := view.RightClick("Terminal"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("向右分屏打开 SFTP"); err != nil {
		t.Fatalf("choose split right SFTP: %v (menu=%v)", err, view.Menu())
	}
	if hostTab.paneCount() != 2 || hostTab.rootPane.axis != splitHorizontal {
		t.Fatalf("expected horizontal 2-pane split, got count=%d axis=%v", hostTab.paneCount(), hostTab.rootPane.axis)
	}
	sftpLeaf := hostTab.rootPane.second
	if hostTab.rootPane.first != sshLeaf || sftpLeaf == nil || sftpLeaf.files == nil {
		t.Fatalf("unexpected split children: first=%+v second=%+v", hostTab.rootPane.first, sftpLeaf)
	}
	if hostTab.activePane != sftpLeaf || hostTab.activeTerm() != nil {
		t.Fatal("SFTP split pane should become active with nil activeTerm")
	}
	if sftpLeaf.files.socket != master.socket || master.refs != 2 {
		t.Fatalf("SFTP split did not share SSH master lease: socket=%q want=%q refs=%d", sftpLeaf.files.socket, master.socket, master.refs)
	}
	if sftpLeaf.files.initialRemote != "/var/www/app" {
		t.Fatalf("initialRemote = %q, want /var/www/app", sftpLeaf.files.initialRemote)
	}
	firstFiles := sftpLeaf.files

	// Cmd+W closes only the active SFTP split pane and releases its master lease.
	view.Key(ui.Super, ui.KeyW)
	if hostTab.paneCount() != 1 || hostTab.activePane != sshLeaf || hostTab.activeTerm() != term {
		t.Fatal("Cmd+W did not collapse back to the SSH terminal pane")
	}
	if firstFiles.ctx.Err() != context.Canceled || master.refs != 1 {
		t.Fatalf("closing SFTP pane did not cancel context or release lease: err=%v refs=%d", firstFiles.ctx.Err(), master.refs)
	}

	// Tab header menu in English splits down with SFTP (even when another tab was active).
	app.activate(localTab)
	app.settings.prefs.Language = "en"
	view.Frame()
	if err := view.RightClick("Prod"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("Split Down with SFTP"); err != nil {
		t.Fatalf("choose Split Down with SFTP: %v (menu=%v)", err, view.Menu())
	}
	if app.workspace.active != hostTab || hostTab.paneCount() != 2 || hostTab.rootPane.axis != splitVertical {
		t.Fatalf("expected active vertical 2-pane split on hostTab, got active=%v count=%d axis=%v", app.workspace.active, hostTab.paneCount(), hostTab.rootPane.axis)
	}
	if hostTab.rootPane.second == nil || hostTab.rootPane.second.files == nil || master.refs != 2 {
		t.Fatalf("vertical SFTP split pane not mounted cleanly: refs=%d", master.refs)
	}
}

func TestSplitSFTPResponsiveLayoutAndInteractions(t *testing.T) {
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })

	localDir, remoteDir, f := newTestSFTPSession(t)
	if err := os.WriteFile(filepath.Join(localDir, "local-note.txt"), []byte("hello remote"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, "remote-doc.txt"), []byte("hello preview"), 0o600); err != nil {
		t.Fatal(err)
	}
	for pane, location := range map[*filePane]sftpfs.Location{
		&f.local:  {Dir: localDir},
		&f.remote: {Dir: remoteDir, Client: f.client},
	} {
		dir, items, rerr := location.ReadDir(".")
		if rerr != nil {
			t.Fatal(rerr)
		}
		pane.Show(dir, items)
	}

	host := store.Entry{ID: "host-split", Kind: store.Host, Name: "Staging", Host: "staging.example.com"}
	f.entryID = host.ID
	f.launchEntry = host
	sshLeaf := newLeafPane(host, term)
	sftpLeaf := newFileLeafPane(host, f)
	sftpLeaf.lastBounds = ui.Rect{W: 448, H: 520}
	root := &paneNode{
		id:     "split-right",
		axis:   splitHorizontal,
		size:   412,
		first:  sshLeaf,
		second: sftpLeaf,
	}
	tab := &session{
		entryID:     host.ID,
		name:        host.Name,
		kind:        store.Host,
		launchEntry: host,
		rootPane:    root,
		activePane:  sftpLeaf,
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		settings:  settingsState{statePath: statePath},
	}
	t.Cleanup(app.closeSessions)

	view := ui.NewTester(app.view, 860, 560)
	view.Frame()

	termInfo, ok := view.Access("Terminal")
	if !ok {
		t.Fatal("SSH terminal pane not rendered")
	}
	localRect, localOK := view.Find("local-note.txt")
	remoteRect, remoteOK := view.Find("remote-doc.txt")
	if !localOK || !remoteOK || !(termInfo.Bounds.X < localRect.X && localRect.X < remoteRect.X) {
		t.Fatalf("expected SSH terminal left of Local and Remote SFTP panes: term=%+v local=%+v remote=%+v", termInfo.Bounds, localRect, remoteRect)
	}

	// Narrow dual-pane (~223px per panel) keeps Name + Size and hides Modified + Mode.
	if !view.HasText("大小") || view.HasText("修改时间") || view.HasText("权限") {
		t.Fatalf("expected narrow dual-pane to show Size and hide Modified/Mode; texts=%v", view.Texts())
	}

	// Collapse local pane -> Local and Upload disappear, Remote widens (~448px) so Modified and Mode appear immediately.
	click(t, view, "隐藏本地栏")
	if !f.localCollapsed || slices.Contains(view.Texts(), "本地") || view.HasText("local-note.txt") || view.HasText("上传 →") || !view.HasText("← 下载") {
		t.Fatalf("collapsing local pane did not hide local controls cleanly; texts=%v", view.Texts())
	}
	if !view.HasText("修改时间") || !view.HasText("权限") {
		t.Fatalf("widened remote pane did not restore Modified and Mode columns; texts=%v", view.Texts())
	}

	// Expand local pane back -> dual-pane returns and re-simplifies secondary columns.
	click(t, view, "显示本地栏")
	if f.localCollapsed || !view.HasText("本地") || !view.HasText("上传 →") {
		t.Fatal("expanding local pane did not restore local controls")
	}
	if view.HasText("修改时间") || view.HasText("权限") {
		t.Fatal("re-expanded narrow dual-pane should hide Modified and Mode")
	}

	// Upload, favorites, and read-only preview all work from a split SFTP pane.
	if err := view.RightClick("local-note.txt"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("上传"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(remoteDir, "local-note.txt")); err != nil || string(got) != "hello remote" {
		t.Fatalf("uploaded file = %q, err = %v", got, err)
	}

	click(t, view, "远程 · 收藏路径")
	if err := view.ChooseMenuItem("收藏当前目录"); err != nil {
		t.Fatal(err)
	}
	if len(app.settings.state.SFTPFavorites[host.ID]) != 1 {
		t.Fatalf("split SFTP favorite did not record under host ID: %+v", app.settings.state.SFTPFavorites)
	}

	if err := view.RightClick("remote-doc.txt"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("只读预览"); err != nil {
		t.Fatal(err)
	}
	if len(app.workspace.tabs) != 2 || app.workspace.active.preview == nil {
		t.Fatal("preview tab did not open from split SFTP")
	}
	click(t, view, "返回文件列表")
	if app.workspace.active != tab {
		t.Fatal("Back to Files did not return to the split tab")
	}

	// File action modal inside split SFTP must block shortcuts like Cmd+W.
	if err := view.RightClick("remote-doc.txt"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("新建文件夹…"); err != nil {
		t.Fatal(err)
	}
	view.Key(ui.Super, ui.KeyW)
	if tab.paneCount() != 2 || f.form == nil || !f.form.open {
		t.Fatal("Cmd+W fired while split SFTP modal form was open")
	}
	click(t, view, "取消")

	// Bottom split (splitVertical) gives full width to dual-pane, showing all 4 columns.
	root.axis = splitVertical
	root.size = 240
	view.Frame()
	view.Frame()
	termInfo, _ = view.Access("Terminal")
	remoteRect, _ = view.Find("remote-doc.txt")
	if !(termInfo.Bounds.Y < remoteRect.Y) {
		t.Fatalf("expected SSH terminal above SFTP in bottom split: term=%+v remote=%+v", termInfo.Bounds, remoteRect)
	}
	if !view.HasText("修改时间") || !view.HasText("权限") {
		t.Fatal("full-width bottom split should display all columns")
	}

	// Header close button closes only the SFTP split pane and restores the SSH terminal pane.
	click(t, view, "关闭当前分屏")
	if app.workspace.active != tab || tab.paneCount() != 1 || tab.activePane != sshLeaf || f.ctx.Err() != context.Canceled {
		t.Fatalf("close pane button did not cleanly close SFTP split: panes=%d active=%+v ctxErr=%v", tab.paneCount(), tab.activePane, f.ctx.Err())
	}
}
