package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func click(t *testing.T, view *ui.Tester, label string) {
	t.Helper()
	if err := view.Click(label); err != nil {
		t.Fatalf("%v (visible: %v)", err, view.Texts())
	}
}

func tabTo(t *testing.T, view *ui.Tester, label string) {
	t.Helper()
	for range 15 {
		if view.Focused(label) {
			return
		}
		view.Key(0, ui.KeyTab)
	}
	t.Fatalf("could not focus %q using Tab", label)
}

func newTestTreeState(t *testing.T, storePath string, entries ...store.Entry) treeState {
	t.Helper()
	tr, err := store.NewTree(entries)
	if err != nil {
		t.Fatal(err)
	}
	return treeState{
		storePath: storePath,
		tree:      tr,
		expanded:  make(map[string]*bool),
	}
}

func TestConnectionTreeDrag(t *testing.T) {
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json"),
			store.Entry{ID: "outer", Kind: store.Category, Name: "Outer group"},
			store.Entry{ID: "inner", Parent: "outer", Kind: store.Category, Name: "Inner group"},
			store.Entry{ID: "first", Kind: store.Host, Name: "First host", Host: "first"},
			store.Entry{ID: "second", Kind: store.Host, Name: "Second host", Host: "second"},
		),
		workspace: workspaceState{sidebar: 270},
	}
	view := ui.NewTester(app.view, 720, 530)
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := view.Find(label)
		if !ok {
			t.Fatalf("missing %q in %v", label, view.Texts())
		}
		return r
	}
	drag := func(label string, x, y float32, cancel bool) {
		from := find(label)
		view.Press(from.X+from.W/2, from.Y+from.H/2)
		view.Move(x, y)
		if cancel {
			view.Key(0, ui.KeyEscape)
		}
		view.Release(x, y)
	}
	first, second := find("First host"), find("Second host")
	drag("Second host", first.X+8, first.Y+1, true)
	if find("First host").Y != first.Y || find("Second host").Y != second.Y {
		t.Fatal("canceling a drag changed the visible order")
	}
	drag("Second host", first.X+8, first.Y+1, false)
	if find("Second host").Y >= find("First host").Y {
		t.Fatal("dragging above a sibling did not reorder the tree")
	}

	inner := find("Inner group")
	drag("Outer group", inner.X+8, inner.Y+inner.H/2, false)
	if app.tree.byID("outer").Parent != "" {
		t.Fatal("a group moved into its own descendant")
	}
	drag("Second host", inner.X+8, inner.Y+inner.H/2, false)
	if app.tree.byID("second").Parent != "inner" {
		t.Fatal("dropping onto a group did not move the host into it")
	}

	settings := find("设置")
	if settings.X > 70 || settings.Y < 480 {
		t.Fatalf("settings button is outside the bottom left: %v", settings)
	}
	drag("Second host", 100, settings.Y-30, false)
	if err := app.flushPersistence(); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadEntries(app.tree.storePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved, app.tree.entries()) || saved[len(saved)-1].ID != "second" || saved[len(saved)-1].Parent != "" {
		t.Fatalf("expected the host at the end of the root: %+v", saved)
	}
	if len(app.workspace.tabs) != 0 {
		t.Fatal("repeated drag attempts opened a terminal")
	}

	outer := find("Outer group")
	x, y := outer.X+outer.W/2, outer.Y+outer.H/2
	view.Press(x, y)
	view.Release(x, y)
	view.Press(x, y)
	if !*app.expansion("outer") {
		t.Fatal("the second press collapsed the group before release")
	}
	view.Release(x, y)
	if *app.expansion("outer") {
		t.Fatal("a completed double-click did not collapse the group")
	}
}

func TestConnectionSidebarUnifiedTreeAndFilters(t *testing.T) {
	dir := t.TempDir()
	app := &localTerm{
		tree: newTestTreeState(t, "",
			store.Entry{ID: "remote", Kind: store.Host, Name: "Fixture server", Host: "server.example"},
			store.Entry{ID: "local", Kind: store.Local, Name: "Fixture folder", Path: dir},
			store.Entry{ID: "group", Kind: store.Category, Name: "Fixture group"},
			store.Entry{ID: "nested-remote", Parent: "group", Kind: store.Host, Name: "Nested server", Host: "nested.example"},
			store.Entry{ID: "nested-local", Parent: "group", Kind: store.Local, Name: "Nested folder", Path: dir},
			store.Entry{ID: "empty", Kind: store.Category, Name: "Fixture empty group"},
		),
		settings:  settingsState{state: store.AppState{RecentConnections: []string{"deleted", "remote", "group", "local"}}},
		workspace: workspaceState{sidebar: 270},
	}
	*app.expansion("group") = true
	view := ui.NewTester(app.view, 900, 640)
	checkOrder := func(labels ...string) {
		t.Helper()
		y := float32(-1)
		for _, label := range labels {
			rect, ok := view.Find(label)
			if !ok || rect.Y <= y {
				t.Fatalf("missing or out-of-order sidebar item %q (y=%v <= prev=%v; texts=%v)", label, rect.Y, y, view.Texts())
			}
			y = rect.Y
		}
	}
	// Unified tree keeps mixed group as a single node instead of duplicating it across sections
	// (each tree row emits 2 entries in Texts(): its accessible Label and its visible Text child).
	texts := view.Texts()
	groupCount := 0
	for _, txt := range texts {
		if txt == "Fixture group" {
			groupCount++
		}
	}
	if groupCount != 2 {
		t.Fatalf("expected mixed group rendered once (label+text=2) in unified tree, got %d in %v", groupCount, texts)
	}
	recentIdx := slices.Index(texts, "最近")
	treeIdx := slices.Index(texts, "连接")
	if recentIdx < 0 || treeIdx <= recentIdx {
		t.Fatalf("expected Recent above Connections section, got %v", texts)
	}
	recentTexts := texts[recentIdx+1 : treeIdx]
	remote := slices.Index(recentTexts, "Fixture server")
	local := slices.Index(recentTexts, "Fixture folder")
	if remote < 0 || local <= remote || slices.Contains(recentTexts, "Fixture group") {
		t.Fatalf("expected Recent section in most-recent-first order without categories, got %q", recentTexts)
	}

	// Collapsing Recent hides only recent rows.
	click(t, view, "最近")
	checkOrder("连接", "Fixture server", "Fixture folder", "Fixture group", "Nested server", "Nested folder", "Fixture empty group")
	view.Key(0, ui.KeySpace)

	// Filter pills: Remote vs Local vs All.
	click(t, view, "远程")
	if view.HasText("Fixture folder") || view.HasText("Nested folder") || view.HasText("Fixture empty group") || view.HasText("最近") {
		t.Fatalf("Remote filter should hide local entries, empty groups, and Recent; got %v", view.Texts())
	}
	checkOrder("Fixture server", "Fixture group", "Nested server")

	click(t, view, "本地")
	if view.HasText("Fixture server") || view.HasText("Nested server") || view.HasText("Fixture empty group") {
		t.Fatalf("Local filter should hide remote entries and empty groups; got %v", view.Texts())
	}
	checkOrder("Fixture folder", "Fixture group", "Nested folder")

	click(t, view, "全部")
	if !view.HasText("Fixture empty group") || !view.HasText("最近") {
		t.Fatal("All filter should restore full unified tree and Recent section")
	}

	// Collapsing Connections hides tree items; search overrides collapse and restores on clear.
	click(t, view, "连接")
	if view.HasText("Nested server") || view.HasText("Nested folder") {
		t.Fatal("collapsing Connections should hide tree rows")
	}

	click(t, view, "搜索连接")
	view.Type("Nested server")
	checkOrder("Fixture group", "Nested server")
	for _, label := range []string{"Nested folder", "最近"} {
		if _, ok := view.Find(label); ok {
			t.Fatalf("search kept unrelated sidebar item %q", label)
		}
	}
	click(t, view, "清除搜索")
	if view.HasText("Nested server") || view.HasText("Nested folder") {
		t.Fatal("clearing search should restore the collapsed Connections state")
	}
}

func TestRecentConnectionRequiresDoubleClick(t *testing.T) {
	app := &localTerm{
		update: func(func()) {},
		tree: newTestTreeState(t, "",
			store.Entry{ID: "remote", Kind: store.Host, Name: "Recent server", Host: "server.example"},
		),
		settings:  settingsState{state: store.AppState{RecentConnections: []string{"remote"}}},
		workspace: workspaceState{sidebar: 270},
	}
	app.tree.treeCollapsed = true // hide unified tree section so only the Recent row is shown
	view := ui.NewTester(app.view, 900, 640)

	rect, ok := view.Find("Recent server")
	if !ok {
		t.Fatal("recent connection row was not rendered")
	}
	x, y := rect.X+rect.W/2, rect.Y+rect.H/2

	// Single click selects the entry without launching a session.
	view.Press(x, y)
	view.Release(x, y)
	if len(app.workspace.tabs) != 0 {
		t.Fatalf("single click on recent entry opened %d tabs, want 0", len(app.workspace.tabs))
	}
	if app.tree.selected != "remote" {
		t.Fatalf("single click on recent entry selected %q, want %q", app.tree.selected, "remote")
	}

	// Completing the double-click launches the session on release.
	view.Press(x, y)
	if len(app.workspace.tabs) != 0 {
		t.Fatalf("second press before release opened %d tabs, want 0", len(app.workspace.tabs))
	}
	view.Release(x, y)
	if len(app.workspace.tabs) != 1 || app.workspace.tabs[0].entryID != "remote" {
		t.Fatalf("double click on recent entry opened %d tabs, want 1 for %q", len(app.workspace.tabs), "remote")
	}
}

func TestConnectionTreeUI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"work key": "-----BEGIN OPENSSH PRIVATE KEY-----\n",
		"legacy":   "-----BEGIN ENCRYPTED PRIVATE KEY-----\r\n",
		"work.pub": "ssh-ed25519 example\n",
		"config":   "Host dev\n",
	} {
		if err := os.WriteFile(filepath.Join(sshDir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if names := sysenv.SSHIdentityNames(); !slices.Equal(names, []string{"legacy", "work key"}) {
		t.Fatalf("detected SSH identities = %q", names)
	}
	path := filepath.Join(t.TempDir(), "connections.json")
	app := &localTerm{
		tree:      newTestTreeState(t, path),
		workspace: workspaceState{sidebar: 270},
	}
	view := ui.NewTester(app.view, 1080, 650)

	click(t, view, "＋ 新建")
	view.Type("运维")
	click(t, view, "保存")
	entries := app.tree.entries()
	if len(entries) != 1 || entries[0].Name != "运维" {
		t.Fatalf("category was not added: %+v", entries)
	}
	group := entries[0]
	click(t, view, "＋ 新建")
	click(t, view, "远程主机")
	view.Type("测试机")
	view.Key(0, ui.KeyTab)
	view.Type("dev")
	click(t, view, "从 ~/.ssh 选择")
	if err := view.ChooseMenuItem("work key"); err != nil {
		t.Fatal(err)
	}
	click(t, view, "启动命令")
	tabTo(t, view, "启动命令（可选）")
	view.Type("pwd")
	view.Key(0, ui.KeyEnter)
	view.Type("tmux attach")
	click(t, view, "保存")
	entries = app.tree.entries()
	if len(entries) != 2 || entries[1].Parent != group.ID || entries[1].Host != "dev" {
		t.Fatalf("host was not added under category: %+v, form = %+v, visible = %v", entries, app.modals.editor, view.Texts())
	}
	click(t, view, "更多操作")
	if err := view.ChooseMenuItem("编辑"); err != nil {
		t.Fatal(err)
	}
	view.Key(ui.Super, ui.KeyA)
	view.Type("内网主机")
	click(t, view, "保存")
	saved, err := store.LoadEntries(path)
	if err != nil || len(saved) != 2 || saved[1].Name != "内网主机" || saved[1].StartupCommand != "pwd\ntmux attach" || saved[1].IdentityFile != "~/.ssh/work key" || saved[1].Parent != group.ID {
		t.Fatalf("edited tree did not persist: %+v, %v", saved, err)
	}
	click(t, view, "＋ 新建")
	view.Type("子分组")
	click(t, view, "保存")
	entries = app.tree.entries()
	if len(entries) != 3 || entries[2].Kind != store.Category || entries[2].Parent != group.ID {
		t.Fatalf("nested category was not saved: %+v", entries)
	}
	click(t, view, "＋ 新建")
	click(t, view, "本地工作目录")
	view.Type("本机目录")
	view.Key(0, ui.KeyTab)
	workdir := t.TempDir()
	view.Type(workdir)
	click(t, view, "启动命令")
	tabTo(t, view, "启动命令（可选）")
	view.Type("pwd")
	view.Key(0, ui.KeyEnter)
	view.Type("ls")
	click(t, view, "网络代理")
	tabTo(t, view, "代理地址（可选）")
	view.Type("http://127.0.0.1:7890")
	view.Key(0, ui.KeyTab)
	view.Type("localhost,127.0.0.1")
	click(t, view, "放在根层")
	click(t, view, "保存")
	entries = app.tree.entries()
	if len(entries) != 4 || entries[3].Parent != "" || entries[3].Path != workdir || entries[3].StartupCommand != "pwd\nls" ||
		entries[3].ProxyURL != "http://127.0.0.1:7890" || entries[3].NoProxy != "localhost,127.0.0.1" {
		t.Fatalf("root work directory was not saved: %+v, form = %+v", entries, app.modals.editor)
	}
	deleteGroup := func() {
		t.Helper()
		if err := view.RightClick("运维"); err != nil {
			t.Fatal(err)
		}
		if err := view.ChooseMenuItem("删除"); err != nil {
			t.Fatal(err)
		}
	}
	deleteGroup()
	if !app.modals.confirm || len(app.tree.entries()) != 4 {
		t.Fatal("nonempty category should require confirmation")
	}
	if !slices.Contains(view.Texts(), "删除「运维」及其包含的所有条目？") {
		t.Fatalf("missing subtree deletion warning: %v", view.Texts())
	}
	click(t, view, "取消")
	deleteGroup()
	view.Key(0, ui.KeyTab)
	view.Key(0, ui.KeyEnter)
	saved, err = store.LoadEntries(path)
	if err != nil || len(saved) != 1 || saved[0].Kind != store.Local {
		t.Fatalf("deleting a category should only remove its own subtree: %+v, %v", saved, err)
	}
}

func TestConnectionTreeConfirmsLeafDeletion(t *testing.T) {
	for _, entry := range []store.Entry{
		{ID: "host", Kind: store.Host, Name: "测试主机", Host: "dev"},
		{ID: "local", Kind: store.Local, Name: "测试目录", Path: t.TempDir()},
		{ID: "group", Kind: store.Category, Name: "空分组"},
	} {
		t.Run(string(entry.Kind), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "connections.json")
			if err := store.SaveEntries(path, []store.Entry{entry}); err != nil {
				t.Fatal(err)
			}
			app := &localTerm{
				tree:      newTestTreeState(t, path, entry),
				workspace: workspaceState{sidebar: 270},
			}
			view := ui.NewTester(app.view, 1080, 650)
			requestDelete := func() {
				t.Helper()
				if err := view.RightClick(entry.Name); err != nil {
					t.Fatal(err)
				}
				if err := view.ChooseMenuItem("删除"); err != nil {
					t.Fatal(err)
				}
			}
			checkEntries := func(want int) {
				t.Helper()
				saved, err := store.LoadEntries(path)
				if err != nil || len(saved) != want || len(app.tree.entries()) != want {
					t.Fatalf("want %d entries, saved = %+v, in memory = %+v, error = %v", want, saved, app.tree.entries(), err)
				}
			}

			requestDelete()
			checkEntries(1)
			if !slices.Contains(view.Texts(), "删除「"+entry.Name+"」？") || !view.Focused("取消") {
				t.Fatalf("expected a named confirmation with Cancel focused: %v", view.Texts())
			}
			click(t, view, "取消")
			checkEntries(1)

			requestDelete()
			click(t, view, "确认删除")
			checkEntries(0)
		})
	}
}

func TestSSHCommand(t *testing.T) {
	remote, err := (store.Entry{Kind: store.Host, Name: "测试机", Host: "[::1]", User: "ops", Port: "02222"}).Validated()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{sshconfig.SSHBinary(), "-tt", "-l", "ops", "-p", "2222", "--", "::1"}
	if got := remote.SSHCommand(); !slices.Equal(got, want) {
		t.Fatalf("SSH argv = %q, want %q", got, want)
	}
	remote.StartupCommand = `printf '%s\n' "$HOME"
exit 7`
	if got := remote.SSHCommand(); !slices.Equal(got, append(want, remote.StartupCommand)) {
		t.Fatalf("SSH argv did not preserve the remote shell command: %q", got)
	}
	remote.IdentityFile = "~/.ssh/work key"
	want = []string{sshconfig.SSHBinary(), "-tt", "-l", "ops", "-p", "2222", "-i", remote.IdentityFile, "--", "::1", remote.StartupCommand}
	if got := remote.SSHCommand(); !slices.Equal(got, want) {
		t.Fatalf("SSH argv with an identity = %q, want %q", got, want)
	}
	invalid := remote
	invalid.StartupCommand = "pwd\x00"
	if _, err := invalid.Validated(); err == nil {
		t.Fatal("accepted a startup command containing NUL")
	}
	for _, dest := range []string{"-F", "dev example.org", "user@dev", "dev\nother"} {
		remote.Host = dest
		if _, err := remote.Validated(); err == nil {
			t.Errorf("accepted invalid destination %q", dest)
		}
	}
}

func TestSSHReconnectWithEnter(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local Ghostty dynamic library to run the PTY test")
	}
	if _, err := os.Stat("/usr/bin/ssh"); err != nil {
		t.Skip("requires OpenSSH")
	}
	app := &localTerm{workspace: workspaceState{sidebarHidden: true}}
	t.Cleanup(app.closeSessions)
	app.launch(store.Entry{
		Kind: store.Host, Name: "测试机", Host: "fixture.invalid",
		ExtraSSHArgs: "-F /dev/null -o ProxyCommand=false",
	})
	view := ui.NewTester(app.view, 800, 530)
	tab := app.workspace.active
	pane := tab.activePaneNode()
	waitForEnd := func(term *terminal.Terminal) {
		t.Helper()
		select {
		case <-term.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("SSH did not exit")
		}
		view.Frame()
		if !view.HasText("SSH 会话已结束 · 按 Enter 重连") {
			t.Fatalf("missing reconnect prompt: %v", view.Texts())
		}
	}
	old := pane.term
	waitForEnd(old)
	view.Key(ui.Shift, ui.KeyEnter)
	if pane.term != old {
		t.Fatal("Shift+Enter reconnected the pane")
	}
	view.Key(0, ui.KeyEnter)
	if app.workspace.active != tab || tab.activePaneNode() != pane || pane.term == old || tab.term != pane.term {
		t.Fatal("Enter did not replace the SSH terminal in the same pane")
	}
	next := pane.term
	waitForEnd(next)
	click(t, view, "重新连接")
	if pane.term == next {
		t.Fatal("Reconnect button did not retry the SSH session")
	}
}

func TestSFTPCommand(t *testing.T) {
	remote, err := (store.Entry{
		Kind: store.Host, Name: "SFTP test", Host: "[fe80::1%en0]", User: "ops@example", Port: "02222",
		IdentityFile: "~/keys/test key", StartupCommand: "exit 7",
	}).Validated()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-l", "ops@example", "-p", "2222", "-i", "~/keys/test key", "--", "fe80::1%en0"}
	if got := remote.SFTPMasterCommand("/tmp/control"); !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("SFTP master argv = %q, want connection arguments %q", got, want)
	}
}

func TestLocalStartupCommand(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local Ghostty dynamic library to run the PTY test")
	}
	t.Setenv("SHELL", "/bin/sh")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALTERM_STARTUP_EXPECTED_DIR", dir)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9999")
	app := &localTerm{}
	term, _, err := app.newTerminalFor(store.Entry{
		Kind: store.Local, Name: "Startup test", Path: dir,
		ProxyURL: "socks5h://127.0.0.1:7890", NoProxy: "localhost,.example.test",
		StartupCommand: `set -e
test "$(pwd -P)" = "$LOCALTERM_STARTUP_EXPECTED_DIR"
test "$HTTP_PROXY" = "socks5h://127.0.0.1:7890"
test "$http_proxy" = "$HTTP_PROXY"
test "$no_proxy" = "localhost,.example.test"
printf 'startup-ok\n'
exit 7`,
	}, nil, nil, terminalLaunch{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("startup command did not exit")
	}
	output := term.Snapshot()
	if term.ExitCode() != 7 || !bytes.Contains(output, []byte("startup-ok")) {
		t.Fatalf("startup command result = %d, output = %q", term.ExitCode(), output)
	}
}

func TestLocalTerminalTabs(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local Ghostty dynamic library to run the PTY test")
	}
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	app := &localTerm{
		tree:      newTestTreeState(t, "", store.Entry{ID: "work", Kind: store.Local, Name: "工作目录", Path: dir}),
		workspace: workspaceState{sidebar: 270},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 1080, 650)

	entry, ok := view.Find("工作目录")
	if !ok {
		t.Fatal("missing sidebar entry")
	}
	view.ClickAt(entry.X+entry.W/2, entry.Y+entry.H/2)
	view.ClickAt(entry.X+entry.W/2, entry.Y+entry.H/2)
	if len(app.workspace.tabs) != 1 {
		t.Fatalf("double click opened %d tabs, want 1", len(app.workspace.tabs))
	}
	first := app.workspace.active
	if err := os.Mkdir(filepath.Join(dir, "caption-check"), 0700); err != nil {
		t.Fatal(err)
	}
	view.Type("cd caption-check")
	view.Key(0, ui.KeyEnter)
	deadline := time.Now().Add(3 * time.Second)
	for !view.HasText("caption-check") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		view.Frame()
	}
	if !view.HasText("caption-check") {
		t.Fatal("tab did not follow cd")
	}
	view.Type("cd ..; pwd; exit 7")
	view.Key(0, ui.KeyEnter)
	select {
	case <-first.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit")
	}
	view.Frame()
	output := first.term.Snapshot()
	// macOS may report the physical path of a temporary directory.
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.term.ExitCode() != 7 || (!bytes.Contains(output, []byte(dir)) && !bytes.Contains(output, []byte(physical))) {
		t.Fatalf("unexpected shell result %d: %q", first.term.ExitCode(), output)
	}
	if !view.HasText("退出码 7") || len(app.workspace.tabs) != 1 {
		t.Fatal("exited shell output should stay in its tab")
	}
	view.Advance(600 * time.Millisecond)
	view.ClickAt(entry.X+entry.W/2, entry.Y+entry.H/2)
	view.ClickAt(entry.X+entry.W/2, entry.Y+entry.H/2)
	if len(app.workspace.tabs) != 2 || app.workspace.active == first {
		t.Fatal("double clicking the same entry should open a new, independent shell")
	}
	second := app.workspace.active
	secondTerm := second.term
	closeFirst, ok := view.Find("关闭 " + filepath.Base(dir))
	if !ok {
		t.Fatal("first tab close button was not rendered")
	}
	view.ClickAt(closeFirst.X-12, closeFirst.Y+closeFirst.H/2)
	if app.workspace.active != first {
		t.Fatal("clicking the first tab did not switch to it")
	}
	click(t, view, "关闭 "+filepath.Base(dir))
	if app.workspace.active != second || len(app.workspace.tabs) != 1 {
		t.Fatal("closing the active tab did not select the remaining tab")
	}
	click(t, view, "关闭 "+filepath.Base(dir))
	if app.workspace.active != nil || len(app.workspace.tabs) != 0 {
		t.Fatal("closing the last tab did not restore the empty state")
	}
	select {
	case <-secondTerm.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("closing the tab did not end the session")
	}
}

func TestSettingsUI(t *testing.T) {
	dir := t.TempDir()
	quickCmds := []store.QuickCommand{{Name: "Git", Command: "git status"}}
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(dir, "connections.json")),
		settings: settingsState{
			path:      filepath.Join(dir, "settings.json"),
			statePath: filepath.Join(dir, "state.json"),
			prefs:     store.Preferences{QuickCommands: quickCmds},
			state:     store.AppState{SelectedConnection: "keep-me"},
		},
		workspace: workspaceState{
			sidebar: 270,
			tabs:    []*session{{name: "Font size sample"}},
		},
	}
	view := ui.NewTester(app.view, 720, 530)
	before, ok := view.Find("Font size sample")
	if !ok {
		t.Fatal("sample tab was not rendered")
	}

	// Verify live language preview switches immediately and Cancel reverts it.
	click(t, view, "设置")
	if !view.HasText("界面语言") || !view.HasText("终端字体") || view.HasText("常规") {
		t.Fatal("settings should open to the merged appearance page")
	}
	click(t, view, "English")
	if !view.HasText("Interface language") || !view.HasText("Terminal font") || !view.HasText("Save") {
		t.Fatalf("settings language preview did not switch live to English: %v", view.Texts())
	}
	click(t, view, "Cancel")
	if _, ok := view.Find("搜索连接"); !ok {
		t.Fatal("canceling live language preview should keep sidebar in Chinese")
	}

	// Now switch to English, test search/fonts/sizes, and Save.
	click(t, view, "设置")
	click(t, view, "English")
	click(t, view, "Shortcuts")
	click(t, view, "Search settings")
	view.Type("Language")
	if !view.HasText("Interface language") || !view.HasText("Terminal font") || view.HasText("Shortcuts") {
		t.Fatalf("language search should open the merged appearance page: %v", view.Texts())
	}
	view.Scroll(400, 280, 0, 100)
	pickFont := func(label, font string, x float32) {
		t.Helper()
		row, ok := view.Find(label)
		if !ok {
			t.Fatalf("missing font row %q", label)
		}
		view.ClickAt(x, row.Y+row.H/2)
		view.Key(ui.Super, ui.KeyA)
		view.Type(font)
		view.Key(0, ui.KeyDown)
		view.Key(0, ui.KeyEnter)
	}
	pickFont("Interface font", "Courier New", 465)
	pickFont("Terminal font", "Monaco", 465)
	click(t, view, "Interface font size")
	click(t, view, "15")
	click(t, view, "Bold interface text")
	click(t, view, "Terminal font size")
	click(t, view, "16")
	click(t, view, "Bold terminal text")
	click(t, view, "Save")
	saved, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || saved.Language != "en" || saved.UIFont != "Courier New" || saved.Font != "Monaco" || saved.Size != "16" || saved.UIFontSize != "15" || !saved.UIBold || !saved.TerminalBold {
		t.Fatalf("saved preferences = %+v, err = %v", saved, err)
	}
	if !slices.Equal(saved.QuickCommands, quickCmds) {
		t.Fatalf("saving settings clobbered QuickCommands: %+v", saved.QuickCommands)
	}
	if app.settings.state.SelectedConnection != "keep-me" {
		t.Fatalf("saving settings mutated runtime state: %+v", app.settings.state)
	}
	if font := terminalFontFor(saved); font.Size != 16 || font.Weight != 700 {
		t.Fatalf("terminal font = %+v", font)
	}
	if after, ok := view.Find("Font size sample"); !ok || after.W <= before.W {
		t.Fatalf("tab text did not grow after saving the interface font: before=%v after=%v", before, after)
	}
	if _, ok := view.Find("Search connections"); !ok {
		t.Fatal("sidebar did not switch to English")
	}
	click(t, view, "Settings")
	if _, ok := view.Find("SSH hosts"); ok {
		t.Fatal("SSH hosts should be managed from the connection tree")
	}
	click(t, view, "Search settings")
	view.Type("SSH")
	if !view.HasText("No matching settings.") {
		t.Fatal("SSH hosts should not appear in settings search")
	}
}

func TestStartupTerminalAndSidebarMenu(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local Ghostty dynamic library to run the PTY test")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOSTERN_TEST_STARTUP_DIRECTORY", dir)
	entries := []store.Entry{{ID: "work", Kind: store.Local, Name: "Work", Path: dir, StartupCommand: "exit 42"}}
	stateDir := t.TempDir()
	settingsPath := filepath.Join(stateDir, "settings.json")
	statePath := filepath.Join(stateDir, "state.json")
	beforeRestart := &localTerm{
		tree:      newTestTreeState(t, "", entries...),
		workspace: workspaceState{sidebar: 270},
		settings:  settingsState{path: settingsPath, statePath: statePath},
	}
	click(t, ui.NewTester(beforeRestart.view, 720, 530), "Work")
	if err := beforeRestart.flushPersistence(); err != nil {
		t.Fatal(err)
	}
	appState, _, err := store.LoadAppState(statePath, settingsPath)
	if err != nil || appState.SelectedConnection != "work" {
		t.Fatalf("loaded state = %+v, err = %v", appState, err)
	}
	// Selecting a connection should not touch settings.json.
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Fatalf("selectConnection unexpectedly wrote settings.json: %v", err)
	}
	updates := make(chan func(), 1)
	app := &localTerm{
		tree:      newTestTreeState(t, "", entries...),
		workspace: workspaceState{sidebar: 270, openOnStart: true},
		settings:  settingsState{state: appState},
		update:    func(fn func()) { updates <- fn },
	}
	app.restoreConnectionSelection()
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 720, 530)
	finishLaunch := func() {
		t.Helper()
		select {
		case apply := <-updates:
			apply()
			view.Frame()
		case <-time.After(5 * time.Second):
			t.Fatal("terminal initialization did not complete")
		}
	}
	first := app.workspace.active
	if first == nil || first.entryID != "work" || len(app.workspace.tabs) != 1 || first.term != nil {
		t.Fatal("startup should show one pending terminal for the restored local directory")
	}
	finishLaunch()
	if app.workspace.active != first || first.term == nil {
		t.Fatal("startup should attach the terminal to its pending tab")
	}
	checkDirectory := func(tab *session) {
		t.Helper()
		tab.term.Send([]byte("[ \"$(pwd -P)\" = \"$HOSTERN_TEST_STARTUP_DIRECTORY\" ]; exit $?\n"))
		select {
		case <-tab.term.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("local shell did not exit")
		}
		if tab.term.ExitCode() != 0 {
			t.Fatalf("local shell exit = %d, output = %q", tab.term.ExitCode(), tab.term.Snapshot())
		}
	}
	checkDirectory(first)
	view.RightClickAt(140, 200)
	if err := view.ChooseMenuItem("打开本地终端"); err != nil {
		t.Fatal(err)
	}
	active := app.workspace.active
	finishLaunch()
	if len(app.workspace.tabs) != 2 || active == first || app.workspace.active != active || active.term == nil {
		t.Fatal("sidebar menu should open a separate local terminal")
	}
	checkDirectory(active)
	view.RightClickAt(140, 200)
	if err := view.ChooseMenuItem("隐藏侧栏"); err != nil {
		t.Fatal(err)
	}
	if !app.workspace.sidebarHidden || view.HasText("连接") {
		t.Fatal("sidebar should be hidden")
	}
	click(t, view, "显示侧栏")
	if app.workspace.sidebarHidden || !view.HasText("连接") || app.workspace.sidebar != 270 {
		t.Fatal("sidebar should return at its previous width")
	}
	click(t, view, "隐藏侧栏")
	if !app.workspace.sidebarHidden || view.HasText("连接") {
		t.Fatal("the toolbar button should hide the sidebar")
	}
	click(t, view, "显示侧栏")
	if len(app.workspace.tabs) != 2 || app.workspace.active != active {
		t.Fatal("toggling the sidebar should preserve the sessions and active tab")
	}
	click(t, view, "新建终端")
	if err := view.ChooseMenuItem("本地终端"); err != nil {
		t.Fatal(err)
	}
	finishLaunch()
	if len(app.workspace.tabs) != 3 {
		t.Fatal("tab bar menu should open a separate local terminal")
	}
	checkDirectory(app.workspace.active)
	view.Key(ui.Super, ui.KeyT)
	finishLaunch()
	if len(app.workspace.tabs) != 4 {
		t.Fatal("shortcut should open a separate local terminal")
	}
	checkDirectory(app.workspace.active)
}

func TestTypedCreationMenus(t *testing.T) {
	app := &localTerm{
		tree:      newTestTreeState(t, "", store.Entry{ID: "team", Kind: store.Category, Name: "运维分组"}),
		workspace: workspaceState{sidebar: 270},
	}
	view := ui.NewTester(app.view, 720, 530)
	for _, option := range []struct {
		label string
		kind  store.EntryKind
	}{
		{"新建分组", store.Category},
		{"新建连接", store.Host},
		{"新建本地工作目录", store.Local},
	} {
		view.RightClickAt(140, 200)
		if err := view.ChooseMenuItem(option.label); err != nil {
			t.Fatal(err)
		}
		if form := app.modals.editor; form == nil || !form.open || !form.fixedKind || form.entry.Kind != option.kind || form.entry.Parent != "" {
			t.Fatalf("%s opened the wrong form: %+v", option.label, form)
		}
		click(t, view, "取消")
	}
	if err := view.RightClick("运维分组"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("新建连接"); err != nil {
		t.Fatal(err)
	}
	if app.modals.editor.entry.Kind != store.Host || app.modals.editor.entry.Parent != "team" {
		t.Fatalf("new connection has the wrong group: %+v", app.modals.editor.entry)
	}
}

func TestBackgroundDirectorySaveAndTerminalLaunch(t *testing.T) {
	updates := make(chan func(), 2)
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json")),
		workspace: workspaceState{sidebar: 270},
		update:    func(fn func()) { updates <- fn },
	}
	finish := func() {
		t.Helper()
		select {
		case apply := <-updates:
			apply()
		case <-time.After(5 * time.Second):
			t.Fatal("background operation did not complete")
		}
	}

	dir := t.TempDir()
	app.modals.editor = &editor{entry: store.Entry{Kind: store.Local, Name: "工作目录", Path: dir}, add: true, open: true}
	view := ui.NewTester(app.view, 720, 530)
	click(t, view, "保存")
	if len(app.tree.entries()) != 0 || !app.modals.editor.open || !view.HasText("正在保存…") {
		t.Fatal("the editor should remain open while the save is pending")
	}
	view.Key(0, ui.KeyEscape)
	if !app.modals.editor.open {
		t.Fatal("Escape should not dismiss a save in progress")
	}
	finish()
	entries := app.tree.entries()
	if len(entries) != 1 || app.modals.editor.open || entries[0].Path != dir {
		t.Fatal("the saved directory should appear after the result is applied")
	}

	// A missing directory makes initialization fail without requiring Ghostty.
	app.launch(store.Entry{Kind: store.Local, Name: "不存在", Path: filepath.Join(dir, "missing")})
	view.Frame()
	if len(app.workspace.tabs) != 1 || !view.HasText("正在启动终端…") {
		t.Fatal("launch should show a tab immediately")
	}
	click(t, view, "关闭 不存在")
	finish()
	if len(app.workspace.tabs) != 0 || app.workspace.active != nil || len(app.workspace.terminalErrors) != 0 {
		t.Fatal("completion should leave a closed pending tab closed")
	}
}

func TestAddCurrentTerminalDirectory(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to a local Ghostty dynamic library to run the PTY test")
	}
	t.Setenv("SHELL", "/bin/sh")
	start := t.TempDir()
	dir := filepath.Join(start, "新 工作目录")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := &localTerm{
		tree:      newTestTreeState(t, filepath.Join(start, "connections.json")),
		workspace: workspaceState{sidebar: 270},
	}
	app.launch(store.Entry{Kind: store.Local, Name: "本地终端", Path: start})
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 800, 530)
	app.workspace.active.term.Send([]byte("cd '新 工作目录' && printf '\\033]0;cwd-ready\\007'\n"))
	deadline := time.Now().Add(5 * time.Second)
	for app.workspace.active.term.Title() != "cwd-ready" {
		if time.Now().After(deadline) {
			t.Fatal("the shell did not change directory")
		}
		time.Sleep(10 * time.Millisecond)
	}
	const action = "将当前路径添加到本地工作目录…"
	if err := view.RightClick("Terminal"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem(action); err != nil {
		t.Fatal(err)
	}
	if form := app.modals.editor; form == nil || !form.open || form.entry.Path != physical || form.entry.Name != filepath.Base(dir) {
		t.Fatalf("the editor should contain the changed directory: %+v", form)
	}
	click(t, view, "保存")
	saved, err := store.LoadEntries(app.tree.storePath)
	if err != nil || len(saved) != 1 || saved[0].Kind != store.Local || saved[0].Path != physical || !view.HasText(filepath.Base(dir)) {
		t.Fatalf("the directory should appear in the sidebar and be persisted: %+v, %v", saved, err)
	}

	app.workspace.active.kind = store.Host
	view.Frame()
	if err := view.RightClick("Terminal"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem(action); err == nil {
		t.Fatal("the local directory action should be absent in SSH sessions")
	}
}

func TestQuickCommandsUI(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to test terminal selection and paste")
	}
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	s := &session{name: "本地终端", term: term}
	app := &localTerm{
		settings:  settingsState{path: filepath.Join(t.TempDir(), "settings.json")},
		workspace: workspaceState{tabs: []*session{s}, active: s, sidebarHidden: true},
	}
	view := ui.NewTester(app.view, 800, 530)
	rightClick := func() {
		t.Helper()
		if err := view.RightClick("Terminal"); err != nil {
			t.Fatal(err)
		}
	}
	choose := func(path ...string) {
		t.Helper()
		if err := view.ChooseMenuItem(path...); err != nil {
			t.Fatal(err)
		}
	}

	rightClick()
	if err := view.ChooseMenuItem("快捷命令", "将选中内容添加为快捷命令…"); err == nil {
		t.Fatal("selection action was enabled without selected text")
	}
	choose("快捷命令", "手动添加快捷命令…")
	// Verify "名称" label is rendered only once (each input has 1 visible Text + 1 accessibility Label).
	nameLabels, cmdLabels := 0, 0
	for _, txt := range view.Texts() {
		switch txt {
		case "名称":
			nameLabels++
		case "命令":
			cmdLabels++
		}
	}
	if nameLabels != 2 || cmdLabels != 2 {
		t.Fatalf("expected 1 visible + 1 accessibility label for 名称/命令, got name=%d cmd=%d (texts: %v)", nameLabels, cmdLabels, view.Texts())
	}
	view.Type("看目录")
	view.Key(0, ui.KeyTab)
	view.Type("pwd")
	view.Key(0, ui.KeyEnter)
	view.Type("ls")
	click(t, view, "保存")

	term.Feed([]byte("git status"))
	view.Frame()
	rightClick()
	choose("全选")
	rightClick()
	choose("快捷命令", "将选中内容添加为快捷命令…")
	if form := app.modals.quickCommandForm; form == nil || form.Command != "git status" {
		t.Fatalf("command form did not receive the terminal selection: %+v", form)
	}
	view.Type("查看 Git 状态")
	click(t, view, "保存")
	saved, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	want := []store.QuickCommand{{Name: "看目录", Command: "pwd\nls"}, {Name: "查看 Git 状态", Command: "git status"}}
	if err != nil || !slices.Equal(saved.QuickCommands, want) {
		t.Fatalf("saved commands = %+v, error = %v", saved.QuickCommands, err)
	}
	app.settings.prefs = saved

	// Open quick commands settings directly from the flattened menu.
	rightClick()
	choose("快捷命令", "管理快捷命令…")
	if !app.settings.open || app.settings.tab != settingsQuickCommandsTab {
		t.Fatalf("expected quick command settings to open directly, got open=%v tab=%v", app.settings.open, app.settings.tab)
	}
	// Rename first command and assign a group in Settings.
	app.settings.draft.QuickCommands[0].Name = "目录与文件"
	app.settings.draft.QuickCommands[0].Group = "常用"
	click(t, view, "保存")
	if app.settings.prefs.QuickCommands[0].Name != "目录与文件" || app.settings.prefs.QuickCommands[0].Group != "常用" {
		t.Fatalf("edited quick command mismatch: %+v", app.settings.prefs.QuickCommands)
	}

	// Execute ungrouped quick command directly.
	rightClick()
	choose("快捷命令", "查看 Git 状态")
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, err := peer.Read(buf)
	if err != nil || string(buf[:n]) != "git status" {
		t.Fatalf("terminal received %q, error = %v", buf[:n], err)
	}

	// Execute grouped quick command via its group submenu.
	rightClick()
	choose("快捷命令", "常用", "目录与文件")
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	n, err = peer.Read(buf)
	if err != nil || string(buf[:n]) != "pwd\rls" {
		t.Fatalf("grouped command received %q, error = %v", buf[:n], err)
	}

	// Delete commands in the settings manager.
	rightClick()
	choose("快捷命令", "管理快捷命令…")
	click(t, view, "删除")
	click(t, view, "删除")
	click(t, view, "保存")
	if len(app.settings.prefs.QuickCommands) != 0 || (app.modals.quickCommandForm != nil && app.modals.quickCommandForm.open) {
		t.Fatalf("delete button in quick command settings failed: %+v", app.settings.prefs.QuickCommands)
	}

	rightClick()
	wantMenu := []string{"复制", "粘贴", "全选", "-", "查找…", "快捷命令", "复制终端输出", "-", "向右分屏", "向下分屏", "复制页签", "-", "设置页签标题…", "关闭当前页签", "-", "清屏", "清除滚动历史"}
	if got := view.Menu(); !slices.Equal(got, wantMenu) {
		t.Fatalf("Chinese terminal menu = %q, want %q", got, wantMenu)
	}
	choose("复制终端输出")
	if got := strings.TrimSpace(view.Clipboard()); got != "git status" {
		t.Fatalf("copied terminal output = %q", got)
	}

	rightClick()
	choose("设置页签标题…")
	view.Key(ui.Super, ui.KeyA)
	view.Type("开发终端")
	click(t, view, "保存")
	if s.name != "开发终端" || !view.HasText("开发终端") {
		t.Fatalf("tab title was not updated: %q", s.name)
	}

	term.Feed([]byte("\r\n$ "))
	rightClick()
	choose("清屏")
	if got := strings.TrimSpace(term.Text()); got != "$" {
		t.Fatalf("clearing should keep the prompt line, got %q", got)
	}

	app.settings.prefs.Language = "en"
	view.Frame()
	rightClick()
	wantMenu = []string{"Copy", "Paste", "Select All", "-", "Find…", "Quick Commands", "Copy Terminal Output", "-", "Split Right", "Split Down", "Duplicate Tab", "-", "Set Tab Title…", "Close Current Tab", "-", "Clear Screen", "Clear Scrollback"}
	if got := view.Menu(); !slices.Equal(got, wantMenu) {
		t.Fatalf("English terminal menu = %q, want %q", got, wantMenu)
	}
	choose("Close Current Tab")
	if app.workspace.active != nil || len(app.workspace.tabs) != 0 {
		t.Fatal("terminal menu did not close the current tab")
	}
}

func TestShortcutsBlockedByModals(t *testing.T) {
	t.Run("tabColorPicker", func(t *testing.T) {
		first := &session{name: "First"}
		second := &session{name: "Second"}
		app := &localTerm{
			workspace: workspaceState{tabs: []*session{first, second}, active: first, sidebarHidden: true},
		}
		view := ui.NewTester(app.view, 720, 530)

		if err := view.RightClick("First"); err != nil {
			t.Fatal(err)
		}
		if err := view.ChooseMenuItem("设置页签颜色…"); err != nil {
			t.Fatal(err)
		}
		if app.modals.tabColorPicker == nil || !app.modals.tabColorPicker.open {
			t.Fatal("tabColorPicker did not open")
		}

		// Shortcuts must not close or create tabs while tabColorPicker is open.
		view.Key(ui.Super, ui.KeyW)
		view.Key(ui.Super, ui.KeyT)
		if len(app.workspace.tabs) != 2 || app.workspace.active != first || !app.modals.tabColorPicker.open {
			t.Fatalf("shortcuts fired while tabColorPicker was open: tabs=%d active=%v", len(app.workspace.tabs), app.workspace.active)
		}

		// Dismiss modal and confirm Cmd+W works again.
		click(t, view, "取消")
		view.Frame()
		view.Key(ui.Super, ui.KeyW)
		if len(app.workspace.tabs) != 1 || app.workspace.active != second {
			t.Fatalf("Cmd+W did not resume after dismissing tabColorPicker: tabs=%d active=%v", len(app.workspace.tabs), app.workspace.active)
		}
	})

	t.Run("activeFilesForm", func(t *testing.T) {
		localDir := t.TempDir()
		f := &fileSession{
			local: filePane{Pane: sftpfs.Pane{Dir: localDir, Input: localDir}},
		}
		tab := &session{name: "SFTP · Test", kind: store.Host, files: f}
		app := &localTerm{
			workspace: workspaceState{tabs: []*session{tab}, active: tab, sidebarHidden: true},
		}
		view := ui.NewTester(app.view, 800, 530)

		left, ok := view.Find("本地")
		if !ok {
			t.Fatal("local SFTP header not rendered")
		}
		view.RightClickAt(left.X+20, left.Y+120)
		if err := view.ChooseMenuItem("新建文件夹…"); err != nil {
			t.Fatal(err)
		}
		if f.form == nil || !f.form.open {
			t.Fatal("SFTP file form did not open")
		}

		// Shortcuts must not close or open tabs while SFTP form is open.
		view.Key(ui.Super, ui.KeyW)
		view.Key(ui.Super, ui.KeyT)
		if len(app.workspace.tabs) != 1 || app.workspace.active != tab || !f.form.open {
			t.Fatalf("shortcuts fired while SFTP form was open: tabs=%d", len(app.workspace.tabs))
		}

		click(t, view, "取消")
		view.Frame()
		view.Key(ui.Super, ui.KeyW)
		if len(app.workspace.tabs) != 0 || app.workspace.active != nil {
			t.Fatalf("Cmd+W did not resume after dismissing SFTP form: tabs=%d", len(app.workspace.tabs))
		}
	})
}

func TestLocalizedErrors(t *testing.T) {
	codes := []error{
		&store.ValidationError{Code: store.ErrNameSingleLine},
		&store.ValidationError{Code: store.ErrProjectTitleSingleLine},
		&store.ValidationError{Code: store.ErrProjectIconInvalid},
		&store.ValidationError{Code: store.ErrStartupCommandInvalid},
		&store.ValidationError{Code: store.ErrIdentityFilePath},
		&store.ValidationError{Code: store.ErrSSHHostInvalid},
		&store.ValidationError{Code: store.ErrSSHUserInvalid},
		&store.ValidationError{Code: store.ErrSSHPortInvalid},
		&store.ValidationError{Code: store.ErrUnknownEntryKind},
		&store.ValidationError{Code: store.ErrDirNotAbs},
		&store.ValidationError{Code: store.ErrDirAccess, Detail: "/bad", Cause: os.ErrNotExist},
		&store.ValidationError{Code: store.ErrNotDirectory, Detail: "/file"},
		&store.ValidationError{Code: store.ErrTreeInvalidEntry},
		&store.ValidationError{Code: store.ErrTreeInvalidGroup},
		&store.ValidationError{Code: store.ErrIconTooLarge},
		&store.ValidationError{Code: store.ErrIconInvalidFormat},
		&store.ValidationError{Code: store.ErrIconInvalidDimensions},
		&store.ValidationError{Code: store.ErrQuickCommandName},
		&store.ValidationError{Code: store.ErrQuickCommandBody},
		&store.ValidationError{Code: store.ErrSettingsUnavailable},
		&store.ValidationError{Code: store.ErrDuplicateShortcut, Detail: "⌘T"},
		&store.ValidationError{Code: store.ErrAgentArgsSingleLine, Detail: "Codex"},
		&store.ValidationError{Code: store.ErrSavingEntries},
		&sftpfs.Error{Code: sftpfs.ErrInvalidFileName, Target: "a/b"},
		&sftpfs.Error{Code: sftpfs.ErrUnsupportedFileType, Target: "/dev/null"},
		&sftpfs.Error{Code: sftpfs.ErrNotDirectory, Target: "/tmp/file"},
		&sftpfs.Error{Code: sftpfs.ErrSSHSessionExited},
		&sftpfs.Error{Code: sftpfs.ErrSFTPDisconnected},
	}

	zhApp := &localTerm{settings: settingsState{prefs: store.Preferences{Language: "zh-Hans"}}}
	enApp := &localTerm{settings: settingsState{prefs: store.Preferences{Language: "en"}}}
	for _, err := range codes {
		zh := zhApp.formatError(err)
		en := enApp.formatError(err)
		if zh == "" || en == "" || zh == en {
			t.Errorf("error %v not distinctly localized: zh=%q en=%q", err, zh, en)
		}
	}
	if _, err := (store.Entry{Kind: store.Host, Name: ""}).Validated(); err == nil {
		t.Fatal("expected validation error")
	} else {
		var ve *store.ValidationError
		if !errors.As(err, &ve) || zhApp.formatError(err) == enApp.formatError(err) {
			t.Fatalf("unexpected entry validation localization: %v", err)
		}
	}
}

func TestShortcutSettingsUI(t *testing.T) {
	app := &localTerm{
		workspace: workspaceState{sidebar: 270},
		settings:  settingsState{path: filepath.Join(t.TempDir(), "settings.json")},
	}
	view := ui.NewTester(app.view, 720, 530)

	view.Key(ui.Super, ui.KeyComma)
	if !app.settings.open {
		t.Fatal("default shortcut did not open settings")
	}
	click(t, view, "仅打开主窗口")
	click(t, view, "快捷键")
	click(t, view, "⌘W")
	view.Key(0, ui.KeyEscape)
	if !app.settings.open || app.settings.recordingShortcut != 0 || app.settings.draft.Shortcuts[1] != "⌘W" {
		t.Fatal("Escape should cancel recording and leave settings open")
	}
	click(t, view, "⌘W")
	view.Key(0, ui.KeyBackspace)
	if app.settings.draft.Shortcuts[1] != "—" {
		t.Fatal("Backspace should clear the shortcut")
	}
	click(t, view, "⌘⇧B")
	view.Key(ui.Super, ui.KeyT)
	if !view.HasText("快捷键已用于新建本地终端") {
		t.Fatal("shortcut conflict should name the action already using it")
	}
	view.Key(ui.Super|ui.Shift, ui.KeyS)
	if app.settings.draft.Shortcuts[2] != "⌘⇧S" {
		t.Fatalf("shortcut picker did not update the draft: %v", app.settings.draft.Shortcuts)
	}
	click(t, view, "⌘⇧L")
	view.Key(ui.Super|ui.Shift, ui.KeyY)
	app.settings.draft.Shortcuts[0] = "⌘⇧S"
	click(t, view, "保存")
	if !app.settings.open || !view.HasText("快捷键重复：⌘⇧S") {
		t.Fatal("duplicate shortcut was not rejected")
	}
	app.settings.draft.Shortcuts[0] = "⌘T"
	click(t, view, "保存")

	saved, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || !saved.SkipStartupTerminal || saved.Shortcuts[2] != "⌘⇧S" || saved.Shortcuts[4] != "⌘⇧Y" {
		t.Fatalf("settings were not saved: %+v, %v", saved, err)
	}
	view.Key(ui.Super|ui.Shift, ui.KeyB)
	if app.workspace.sidebarHidden {
		t.Fatal("old sidebar shortcut still triggered")
	}
	view.Key(ui.Super|ui.Shift, ui.KeyS)
	if !app.workspace.sidebarHidden {
		t.Fatal("assigned shortcut did not toggle the sidebar")
	}
	view.Key(ui.Super|ui.Shift, ui.KeyL)
	if app.currentViewMode() != viewModeSidebar {
		t.Fatal("old view mode shortcut still triggered")
	}
	view.Key(ui.Super|ui.Shift, ui.KeyY)
	if app.currentViewMode() != viewModeProjects {
		t.Fatal("assigned shortcut did not cycle the view mode")
	}
}

func TestSettingsContentFollowsWindowWidth(t *testing.T) {
	app := &localTerm{}
	view := ui.NewTester(app.view, 720, 530)
	view.Key(ui.Super, ui.KeyComma)

	for _, width := range []int{720, 1440, 720} {
		view.SetSize(width, 530)
		startup, ok := view.Find("仅打开主窗口")
		if !ok {
			t.Fatal("startup checkbox is missing")
		}
		if inset := float32(width) - startup.X - startup.W; inset < 30 || inset > 55 {
			t.Errorf("at %d dips, startup checkbox right inset is %g, want approximately 38", width, inset)
		}
	}

	click(t, view, "主题")
	click(t, view, "松林")
	if app.settings.draft.ThemeStyle != "forest" {
		t.Fatal("the rightmost theme must be selectable at the minimum window width")
	}
}

func TestAppearanceSettingsUI(t *testing.T) {
	app := &localTerm{
		workspace: workspaceState{sidebar: 270},
		settings:  settingsState{path: filepath.Join(t.TempDir(), "settings.json")},
	}
	view := ui.NewTester(app.view, 720, 530)

	pixel := func(x, y int, want ui.Color) {
		t.Helper()
		if got := view.Image().RGBAAt(x, y); got != (color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}) {
			t.Errorf("pixel (%d, %d) = %v, want %v", x, y, got, want)
		}
	}
	checkPalette := func(p *palette) {
		t.Helper()
		pixel(100, 400, p.chrome.Background)
		pixel(600, 400, p.console.Background)
	}

	checkPalette(lightPalette)
	view.SetDark(true)
	checkPalette(darkPalette)

	view.Key(ui.Super, ui.KeyComma)
	click(t, view, "浅色")
	click(t, view, "取消")
	checkPalette(darkPalette)

	view.Key(ui.Super, ui.KeyComma)
	click(t, view, "浅色")
	click(t, view, "保存")
	checkPalette(lightPalette)
	saved, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || saved.Appearance != string(mygo.ThemeLight) {
		t.Fatalf("saved appearance = %q, err = %v", saved.Appearance, err)
	}
}

func TestTabContextMenu(t *testing.T) {
	pinned := &session{name: "Pinned", entryID: "project"}
	left := &session{name: "Left", entryID: "project"}
	anchor := &session{name: "Anchor", entryID: "project"}
	right := &session{name: "Right", entryID: "project"}
	hidden := &session{name: "Other project"}
	app := &localTerm{
		tree: newTestTreeState(t, "", store.Entry{ID: "project", Name: "Project", Kind: store.Local}),
		workspace: workspaceState{
			tabs: []*session{left, anchor, hidden, right, pinned}, active: left,
			projectID: "project", sidebarHidden: true,
		},
	}
	app.settings.prefs.ViewMode = viewModeProjects
	view := ui.NewTester(app.view, 800, 530)
	choose := func(tab string, action ...string) {
		t.Helper()
		if err := view.RightClick(tab); err != nil {
			t.Fatal(err)
		}
		if err := view.ChooseMenuItem(action...); err != nil {
			t.Fatal(err)
		}
	}
	choose("Anchor", "设置页签颜色…")
	click(t, view, "蓝色")
	if anchor.tabColor != ui.Hex("#588BD4") || left.tabColor != ui.Transparent || app.workspace.active != left {
		t.Fatal("setting a tab color should affect only the clicked tab")
	}
	choose("Anchor", "设置页签颜色…")
	click(t, view, "默认")
	if anchor.tabColor != ui.Transparent {
		t.Fatal("choosing the default color should clear the tab color")
	}
	choose("Anchor", "重命名页签…")
	view.Key(ui.Super, ui.KeyA)
	view.Type("  Renamed  ")
	click(t, view, "保存")
	if anchor.name != "Renamed" || !view.HasText("Renamed") || app.workspace.active != left {
		t.Fatal("renaming should update only the clicked tab and preserve the active tab")
	}
	choose("Pinned", "固定页签")
	if !pinned.pinned || app.workspace.tabs[0] != pinned || app.workspace.active != left {
		t.Fatal("pinning should move the tab to the front and preserve the active tab")
	}
	choose("Renamed", "关闭左侧页签")
	if !slices.Equal(app.workspace.tabs, []*session{pinned, anchor, hidden, right}) || app.workspace.active != anchor {
		t.Fatal("closing tabs to the left should keep the pinned tab and activate the anchor")
	}
	choose("Renamed", "关闭右侧页签")
	if !slices.Equal(app.workspace.tabs, []*session{pinned, anchor, hidden}) {
		t.Fatal("closing tabs to the right should preserve tabs from other projects")
	}
	choose("Pinned", "取消固定页签")
	if pinned.pinned {
		t.Fatal("unpinning should clear the pinned state")
	}
	choose("Pinned", "关闭此页签")
	if !slices.Equal(app.workspace.tabs, []*session{anchor, hidden}) || app.workspace.active != anchor {
		t.Fatal("the context menu should close the clicked tab and preserve the active tab")
	}
	view.Key(ui.Super, ui.KeyW)
	if !slices.Equal(app.workspace.tabs, []*session{hidden}) || app.workspace.active != nil {
		t.Fatal("Command-W should close the active tab")
	}
}

func TestNewTerminalButtonPlacement(t *testing.T) {
	first := &session{name: "First shell"}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{first}, active: first, sidebarHidden: true},
	}
	const width = 400
	view := ui.NewTester(app.view, width, 240)
	tab, tabFound := view.Find(first.name)
	add, addFound := view.Find("新建终端")
	if gap := add.X - (tab.X + tab.W); !tabFound || !addFound || gap < 0 || gap > 36 {
		t.Fatalf("new terminal button should follow the last tab: tab=%+v, add=%+v", tab, add)
	}

	for i := range 12 {
		app.workspace.tabs = append(app.workspace.tabs, &session{name: fmt.Sprintf("Terminal session %d", i+1)})
	}
	view.Frame()
	add, addFound = view.Find("新建终端")
	if !addFound || add.X+add.W > width || add.W < 24 {
		t.Fatalf("new terminal button should stay visible when tabs overflow: %+v", add)
	}
}

func TestNewAgentTerminal(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to run the PTY test")
	}
	t.Setenv("SHELL", "/bin/sh")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
[ "$(pwd -P)" = "$HOSTERN_TEST_AGENT_DIRECTORY" ] || exit 1
printf '%s|%s\n' "$1" "$2"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	customDir := t.TempDir()
	customClaude := filepath.Join(customDir, "claude-custom")
	if err := os.WriteFile(customClaude, []byte("#!/bin/sh\nprintf 'custom-claude-ok\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOSTERN_TEST_AGENT_DIRECTORY", dir)
	app := &localTerm{
		tree:      newTestTreeState(t, "", store.Entry{ID: "work", Name: "Work", Kind: store.Local, Path: dir}),
		workspace: workspaceState{projectID: "work"},
		settings:  settingsState{prefs: store.Preferences{ViewMode: viewModeProjects}, path: filepath.Join(t.TempDir(), "settings.json")},
	}
	t.Cleanup(app.closeSessions)
	view := ui.NewTester(app.view, 960, 1000)
	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("Claude Code"); err == nil {
		t.Fatal("Claude Code should be disabled when its executable is missing")
	}
	if err := view.ChooseMenuItem("配置 Agent 启动器…"); err != nil {
		t.Fatal(err)
	}
	if !app.settings.open || app.settings.tab != settingsAgentsTab {
		t.Fatal("agent settings did not open")
	}
	click(t, view, "Codex 启动参数")
	view.Type(`--test "two words"`)
	click(t, view, "Claude Code 可执行路径")
	view.Type(customClaude)
	click(t, view, "保存")
	saved, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || saved.AgentArguments[0] != `--test "two words"` || saved.AgentPaths["claude"] != customClaude {
		t.Fatalf("saved agent settings = %+v, err = %v", saved, err)
	}
	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("Codex"); err != nil {
		t.Fatal(err)
	}
	tab := app.workspace.active
	if tab == nil || tab.term == nil || tab.name != "Codex" || tab.entryID != "work" {
		t.Fatal("expected a Codex terminal in the current project")
	}
	select {
	case <-tab.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("test agent did not exit")
	}
	if output := tab.term.Snapshot(); tab.term.ExitCode() != 0 || !bytes.Contains(output, []byte("--test|two words")) {
		t.Fatalf("Codex launch exit = %d, output = %q", tab.term.ExitCode(), output)
	}

	// Custom Claude executable path outside PATH should now work.
	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("Claude Code"); err != nil {
		t.Fatalf("Claude Code should be enabled via custom executable path: %v", err)
	}
	claudeTab := app.workspace.active
	select {
	case <-claudeTab.term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("custom claude agent did not exit")
	}
	if output := claudeTab.term.Snapshot(); claudeTab.term.ExitCode() != 0 || !bytes.Contains(output, []byte("custom-claude-ok")) {
		t.Fatalf("Claude launch exit = %d, output = %q", claudeTab.term.ExitCode(), output)
	}
}

func TestThemedTabStates(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name, palette := "light", lightPalette
		if dark {
			name, palette = "dark", darkPalette
		}
		t.Run(name, func(t *testing.T) { testThemedTabStates(t, dark, palette.chrome) })
	}
}

func testThemedTabStates(t *testing.T, dark bool, theme ui.Theme) {
	first, second := &session{name: "First"}, &session{name: "Second"}
	app := &localTerm{
		workspace: workspaceState{tabs: []*session{first, second}, active: first},
	}
	view := ui.NewTester(func(c *ui.Context) {
		app.applyTheme(c)
		ui.Row(c).Height(terminalTabContentHeight).Background(c.Theme().Background).Children(func() {
			app.tabHeader(c.Key(first), first)
			app.tabHeader(c.Key(second), second)
		})
		if picker := app.modals.tabColorPicker; picker != nil && picker.open {
			app.tabColorView(c, picker)
		}
	}, 400, 380)
	view.SetDark(dark)
	countPixels := func(want ui.Color, area image.Rectangle) int {
		img := view.Image()
		count := 0
		area = area.Intersect(img.Bounds())
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				if img.RGBAAt(x, y) == (color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}) {
					count++
				}
			}
		}
		return count
	}
	countColor := func(want ui.Color) int { return countPixels(want, image.Rect(0, 0, 400, 380)) }
	if countColor(theme.Border) != 2*(terminalTabContentHeight-14) {
		t.Error("expected one short vertical divider per tab")
	}
	indicator := theme.Focus
	if pixels := countColor(indicator); pixels == 0 {
		t.Error("selected tab underline was not rendered")
	}
	if countColor(theme.Selection) != 0 {
		t.Error("selected tab rendered a card outline")
	}
	r, ok := view.Find("Second")
	if !ok {
		t.Fatal("inactive tab was not rendered")
	}
	textPixels := countColor(theme.Text)
	view.Move(r.X+r.W/2, r.Y+r.H/2)
	if countColor(theme.Text) <= textPixels {
		t.Error("hovered tab title was not brightened")
	}
	if countColor(theme.SurfaceHover) != 0 {
		t.Error("hovered tab should not render a filled background")
	}

	if err := view.RightClick("Second"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("设置页签颜色…"); err != nil {
		t.Fatal(err)
	}
	defaultOption, hasDefault := view.Find("默认")
	red, hasRed := view.Find("红色")
	orange, hasOrange := view.Find("橙色")
	if !hasDefault || !hasRed || !hasOrange || red.Y != orange.Y || red.X+red.W >= orange.X {
		t.Fatalf("expected two columns of color options: red=%+v orange=%+v", red, orange)
	}
	defaultBounds := image.Rect(int(defaultOption.X), int(defaultOption.Y), int(defaultOption.X+defaultOption.W), int(defaultOption.Y+defaultOption.H))
	if countPixels(theme.Text, defaultBounds) == 0 || countPixels(theme.Selection, defaultBounds) == 0 {
		t.Error("selected default option must show readable text on the selection background")
	}
	view.Key(0, ui.KeyTab)
	if !view.Focused("红色") {
		t.Error("keyboard focus did not move from the selected option to the first color")
	}
	for _, hex := range []string{"#D35C69", "#CF873B", "#579B68", "#429D9E", "#588BD4", "#9674D1"} {
		if countColor(ui.Hex(hex)) < 100 {
			t.Errorf("swatch %s was not rendered in the color picker", hex)
		}
	}
	click(t, view, "蓝色")
	blue := ui.Hex("#588BD4")
	secondTabColors := func() (int, int) {
		t.Helper()
		tab, ok := view.Find("Second")
		if !ok {
			t.Fatal("second tab disappeared")
		}
		x := int(tab.X)
		marker := image.Rect(x, 4, x+22, terminalTabContentHeight-4)
		underline := image.Rect(x+7, terminalTabContentHeight-2, int(tab.X+tab.W), terminalTabContentHeight)
		return countPixels(blue, marker), countPixels(indicator, underline)
	}
	if swatch, line := secondTabColors(); swatch < 40 || line != 0 {
		t.Error("custom color should appear next to the inactive tab title without an underline")
	}

	before := countColor(theme.Focus)
	view.Key(0, ui.KeyTab)
	if !view.Focused("First") || countColor(theme.Focus) <= before {
		t.Errorf("keyboard focus ring was not rendered on the selected tab: focused=%v, before=%d, after=%d", view.Focused("First"), before, countColor(theme.Focus))
	}
	click(t, view, "Second")
	if app.workspace.active != second {
		t.Fatal("clicking the colored tab did not activate it")
	}
	if swatch, line := secondTabColors(); swatch < 40 || line == 0 {
		t.Errorf("active colored tab must show a swatch and underline: swatch=%d underline=%d", swatch, line)
	}
}

func TestProjectViewUI(t *testing.T) {
	general := &session{name: "General shell"}
	first := &session{entryID: "first", name: "First shell"}
	second := &session{entryID: "second", name: "Second shell"}
	remote := &session{entryID: "remote", name: "Remote shell"}
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json"),
			store.Entry{ID: "first", Kind: store.Local, Name: "First directory"},
			store.Entry{ID: "second", Kind: store.Local, Name: "Second directory"},
			store.Entry{ID: "remote", Kind: store.Host, Name: "Server", Host: "example.test"},
		),
		workspace: workspaceState{
			sidebar: 270,
			tabs:    []*session{general, first, second, remote}, active: first,
		},
	}
	view := ui.NewTester(app.view, 800, 530)
	visible := func(label string, want bool) {
		t.Helper()
		if _, found := view.Find(label); found != want {
			t.Errorf("%q visible = %v, want %v", label, found, want)
		}
	}
	divider, dividerFound := view.Find("Divider")
	firstTab, firstTabFound := view.Find("General shell")
	if !dividerFound || !firstTabFound || firstTab.X != divider.X+divider.W {
		t.Fatalf("terminal tabs must start at the content edge: divider=%+v, tab=%+v", divider, firstTab)
	}
	view.Key(ui.Super|ui.Shift, ui.KeyL)
	visible("搜索连接", false)
	visible("First directory", true)
	visible("First shell", true)
	visible("Second shell", false)
	visible("Server", false)

	railTab, railFound := view.Find("终端")
	shellTab, shellFound := view.Find("First shell")
	if !railFound || !shellFound || railTab.Y < 32 || railTab.Y > 44 || shellTab.Y < 0 || shellTab.Y+shellTab.H > 32 {
		t.Fatalf("project rail must start below the header and terminal tabs must fit inside it: rail=%+v, terminal=%+v", railTab, shellTab)
	}
	img := view.Image()
	border := lightPalette.chrome.Border
	wantBorder := color.RGBA{R: border.R, G: border.G, B: border.B, A: border.A}
	for _, divider := range []struct {
		name string
		x, y int
	}{
		{"window header", 400, 32},
		{"project rail", 54, 500},
	} {
		if got := img.RGBAAt(divider.x, divider.y); got != wantBorder {
			t.Errorf("%s divider has color %v, want %v", divider.name, got, wantBorder)
		}
	}
	console := lightPalette.console.Background
	if got := img.RGBAAt(400, 500); got != (color.RGBA{R: console.R, G: console.G, B: console.B, A: console.A}) {
		t.Errorf("terminal background must extend to the bottom of the project view, got %v", got)
	}

	checkTileColor := func(label string, want ui.Color) {
		t.Helper()
		r, ok := view.Find(label)
		if !ok {
			t.Fatalf("missing project tab %q", label)
		}
		got := view.Image().RGBAAt(int(r.X+8), int(r.Y+8))
		if got != (color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}) {
			t.Errorf("%q background = %v, want %v", label, got, want)
		}
	}
	checkTileColor("First directory", lightPalette.chrome.Selection)
	if r, ok := view.Find("Second directory"); ok {
		view.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	checkTileColor("Second directory", lightPalette.chrome.SurfaceHover)
	for i := 0; i < 10 && !view.Focused("Second directory"); i++ {
		view.Key(0, ui.KeyTab)
	}
	if !view.Focused("Second directory") {
		t.Fatal("project tab is not reachable by keyboard")
	}
	view.Key(0, ui.KeyEnter)
	visible("First shell", false)
	visible("Second shell", true)
	if app.workspace.active != second {
		t.Fatal("switching directories did not restore the existing session")
	}
	click(t, view, "关闭 Second shell")
	if app.workspace.active != nil || app.workspace.projectID != "second" || len(app.workspace.tabs) != 3 {
		t.Fatal("closing a project's last tab changed projects or closed another session")
	}
	click(t, view, "添加项目")
	if err := view.ChooseMenuItem("添加本地工作目录…"); err != nil {
		t.Fatal(err)
	}
	if app.modals.editor == nil || app.modals.editor.entry.Kind != store.Local || !app.modals.editor.addToProjects {
		t.Fatal("adding a local directory did not open the project form")
	}
	click(t, view, "取消")
	click(t, view, "添加项目")
	if err := view.ChooseMenuItem("新建连接配置…"); err != nil {
		t.Fatal(err)
	}
	if app.modals.editor == nil || app.modals.editor.entry.Kind != store.Host || !app.modals.editor.entry.InProjects {
		t.Fatal("creating an SSH configuration did not open the project form")
	}
	click(t, view, "取消")
	click(t, view, "添加项目")
	if err := view.ChooseMenuItem("添加已有连接配置", "Server · example.test"); err != nil {
		t.Fatal(err)
	}
	visible("Server", true)
	visible("Remote shell", true)
	if app.workspace.active != remote {
		t.Fatal("adding an existing configuration did not restore its session")
	}
	entries, err := store.LoadEntries(app.tree.storePath)
	if err != nil || len(entries) != 3 || !entries[2].InProjects {
		t.Fatalf("joining an existing configuration was not saved: %+v, %v", entries, err)
	}
	if err := view.RightClick("Server"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("编辑配置"); err != nil {
		t.Fatal(err)
	}
	click(t, view, "项目页签")
	tabTo(t, view, "项目页签文字")
	view.Type("Deploy")
	view.Key(0, ui.KeyTab)
	if !view.Focused("项目图标") {
		t.Fatal("project icon field does not follow the title field")
	}
	view.Type("🚀")
	click(t, view, "保存")
	visible("Deploy", true)
	visible("🚀", true)
	visible("Remote shell", true)
	entries, err = store.LoadEntries(app.tree.storePath)
	if err != nil || len(entries) != 3 || entries[2].Name != "Server" || entries[2].ProjectTitle != "Deploy" || entries[2].ProjectIcon != "🚀" {
		t.Fatalf("project appearance was not saved separately from the connection name: %+v, %v", entries, err)
	}
	click(t, view, "First directory")
	if err := view.RightClick("First directory"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("关闭项目页签"); err != nil {
		t.Fatal(err)
	}
	visible("First directory", false)
	visible("First shell", true)
	if app.workspace.projectID != "" || app.workspace.active != first {
		t.Fatal("closing the project tab should keep its session active under Terminals")
	}
	entries, err = store.LoadEntries(app.tree.storePath)
	if err != nil || len(entries) != 3 || entries[0].ID != "first" || entries[0].IsProject() {
		t.Fatalf("closing the project tab should persist visibility and keep the directory: %+v, %v", entries, err)
	}
	click(t, view, "添加项目")
	if err := view.ChooseMenuItem("恢复本地工作目录", "First directory · "); err != nil {
		t.Fatal(err)
	}
	visible("First directory", true)
	if app.workspace.projectID != "first" || app.workspace.active != first || len(app.workspace.tabs) != 3 {
		t.Fatal("restoring the project tab should reuse its existing session")
	}
	click(t, view, "显示侧栏")
	visible("搜索连接", true)
	click(t, view, "搜索连接")
	view.Type("EXAMPLE.TEST")
	visible("Server", true)
	visible("First directory", false)
	visible("没有匹配的连接", false)
	view.Type("z")
	visible("Server", false)
	visible("没有匹配的连接", true)
	view.Key(0, ui.KeyBackspace)
	visible("Server", true)
	visible("General shell", true)
	visible("First shell", true)
	visible("Remote shell", true)
}

func TestProjectRailScrollKeepsSettingsVisible(t *testing.T) {
	var list []store.Entry
	for i := range 25 {
		name := fmt.Sprintf("Project %02d", i)
		list = append(list, store.Entry{ID: name, Kind: store.Local, Name: name})
	}
	app := &localTerm{
		tree:     newTestTreeState(t, "", list...),
		settings: settingsState{prefs: store.Preferences{ViewMode: viewModeProjects}},
	}
	view := ui.NewTester(app.view, 800, 530)
	settings, ok := view.Find("设置")
	if !ok || settings.X >= 54 || settings.Y+settings.H != 520 {
		t.Fatalf("settings should be in the project footer with bottom padding, got %+v", settings)
	}
	view.Scroll(26, 100, 0, 2000)
	if after, ok := view.Find("设置"); !ok || after != settings {
		t.Fatalf("settings moved while scrolling: before=%+v, after=%+v", settings, after)
	}
	add, ok := view.Find("添加项目")
	if !ok || add.Y < 32 || add.Y+add.H >= settings.Y {
		t.Fatalf("the add button should scroll into view above settings, got %+v", add)
	}
	click(t, view, "设置")
	if !app.settings.open {
		t.Fatal("settings did not open from the project footer")
	}
	title, titleFound := view.Find("系统设置")
	back, backFound := view.Find("返回")
	if !titleFound || !backFound || back.Y < 0 || back.Y+back.H > 32 || title.Y <= 32 {
		t.Fatalf("back button must sit in the header above the settings title: title=%+v, back=%+v", title, back)
	}
	x, y := back.X+back.W/2, back.Y+back.H/2
	checkBackBackground := func(state string) {
		t.Helper()
		frame := view.Image()
		background := frame.RGBAAt(int(back.X+back.W+2), int(y))
		for _, offset := range []int{0, 3} {
			if pixel := frame.RGBAAt(int(back.X)+offset, int(y)); pixel != background {
				t.Fatalf("back should have no button background or border while %s", state)
			}
		}
	}
	checkBackBackground("idle")
	view.Move(x, y)
	checkBackBackground("hovered")
	view.Press(x, y)
	checkBackBackground("pressed")
	view.Release(x, y)
	if app.settings.open || app.settings.prefs.ViewMode != viewModeProjects {
		t.Fatal("back did not return to the project view")
	}
	click(t, view, "设置")
	for i := 0; i < 10 && !view.Focused("返回"); i++ {
		view.Key(0, ui.KeyTab)
	}
	if !view.Focused("返回") {
		t.Fatal("back should remain reachable by keyboard")
	}
	view.Key(0, ui.KeyEnter)
	if app.settings.open || app.settings.prefs.ViewMode != viewModeProjects {
		t.Fatal("keyboard activation did not return to the project view")
	}
}

func TestMinimalModeUI(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	dir := t.TempDir()
	entries := []store.Entry{
		{ID: "ops", Kind: store.Category, Name: "运维"},
		{ID: "nested", Parent: "ops", Kind: store.Category, Name: "生产"},
		{ID: "prod", Parent: "nested", Kind: store.Host, Name: "生产机", Host: "prod.example.com"},
		{ID: "empty", Kind: store.Category, Name: "空分组"},
		{ID: "root-dir", Kind: store.Local, Name: "工作目录", Path: dir},
		{ID: "root-host", Kind: store.Host, Name: "开发机", Host: "dev.example.com"},
	}
	updates := make(chan func(), 4)
	app := &localTerm{
		workspace: workspaceState{sidebar: 270},
		tree:      newTestTreeState(t, "", entries...),
		settings:  settingsState{path: settingsPath},
		update:    func(fn func()) { updates <- fn },
	}
	view := ui.NewTester(app.view, 800, 530)

	click(t, view, "设置")
	if !view.HasText("布局") {
		t.Fatal("Appearance settings should show the Layout section")
	}
	click(t, view, "极简模式")
	if app.settings.prefs.ViewMode == viewModeMinimal {
		t.Fatal("choosing a layout should wait for Settings to be saved")
	}
	click(t, view, "保存")
	if app.settings.prefs.ViewMode != viewModeMinimal || app.settings.prefs.ViewMode == viewModeProjects {
		t.Fatal("saving the minimal layout did not enter minimal view")
	}
	if _, found := view.Find("搜索连接"); found {
		t.Fatal("sidebar should be hidden in minimal mode")
	}
	saved, err := store.LoadPreferences(settingsPath, defaultInterfaceSizeString())
	if err != nil || saved.ViewMode != viewModeMinimal {
		t.Fatalf("minimal mode was not persisted: %+v, err=%v", saved, err)
	}

	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("空分组"); err == nil {
		t.Fatal("empty category should be disabled in the new terminal menu")
	}
	if err := view.ChooseMenuItem("运维", "生产", "生产机"); err != nil {
		t.Fatalf("nested host was not reachable from the new terminal menu: %v", err)
	}
	if app.workspace.active == nil || app.workspace.active.entryID != "prod" || app.workspace.active.name != "生产机" {
		t.Fatalf("choosing a nested host did not launch its session: %+v", app.workspace.active)
	}

	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("工作目录"); err != nil {
		t.Fatalf("root local directory was not reachable from the new terminal menu: %v", err)
	}
	if app.workspace.active == nil || app.workspace.active.entryID != "root-dir" || app.workspace.active.name != "工作目录" {
		t.Fatalf("choosing a local directory did not launch its session: %+v", app.workspace.active)
	}

	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("设置…"); err != nil {
		t.Fatalf("settings should be accessible from the minimal mode menu: %v", err)
	}
	if !app.settings.open {
		t.Fatal("choosing settings from the minimal mode menu did not open settings")
	}
	click(t, view, "返回")
	if app.settings.open || app.settings.prefs.ViewMode != viewModeMinimal {
		t.Fatal("closing settings should return to minimal mode")
	}

	// Restoring preferences on startup should re-enter minimal mode.
	restored := &localTerm{
		workspace: workspaceState{sidebar: 270},
		tree:      newTestTreeState(t, "", entries...),
		settings:  settingsState{prefs: saved},
	}
	restored.restoreViewMode()
	if restored.settings.prefs.ViewMode != viewModeMinimal || restored.settings.prefs.ViewMode == viewModeProjects {
		t.Fatalf("restoreViewMode did not restore minimal mode: minimal=%v project=%v", restored.settings.prefs.ViewMode == viewModeMinimal, restored.settings.prefs.ViewMode == viewModeProjects)
	}

	// Switching back to project view and then to the sidebar should persist each mode.
	view.Key(ui.Super|ui.Shift, ui.KeyL)
	if app.currentViewMode() != viewModeSidebar {
		t.Fatal("cycling from minimal mode should show the sidebar view")
	}
	view.Key(ui.Super|ui.Shift, ui.KeyL)
	if app.settings.prefs.ViewMode != viewModeProjects || app.settings.prefs.ViewMode == viewModeMinimal {
		t.Fatal("cycling from the sidebar should enter project view")
	}
	if saved, err = store.LoadPreferences(settingsPath, defaultInterfaceSizeString()); err != nil || saved.ViewMode != viewModeProjects {
		t.Fatalf("project view mode was not persisted: %+v, err=%v", saved, err)
	}
	click(t, view, "显示侧栏")
	if app.settings.prefs.ViewMode == viewModeProjects || app.settings.prefs.ViewMode == viewModeMinimal || app.workspace.sidebarHidden {
		t.Fatal("clicking show sidebar should return to the connection tree")
	}
	if saved, err = store.LoadPreferences(settingsPath, defaultInterfaceSizeString()); err != nil || saved.ViewMode != viewModeSidebar {
		t.Fatalf("sidebar view mode was not persisted: %+v, err=%v", saved, err)
	}
	click(t, view, "新建终端菜单")
	if err := view.ChooseMenuItem("工作目录"); err == nil {
		t.Fatal("connection tree entries should only appear in the new terminal menu in minimal mode")
	}
}

func TestConnectionEditorSections(t *testing.T) {
	existing := store.Entry{
		ID: "remote", Kind: store.Host, Name: "Remote", Host: "example.test",
		ProxyJump: "bastion", ServerAliveInterval: 60,
	}
	app := &localTerm{
		tree:      newTestTreeState(t, "", existing),
		workspace: workspaceState{sidebar: 270},
	}
	view := ui.NewTester(app.view, 1080, 680)
	app.editEntry(existing.ID)
	view.Frame()
	if app.modals.editor.page != connectionGeneral || view.HasText("跳板机 ProxyJump") {
		t.Fatal("editing should start on general settings")
	}
	click(t, view, "网络代理")
	if app.modals.editor.page != connectionProxy || !view.HasText("跳板机 ProxyJump") ||
		app.modals.editor.entry.ProxyJump != "bastion" || app.modals.editor.keepAliveInput != "60" {
		t.Fatal("network proxy page should display existing SSH settings")
	}
	app.modals.editor.keepAliveInput = "not-a-number"
	click(t, view, "隧道配置")
	if !view.HasText("端口转发（每行一条）") || view.HasText("跳板机 ProxyJump") {
		t.Fatal("tunnel page should only show tunnel fields")
	}
	click(t, view, "保存")
	if app.modals.editor.page != connectionGeneral || app.modals.editor.error == "" {
		t.Fatal("invalid keep-alive should return to its page and show an error")
	}
	click(t, view, "取消")

	app.newEntry(store.Local, store.Entry{}, true)
	view.Frame()
	if view.HasText("隧道配置") || !view.HasText("启动命令") || !view.HasText("网络代理") {
		t.Fatal("local directory should show startup and proxy pages, without SSH tunnels")
	}
	app.modals.editor.entry.Name = "Local"
	app.modals.editor.entry.Path = t.TempDir()
	app.modals.editor.entry.ProxyURL = "file:///tmp/example"
	click(t, view, "保存")
	if app.modals.editor.page != connectionProxy || !view.HasText("代理地址（可选）") || app.modals.editor.error == "" {
		t.Fatal("invalid local proxy should return to its page and show an error")
	}
}

func TestLocalDirectoryDrag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connections.json")
	app := &localTerm{tree: newTestTreeState(t, path,
		store.Entry{ID: "a", Kind: store.Local, Name: "Parent folder"},
		store.Entry{ID: "b", Kind: store.Local, Name: "Child folder"},
		store.Entry{ID: "h", Kind: store.Host, Name: "Remote fixture"}),
		workspace: workspaceState{sidebar: 270}}
	view := ui.NewTester(app.view, 720, 530)
	parent, ok := view.Find("Parent folder")
	child, found := view.Find("Child folder")
	if !ok || !found {
		t.Fatal("missing directories")
	}
	view.Press(child.X+8, child.Y+child.H/2)
	view.Move(parent.X+8, parent.Y+parent.H/2)
	view.Release(parent.X+8, parent.Y+parent.H/2)
	if app.tree.byID("b").Parent != "a" {
		t.Fatal("missing parent")
	}
	*app.expansion("a") = false
	collapsed := ui.NewTester(app.view, 720, 530)
	if _, visible := collapsed.Find("Child folder"); visible {
		t.Fatal("child visible under collapsed directory")
	}
	if err := app.flushPersistence(); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadTree(path)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := saved.ByID("b"); e.Parent != "a" {
		t.Fatal("missing saved parent")
	}
	for _, drop := range []store.Drop{{Source: "a", Target: "b", Position: store.MoveInside}, {Source: "h", Target: "b", Position: store.MoveBefore}} {
		if _, _, ok := saved.Destination(drop); ok {
			t.Fatal("invalid move accepted")
		}
	}
}

func TestSSHIdentityRefreshAndOpenDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")

	var openedTarget string
	path := filepath.Join(t.TempDir(), "connections.json")
	app := &localTerm{
		tree:      newTestTreeState(t, path),
		workspace: workspaceState{sidebar: 270},
		openLocalPath: func(target string, line, col int) error {
			openedTarget = target
			return nil
		},
	}
	view := ui.NewTester(app.view, 1280, 800)

	click(t, view, "＋ 新建")
	click(t, view, "远程主机")

	// Initially ~/.ssh does not exist, so menu shows no keys.
	click(t, view, "从 ~/.ssh 选择")
	if got := view.Menu(); slices.Contains(got, "fresh_key") {
		t.Fatalf("unexpected key before file creation: %v", got)
	}
	// Clicking the button should create ~/.ssh and open it.
	click(t, view, "打开密钥目录")
	if openedTarget != sshDir {
		t.Fatalf("openedTarget = %q, want %q", openedTarget, sshDir)
	}
	if info, err := os.Stat(sshDir); err != nil || !info.IsDir() {
		t.Fatalf("expected ~/.ssh directory to be created, stat err = %v", err)
	}

	// Add a new private key while the modal is still open.
	if err := os.WriteFile(filepath.Join(sshDir, "fresh_key"), []byte("-----BEGIN OPENSSH PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reopening the menu immediately refreshes and lists the new key.
	click(t, view, "从 ~/.ssh 选择")
	if err := view.ChooseMenuItem("fresh_key"); err != nil {
		t.Fatalf("expected fresh_key in refreshed menu (got %v): %v", view.Menu(), err)
	}
	if app.modals.editor.entry.IdentityFile != "~/.ssh/fresh_key" {
		t.Fatalf("IdentityFile = %q, want ~/.ssh/fresh_key", app.modals.editor.entry.IdentityFile)
	}
}

func TestEntryModalSize(t *testing.T) {
	wSmall, hSmall := entryModalSize(store.Host, 1080, 650, 80)
	wLarge, hLarge := entryModalSize(store.Host, 1920, 1080, 80)
	if wLarge <= wSmall || hLarge <= hSmall {
		t.Fatalf("expected large screen modal (%v x %v) > small screen modal (%v x %v)", wLarge, hLarge, wSmall, hSmall)
	}
	if wLarge < 800 || hLarge < 550 {
		t.Fatalf("large screen modal too small: %v x %v", wLarge, hLarge)
	}
	wCat, _ := entryModalSize(store.Category, 1920, 1080, 80)
	if wCat != 480 {
		t.Fatalf("category modal width = %v, want 480", wCat)
	}
}

func TestOpenLocalDirectoryMenus(t *testing.T) {
	localDir := t.TempDir()
	var openedTarget string
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json"),
			store.Entry{ID: "local-1", Name: "WorkDir", Kind: store.Local, Path: localDir},
			store.Entry{ID: "host-1", Name: "RemoteHost", Kind: store.Host, Host: "example.com"},
		),
		workspace: workspaceState{sidebar: 270},
		openLocalPath: func(target string, line, col int) error {
			openedTarget = target
			return nil
		},
	}

	// Classic tree view: local entry shows and triggers "打开本地目录".
	app.settings.prefs.ViewMode = viewModeSidebar
	view := ui.NewTester(app.view, 1280, 800)
	if err := view.RightClick("WorkDir"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("打开本地目录"); err != nil {
		t.Fatalf("expected 打开本地目录 in local tree menu (got %v): %v", view.Menu(), err)
	}
	if openedTarget != localDir {
		t.Fatalf("tree openedTarget = %q, want %q", openedTarget, localDir)
	}

	// Classic tree view: host entry must not show "打开本地目录".
	if err := view.RightClick("RemoteHost"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(view.Menu(), "打开本地目录") {
		t.Fatalf("host tree menu should not contain 打开本地目录: %v", view.Menu())
	}

	// Projects rail: local project entry shows and triggers "打开本地目录".
	openedTarget = ""
	app.settings.prefs.ViewMode = viewModeProjects
	projView := ui.NewTester(app.view, 1280, 800)
	if err := projView.RightClick("WorkDir"); err != nil {
		t.Fatal(err)
	}
	if err := projView.ChooseMenuItem("打开本地目录"); err != nil {
		t.Fatalf("expected 打开本地目录 in project rail menu (got %v): %v", projView.Menu(), err)
	}
	if openedTarget != localDir {
		t.Fatalf("project rail openedTarget = %q, want %q", openedTarget, localDir)
	}

	// Terminal menu: local session opens resolved directory; host session omits item.
	localSess := &session{
		name:        "WorkDir",
		kind:        store.Local,
		launchEntry: store.Entry{Kind: store.Local, Path: localDir},
	}
	hostSess := &session{
		name:        "RemoteHost",
		kind:        store.Host,
		launchEntry: store.Entry{Kind: store.Host, Host: "example.com"},
	}
	if got := app.localTerminalDir(localSess); got != localDir {
		t.Fatalf("localTerminalDir(local) = %q, want %q", got, localDir)
	}
	if got := app.localTerminalDir(hostSess); got != "" {
		t.Fatalf("localTerminalDir(host) = %q, want empty", got)
	}
}
