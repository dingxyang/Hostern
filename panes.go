package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type splitAxis uint8

const (
	splitNone splitAxis = iota
	splitHorizontal
	splitVertical
)

type paneNode struct {
	id           string
	axis         splitAxis
	size         float32
	first        *paneNode
	second       *paneNode
	term         *terminal.Terminal
	files        *fileSession
	view         ui.Handle
	lastBounds   ui.Rect
	launchEntry  store.Entry
	initialSize  herdr.InitialSize
	createdMS    uint64
	herdrAddress string
	startError   string
	reconnecting bool
	zoomDelta    float32
	oscStatus    *terminal.ProgramStatus
	resumeArgv   []string
	resumeCWD    string
	dropUpload   *sshDropUpload
}

func (a *localTerm) focusActiveTerminal() {
	s := a.workspace.active
	if s == nil {
		return
	}
	a.workspace.focusTab = true
	if s.isTerminal() {
		if node := s.activePaneNode(); node != nil && node.files == nil {
			node.view.Focus()
		}
	}
}

func (a *localTerm) terminalFocused(c *ui.Context) bool {
	if c == nil {
		return false
	}
	for _, s := range a.workspace.tabs {
		if s == nil || s.files != nil || s.rootPane == nil {
			continue
		}
		for _, leaf := range s.rootPane.leaves() {
			if leaf.files == nil && leaf.view.FocusWithin(c) {
				return true
			}
		}
	}
	return false
}

func newLeafPane(e store.Entry, term *terminal.Terminal) *paneNode {
	return &paneNode{
		id:          rand.Text(),
		launchEntry: e,
		term:        term,
	}
}

func newFileLeafPane(e store.Entry, files *fileSession) *paneNode {
	return &paneNode{
		id:          rand.Text(),
		launchEntry: e,
		files:       files,
	}
}

func (n *paneNode) isLeaf() bool {
	return n == nil || n.axis == splitNone
}

func (n *paneNode) leaves() []*paneNode {
	if n == nil {
		return nil
	}
	if n.isLeaf() {
		return []*paneNode{n}
	}
	out := n.first.leaves()
	return append(out, n.second.leaves()...)
}

func (n *paneNode) contains(target *paneNode) bool {
	if n == nil || target == nil {
		return false
	}
	if n == target {
		return true
	}
	if n.isLeaf() {
		return false
	}
	return n.first.contains(target) || n.second.contains(target)
}

func (n *paneNode) replace(target, replacement *paneNode) bool {
	if n == nil || n.isLeaf() {
		return false
	}
	if n.first == target {
		n.first = replacement
		return true
	}
	if n.second == target {
		n.second = replacement
		return true
	}
	return n.first.replace(target, replacement) || n.second.replace(target, replacement)
}

func (n *paneNode) removeLeaf(target *paneNode) (*paneNode, bool) {
	if n == nil || target == nil {
		return n, false
	}
	if n == target {
		return nil, true
	}
	if n.isLeaf() {
		return n, false
	}
	if n.first == target {
		return n.second, true
	}
	if n.second == target {
		return n.first, true
	}
	if next, ok := n.first.removeLeaf(target); ok {
		n.first = next
		return n, true
	}
	if next, ok := n.second.removeLeaf(target); ok {
		n.second = next
		return n, true
	}
	return n, false
}

func (s *session) ensureRootPane() *paneNode {
	if s.rootPane == nil {
		s.rootPane = newLeafPane(s.launchEntry, s.term)
		s.activePane = s.rootPane
	} else if s.rootPane.isLeaf() && s.rootPane.files == nil && s.rootPane.term == nil && s.term != nil {
		s.rootPane.term = s.term
	}
	if s.activePane == nil || !s.rootPane.contains(s.activePane) {
		leaves := s.rootPane.leaves()
		if len(leaves) > 0 {
			s.activePane = leaves[0]
		}
	}
	return s.rootPane
}

func (s *session) isTerminal() bool {
	return s.files == nil && s.preview == nil
}

func (s *session) hasOpenFileForm() bool {
	if s == nil {
		return false
	}
	if s.files != nil && s.files.form != nil && s.files.form.open {
		return true
	}
	if s.rootPane != nil {
		for _, leaf := range s.rootPane.leaves() {
			if leaf.files != nil && leaf.files.form != nil && leaf.files.form.open {
				return true
			}
		}
	}
	return false
}

func (s *session) activePaneNode() *paneNode {
	s.ensureRootPane()
	return s.activePane
}

func (s *session) activeTerm() *terminal.Terminal {
	if p := s.activePaneNode(); p != nil {
		if p.files != nil {
			return nil
		}
		if p.term != nil {
			return p.term
		}
	}
	return s.term
}

func (s *session) setActivePane(node *paneNode) {
	if node == nil || !node.isLeaf() {
		return
	}
	s.activePane = node
	if node.files != nil {
		s.term = nil
	} else {
		s.term = node.term
	}
}

func (s *session) allTerminals() []*terminal.Terminal {
	if s.rootPane == nil {
		if s.term != nil {
			return []*terminal.Terminal{s.term}
		}
		return nil
	}
	var out []*terminal.Terminal
	for _, leaf := range s.rootPane.leaves() {
		if leaf.term != nil {
			out = append(out, leaf.term)
		}
	}
	if len(out) == 0 && s.term != nil {
		out = append(out, s.term)
	}
	return out
}

func (s *session) paneCount() int {
	if s.rootPane == nil {
		return 1
	}
	return len(s.rootPane.leaves())
}

func (s *session) herdrAddresses() []string {
	if s == nil || !s.isTerminal() || s.rootPane == nil {
		return nil
	}
	var addrs []string
	for _, leaf := range s.rootPane.leaves() {
		if leaf.herdrAddress != "" && !slices.Contains(addrs, leaf.herdrAddress) {
			addrs = append(addrs, leaf.herdrAddress)
		}
	}
	return addrs
}

func (s *session) isHerdrBacked() bool {
	return len(s.herdrAddresses()) > 0
}

func (s *session) hasRunningProcess() bool {
	for _, t := range s.allTerminals() {
		select {
		case <-t.Done():
		default:
			return true
		}
	}
	return false
}

func (s *session) hasNonPersistentRunningProcess() bool {
	if s == nil || !s.isTerminal() {
		return false
	}
	if s.rootPane == nil {
		return s.hasRunningProcess()
	}
	for _, leaf := range s.rootPane.leaves() {
		if leaf.files != nil || leaf.term == nil || leaf.herdrAddress != "" {
			continue
		}
		select {
		case <-leaf.term.Done():
		default:
			return true
		}
	}
	return false
}

func (a *localTerm) hasAnyRunningSession() bool {
	for _, s := range a.workspace.tabs {
		if s.hasRunningProcess() {
			return true
		}
	}
	return false
}

func (a *localTerm) hasAnyNonPersistentRunningSession() bool {
	for _, s := range a.workspace.tabs {
		if s.hasNonPersistentRunningProcess() {
			return true
		}
	}
	return false
}

func (a *localTerm) sessionHostEntry(s *session, pane *paneNode) (store.Entry, bool) {
	if s == nil {
		return store.Entry{}, false
	}
	if pane != nil && pane.launchEntry.Kind == store.Host && pane.launchEntry.Host != "" {
		return pane.launchEntry, true
	}
	if s.launchEntry.Kind == store.Host && s.launchEntry.Host != "" {
		return s.launchEntry, true
	}
	if pane != nil && pane.launchEntry.ID != "" {
		if e := a.tree.byID(pane.launchEntry.ID); e.Kind == store.Host && e.Host != "" {
			return e, true
		}
	}
	if s.entryID != "" {
		if e := a.tree.byID(s.entryID); e.Kind == store.Host && e.Host != "" {
			return e, true
		}
	}
	return store.Entry{}, false
}

func (a *localTerm) defaultSplitSize(target *paneNode, axis splitAxis, forSFTP bool) float32 {
	if target != nil {
		if axis == splitVertical && target.lastBounds.H >= 240 {
			return target.lastBounds.H * 0.5
		}
		if axis == splitHorizontal && target.lastBounds.W >= 360 {
			ratio := float32(0.5)
			if forSFTP {
				ratio = 0.48
			}
			return target.lastBounds.W * ratio
		}
	}
	if forSFTP && a.workspace.windowW > 0 && a.workspace.windowH > 0 {
		if axis == splitVertical {
			availH := a.workspace.windowH - 36
			if availH >= 420 {
				return max(200, availH*0.52)
			}
		} else {
			availW := a.workspace.windowW
			if a.currentViewMode() == viewModeSidebar && !a.workspace.sidebarHidden {
				availW -= a.workspace.sidebar
			} else if a.currentViewMode() == viewModeProjects {
				availW -= 55
			}
			if availW >= 600 {
				return max(320, availW*0.48)
			}
		}
	}
	if axis == splitVertical {
		return 240
	}
	return 360
}

func (a *localTerm) splitActiveTab(axis splitAxis) {
	s := a.workspace.active
	if s == nil || !s.isTerminal() {
		return
	}
	root := s.ensureRootPane()
	target := s.activePaneNode()
	if target == nil {
		return
	}
	entry := target.launchEntry
	if target.files != nil && s.launchEntry.Kind != "" {
		entry = s.launchEntry
	}
	if entry.Kind == "" {
		entry = s.launchEntry
	}
	if entry.Kind == store.Local && target.files == nil && target.term != nil {
		if dir := target.term.ProcessDir(); dir != "" && store.CheckDirectory(dir) == nil {
			entry.Path = dir
		}
		entry.StartupCommand = ""
	}
	if entry.Kind == "" {
		return
	}
	newLeaf := newLeafPane(entry, nil)
	newLeaf.initialSize = a.estimatedGrid()
	if target.files == nil && target.term != nil {
		newLeaf.initialSize.Cols, newLeaf.initialSize.Rows = target.term.Size()
	}
	if axis == splitVertical {
		newLeaf.initialSize.Rows = max(1, newLeaf.initialSize.Rows/2)
	} else {
		newLeaf.initialSize.Cols = max(1, newLeaf.initialSize.Cols/2)
	}
	defaultSize := a.defaultSplitSize(target, axis, false)
	parent := &paneNode{
		id:     rand.Text(),
		axis:   axis,
		size:   defaultSize,
		first:  target,
		second: newLeaf,
	}
	if root == target {
		s.rootPane = parent
	} else {
		root.replace(target, parent)
	}
	s.zoomedPane = nil
	s.setActivePane(newLeaf)
	a.focusActiveTerminal()

	launch := a.terminalLaunch()
	theme := launch.theme
	a.runTask(func() func() {
		term, info, err := a.newTerminalFor(entry, s, newLeaf, launch)
		return func() {
			if !slices.Contains(a.workspace.tabs, s) || !s.rootPane.contains(newLeaf) {
				if term != nil {
					_ = term.Close()
				}
				return
			}
			if err != nil {
				a.closePaneNode(s, newLeaf)
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					fmt.Sprintf(a.tr("无法分屏打开 %s：%s", "Could not split %s: %s"), entry.Name, a.formatError(err)))
				return
			}
			newLeaf.herdrAddress, newLeaf.createdMS = info.Address, info.CreatedMS
			newLeaf.term = term
			if s.activePane == newLeaf {
				s.term = term
				if a.workspace.active == s && !a.hasOpenModal() {
					a.focusActiveTerminal()
				}
			}
			a.applyTerminalPrefsTo(term, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
		}
	})
}

func (a *localTerm) splitTabWithSFTP(s *session, axis splitAxis) {
	if s == nil || !s.isTerminal() {
		return
	}
	target := s.activePaneNode()
	remoteDir := ""
	if target != nil {
		if target.files != nil && validRemoteDirectory(target.files.remote.Dir) {
			remoteDir = target.files.remote.Dir
		} else if target.files == nil && target.term != nil {
			if dir := target.term.Dir(); validRemoteDirectory(dir) {
				remoteDir = dir
			}
		}
	}
	a.splitTabWithSFTPAt(s, axis, remoteDir)
}

func (a *localTerm) splitTabWithSFTPAt(s *session, axis splitAxis, remoteDir string) {
	if s == nil || !s.isTerminal() {
		return
	}
	root := s.ensureRootPane()
	target := s.activePaneNode()
	if target == nil {
		return
	}
	entry, ok := a.sessionHostEntry(s, target)
	if !ok {
		return
	}
	entry.StartupCommand = ""
	entry, err := entry.Validated()
	if err != nil {
		a.fileLaunchError(err)
		return
	}
	master, releaseMaster, err := a.acquireMaster(entry)
	if err != nil {
		a.fileLaunchError(err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &fileSession{
		ctx:           ctx,
		cancel:        cancel,
		releaseMaster: releaseMaster,
		entryID:       entry.ID,
		launchEntry:   entry,
		socket:        master.socket,
		initialRemote: remoteDir,
	}
	availW, availH := target.lastBounds.W, target.lastBounds.H
	if availW <= 0 && a.workspace.windowW > 0 {
		availW = a.workspace.windowW
		if a.currentViewMode() == viewModeSidebar && !a.workspace.sidebarHidden {
			availW -= a.workspace.sidebar
		} else if a.currentViewMode() == viewModeProjects {
			availW -= 55
		}
	}
	if availH <= 0 && a.workspace.windowH > 0 {
		availH = a.workspace.windowH - 36
	}
	splitSize := a.defaultSplitSize(target, axis, true)
	newLeaf := newFileLeafPane(entry, f)
	if axis == splitVertical {
		newLeaf.lastBounds = ui.Rect{W: max(0, availW), H: max(0, availH-splitSize)}
	} else {
		newLeaf.lastBounds = ui.Rect{W: max(0, availW-splitSize), H: max(0, availH)}
	}
	parent := &paneNode{
		id:     rand.Text(),
		axis:   axis,
		size:   splitSize,
		first:  target,
		second: newLeaf,
	}
	if root == target {
		s.rootPane = parent
	} else {
		root.replace(target, parent)
	}
	s.zoomedPane = nil
	s.setActivePane(newLeaf)
	a.workspace.focusTab = true

	launch := a.terminalLaunch()
	theme := launch.theme
	a.runTask(func() func() {
		term, err := terminal.New(terminal.Options{
			Theme:      theme,
			Font:       launch.font,
			Scrollback: -1,
			Command:    entry.SFTPMasterCommand(f.socket),
		})
		return func() {
			if !slices.Contains(a.workspace.tabs, s) || s.rootPane == nil || !s.rootPane.contains(newLeaf) || f.ctx.Err() != nil {
				if term != nil {
					_ = term.Close()
				}
				f.close()
				return
			}
			if err != nil {
				a.closePaneNode(s, newLeaf)
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					fmt.Sprintf(a.tr("无法打开 SFTP（%s）：%s", "Could not open SFTP (%s): %s"), entry.Name, a.formatError(err)))
				return
			}
			newLeaf.term = term
			a.applyTerminalPrefsTo(term, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
			a.connectFileSession(s, f, term, entry.Host)
		}
	})
}

func (a *localTerm) closePaneNode(s *session, target *paneNode) {
	if s == nil || target == nil {
		return
	}
	if s.paneCount() <= 1 {
		a.requestCloseTab(s)
		return
	}
	nextRoot, removed := s.rootPane.removeLeaf(target)
	if !removed {
		return
	}
	s.rootPane = nextRoot
	if s.zoomedPane == target || s.paneCount() <= 1 {
		s.zoomedPane = nil
	}
	wasHerdr := target.herdrAddress != ""
	if target.dropUpload != nil {
		target.dropUpload.cancelUpload()
		target.dropUpload = nil
	}
	if target.files != nil {
		target.files.close()
		target.files = nil
	}
	if target.term != nil {
		_ = target.term.Close()
		target.term = nil
	}
	if wasHerdr {
		a.refreshHerdrState()
	}
	if s.activePane == target {
		leaves := s.rootPane.leaves()
		if len(leaves) > 0 {
			s.setActivePane(leaves[len(leaves)-1])
		}
	}
	if s.searchOpen && s.activeTerm() == nil {
		a.closeTerminalSearch(s)
		return
	}
	a.focusActiveTerminal()
}

func (a *localTerm) reconnectPane(s *session, node *paneNode) {
	if s == nil || node == nil || node.files != nil || node.reconnecting || node.term == nil {
		return
	}
	select {
	case <-node.term.Done():
	default:
		return
	}
	entry := node.launchEntry
	if entry.Kind == "" {
		entry = s.launchEntry
	}
	if entry.Kind == "" {
		return
	}
	node.initialSize.Cols, node.initialSize.Rows = node.term.Size()
	oldTerm := node.term
	node.reconnecting = true
	launch := a.terminalLaunch()
	theme := launch.theme
	a.runTask(func() func() {
		term, info, err := a.newTerminalFor(entry, s, node, launch)
		return func() {
			node.reconnecting = false
			if !slices.Contains(a.workspace.tabs, s) || (s.rootPane != nil && !s.rootPane.contains(node)) {
				if term != nil {
					_ = term.Close()
				}
				return
			}
			if err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					fmt.Sprintf(a.tr("无法重新连接 %s：%s", "Could not reconnect %s: %s"), entry.Name, a.formatError(err)))
				return
			}
			node.herdrAddress, node.createdMS = info.Address, info.CreatedMS
			node.term = term
			if s.activePane == node || s.rootPane == node {
				s.term = term
			}
			_ = oldTerm.Close()
			a.applyPaneTerminalPrefs(node, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
			if a.workspace.active == s && s.activePane == node && !a.hasOpenModal() {
				a.focusActiveTerminal()
			}
		}
	})
}

func (a *localTerm) duplicateTab(s *session) {
	if s == nil || s.preview != nil {
		return
	}
	if s.files != nil {
		if s.files.localOnly {
			a.launchLocalFiles(s.files.local.Dir, s.entryID)
		} else if e := a.tree.byID(s.entryID); e.Kind == store.Host {
			a.launchSFTP(e)
		}
		return
	}
	entry := s.launchEntry
	if p := s.activePaneNode(); p != nil && p.files == nil && p.launchEntry.Kind != "" {
		entry = p.launchEntry
	} else if entry.Kind == "" && p != nil && p.launchEntry.Kind != "" {
		entry = p.launchEntry
	}
	if entry.Kind == "" && s.entryID != "" {
		entry = a.tree.byID(s.entryID)
	}
	if entry.Kind == store.Local {
		if term := s.activeTerm(); term != nil {
			if dir := term.ProcessDir(); dir != "" && store.CheckDirectory(dir) == nil {
				entry.Path = dir
			}
		}
		entry.StartupCommand = ""
	}
	if entry.Kind == "" {
		return
	}
	a.launch(entry)
}

func (a *localTerm) renderPaneNode(c *ui.Context, s *session, node *paneNode) {
	if node == nil {
		return
	}
	if !node.isLeaf() {
		key := c.Key(node.id)
		first := func() { a.renderPaneNode(key.Key("first"), s, node.first) }
		second := func() { a.renderPaneNode(key.Key("second"), s, node.second) }
		if node.axis == splitVertical {
			ui.SplitVertical(key, &node.size, first, second).Fill()
		} else {
			ui.Split(key, &node.size, first, second).Fill()
		}
		return
	}

	key := c.Key(node.id)
	isActivePane := s.activePane == node
	multiPane := s.paneCount() > 1

	box := ui.Column(key).Fill().MinHeight(0).MinWidth(0)
	broadcasting := a.isPaneBroadcasting(node)
	if broadcasting {
		box.Border(1, broadcastAccentColor).DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 2.5}, broadcastAccentColor, 0)
		})
	} else if multiPane && isActivePane {
		theme := c.Theme()
		box.Border(1, theme.Focus).DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 2}, theme.Focus, 0)
		})
	}
	node.lastBounds = box.Bounds()
	if node.files != nil {
		if (!a.workspace.focusTab && box.FocusWithin()) || box.Pressed() {
			s.setActivePane(node)
		}
		box.Children(func() {
			a.fileBrowserNode(key.Key("files"), s, node)
		})
		return
	}
	box.Children(func() {
		if node.term == nil {
			if node.startError != "" {
				ui.Text(key, a.tr("终端启动失败", "Terminal failed to start")).Margin(12)
				ui.Row(key).Gap(8).Margin(12).Children(func() {
					ui.Button(key, a.tr("重试", "Retry")).OnClick(func() { a.startRestoredPane(s, node) })
					ui.Button(key, a.tr("关闭分屏", "Close pane")).OnClick(func() { a.closePaneNode(s, node) })
				})
				ui.Text(key, node.startError).TextColor(c.Theme().TextMuted).Margin(12)
				return
			}
			ui.Text(key, a.tr("正在启动终端…", "Starting terminal…")).TextColor(c.Theme().TextMuted).Margin(12)
			return
		}
		a.bindPaneBroadcastHook(node)
		view := terminal.ViewWithMenu(key.Key(node.term), node.term, a.tr, func(m *ui.Menu, selection string) {
			s.setActivePane(node)
			a.terminalMenu(c, m, s, selection)
		}).Grow(1).MinHeight(0).Bind(&node.view)
		if node.term == nil || s.rootPane == nil || !s.rootPane.contains(node) {
			return
		}
		if dropped := box.DroppedFiles(); len(dropped) > 0 {
			a.handleTerminalFileDrop(s, node, dropped)
		} else if dropped := view.DroppedFiles(); len(dropped) > 0 {
			a.handleTerminalFileDrop(s, node, dropped)
		}
		if (!a.workspace.focusTab && view.Focused()) || view.Pressed() {
			s.setActivePane(node)
		}
		if isActivePane && a.workspace.focusTab {
			node.view.Focus()
			a.workspace.focusTab = false
		}
		a.renderPaneDropBanner(key, node)
		select {
		case <-node.term.Done():
			ui.Row(key).AlignItems(ui.Center).Gap(10).Padding(6, 12).Background(c.Theme().Surface).FillWidth().Shrink(0).Children(func() {
				status := a.tr("会话已结束 · 退出码 ", "Session ended · exit code ") + strconv.Itoa(node.term.ExitCode())
				btnLabel := a.tr("重新运行", "Rerun")
				if node.launchEntry.Kind == store.Host || s.kind == store.Host {
					status = a.tr("SSH 会话已结束 · 按 Enter 重连", "SSH session ended · Press Enter to reconnect")
					btnLabel = a.tr("重新连接", "Reconnect")
					if node.reconnecting {
						status = a.tr("正在重新连接 SSH…", "Reconnecting SSH…")
					}
				} else if node.reconnecting {
					status = a.tr("正在重启终端…", "Restarting terminal…")
				}
				ui.Text(key, status).
					FontSize(11).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
				if node.launchEntry.Kind != "" || s.launchEntry.Kind != "" {
					ui.Button(key, btnLabel).Disabled(node.reconnecting).OnClick(func() {
						a.reconnectPane(s, node)
					})
				}
			})
		default:
		}
	})
}

func (a *localTerm) applyPaneTerminalPrefs(node *paneNode, p store.Preferences) {
	if node == nil || node.term == nil {
		return
	}
	a.applyTerminalPrefsTo(node.term, p)
	if node.zoomDelta != 0 {
		font := terminalFontFor(p)
		font.Size = max(8, min(36, font.Size+node.zoomDelta))
		node.term.SetFont(font)
	}
}

func (a *localTerm) zoomActiveTerminal(delta float32) {
	s := a.workspace.active
	if s == nil || !s.isTerminal() {
		return
	}
	node := s.activePaneNode()
	if node == nil || node.files != nil || node.term == nil {
		return
	}
	if delta == 0 {
		node.zoomDelta = 0
	} else {
		base := terminalFontFor(a.settings.prefs).Size
		next := max(8, min(36, base+node.zoomDelta+delta))
		node.zoomDelta = next - base
	}
	a.applyPaneTerminalPrefs(node, a.settings.prefs)
}

func (a *localTerm) toggleZoomActivePane() {
	s := a.workspace.active
	if s == nil || !s.isTerminal() || s.paneCount() <= 1 {
		return
	}
	active := s.activePaneNode()
	if active == nil {
		return
	}
	if s.zoomedPane == active {
		s.zoomedPane = nil
	} else {
		s.zoomedPane = active
	}
	a.focusActiveTerminal()
}

func (a *localTerm) cycleActivePane(delta int) {
	s := a.workspace.active
	if s == nil || !s.isTerminal() || s.rootPane == nil {
		return
	}
	leaves := s.rootPane.leaves()
	if len(leaves) <= 1 {
		return
	}
	s.zoomedPane = nil
	cur := slices.Index(leaves, s.activePaneNode())
	if cur < 0 {
		cur = 0
	}
	next := (cur + delta + len(leaves)) % len(leaves)
	s.setActivePane(leaves[next])
	a.focusActiveTerminal()
}

func (a *localTerm) focusAdjacentPane(dx, dy int) {
	s := a.workspace.active
	if s == nil || !s.isTerminal() || s.rootPane == nil {
		return
	}
	leaves := s.rootPane.leaves()
	if len(leaves) <= 1 {
		return
	}
	current := s.activePaneNode()
	if current == nil {
		return
	}
	if s.zoomedPane != nil {
		if dx < 0 || dy < 0 {
			a.cycleActivePane(-1)
		} else {
			a.cycleActivePane(1)
		}
		return
	}
	cb := current.lastBounds
	if cb.W <= 0 || cb.H <= 0 {
		if dx < 0 || dy < 0 {
			a.cycleActivePane(-1)
		} else {
			a.cycleActivePane(1)
		}
		return
	}
	cx, cy := cb.X+cb.W/2, cb.Y+cb.H/2
	var best *paneNode
	bestScore := float32(1e18)
	for _, cand := range leaves {
		if cand == current {
			continue
		}
		b := cand.lastBounds
		if b.W <= 0 || b.H <= 0 {
			continue
		}
		tx, ty := b.X+b.W/2, b.Y+b.H/2
		var primary, ortho float32
		switch {
		case dx < 0:
			primary = cx - (b.X + b.W)
			if tx >= cx {
				continue
			}
			ortho = absFloat32(ty - cy)
		case dx > 0:
			primary = b.X - cx
			if tx <= cx {
				continue
			}
			ortho = absFloat32(ty - cy)
		case dy < 0:
			primary = cy - (b.Y + b.H)
			if ty >= cy {
				continue
			}
			ortho = absFloat32(tx - cx)
		case dy > 0:
			primary = b.Y - cy
			if ty <= cy {
				continue
			}
			ortho = absFloat32(tx - cx)
		}
		if primary < 0 {
			primary = 0
		}
		score := primary + ortho*2.5
		if score < bestScore {
			bestScore = score
			best = cand
		}
	}
	if best != nil {
		s.setActivePane(best)
		a.focusActiveTerminal()
	}
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func (a *localTerm) openTerminalSearch() {
	s := a.workspace.active
	if s == nil || !s.isTerminal() || s.activeTerm() == nil {
		return
	}
	s.searchOpen = true
	a.runTerminalSearch(s, false)
}

func (a *localTerm) closeTerminalSearch(s *session) {
	if s == nil {
		return
	}
	if s.searchTimer != nil {
		s.searchTimer.Stop()
	}
	s.searchTerm = nil
	s.searchOpen = false
	s.searchMatches = nil
	s.searchCurrent = 0
	s.searchErr = ""
	if term := s.activeTerm(); term != nil {
		term.SetSearchHighlight(nil, 0)
	}
	a.focusActiveTerminal()
}

func (a *localTerm) runTerminalSearch(s *session, jump bool) {
	term := s.activeTerm()
	if term == nil {
		return
	}
	s.searchTerm = term
	s.lastSearchQuery = s.searchQuery
	s.lastSearchRegex = s.searchRegex
	s.lastSearchCase = s.searchCaseSensitive
	if s.searchQuery == "" {
		s.searchMatches = nil
		s.searchCurrent = 0
		s.searchErr = ""
		term.SetSearchHighlight(nil, 0)
		return
	}
	matches, err := term.SearchWithOptions(s.searchQuery, s.searchRegex, s.searchCaseSensitive)
	if err != nil {
		s.searchErr = err.Error()
		s.searchMatches = nil
		s.searchCurrent = 0
		term.SetSearchHighlight(nil, 0)
		return
	}
	s.searchErr = ""
	s.searchMatches = matches
	if len(matches) == 0 {
		s.searchCurrent = 0
		term.SetSearchHighlight(nil, 0)
		return
	}
	if s.searchCurrent < 0 || s.searchCurrent >= len(matches) {
		s.searchCurrent = len(matches) - 1
	}
	term.SetSearchHighlight(matches, s.searchCurrent)
	if jump {
		term.ScrollToRow(matches[s.searchCurrent].Row)
	}
}

func (a *localTerm) renderTerminalSearch(c *ui.Context, s *session) {
	if !s.searchOpen {
		return
	}
	theme := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(6).Padding(4, 10).Background(theme.Surface).FillWidth().Shrink(0).Children(func() {
		bar := ui.FindBar(c, &s.searchOpen, &s.searchQuery, len(s.searchMatches), &s.searchCurrent).Grow(1).MinWidth(0)
		caseBtn := ui.Button(c, "Aa").Tooltip(a.tr("区分大小写", "Match case")).
			Selected(s.searchCaseSensitive).OnClick(func() {
			s.searchCaseSensitive = !s.searchCaseSensitive
		})
		if s.searchCaseSensitive {
			caseBtn.Background(theme.Selection).TextColor(theme.Text)
		}
		regexBtn := ui.Button(c, ".*").Tooltip(a.tr("正则表达式", "Regular expression")).
			Selected(s.searchRegex).OnClick(func() {
			s.searchRegex = !s.searchRegex
		})
		if s.searchRegex {
			regexBtn.Background(theme.Selection).TextColor(theme.Text)
		}
		if s.searchErr != "" {
			ui.Text(c, a.tr("正则无效", "Invalid regex")).FontSize(11).TextColor(theme.Danger).Tooltip(s.searchErr)
		}
		if !s.searchOpen {
			a.closeTerminalSearch(s)
			return
		}
		if s.searchQuery != s.lastSearchQuery ||
			s.searchRegex != s.lastSearchRegex ||
			s.searchCaseSensitive != s.lastSearchCase ||
			s.searchTerm != s.activeTerm() {
			if s.searchTimer != nil {
				s.searchTimer.Stop()
			}
			if s.searchTerm != nil {
				s.searchTerm.SetSearchHighlight(nil, 0)
			}
			s.searchCurrent, s.searchMatches, s.searchErr = 0, nil, ""
			term, query, regex, matchCase := s.activeTerm(), s.searchQuery, s.searchRegex, s.searchCaseSensitive
			s.searchTerm, s.lastSearchQuery, s.lastSearchRegex, s.lastSearchCase = term, query, regex, matchCase
			if a.update == nil || query == "" {
				a.runTerminalSearch(s, true)
			} else {
				s.searchTimer = time.AfterFunc(100*time.Millisecond, func() {
					a.update(func() {
						if s.searchOpen && s.searchQuery == query && s.searchRegex == regex &&
							s.searchCaseSensitive == matchCase && s.activeTerm() == term &&
							slices.Contains(a.workspace.tabs, s) {
							a.runTerminalSearch(s, true)
						}
					})
				})
			}
		} else if bar.Changed() && len(s.searchMatches) > 0 {
			if term := s.activeTerm(); term != nil {
				idx := max(0, min(s.searchCurrent, len(s.searchMatches)-1))
				s.searchCurrent = idx
				term.SetSearchHighlight(s.searchMatches, idx)
				term.ScrollToRow(s.searchMatches[idx].Row)
			}
		}
	})
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
}

func (a *localTerm) visibleTabs() []*session {
	if a.settings.prefs.ViewMode != viewModeProjects {
		return a.workspace.tabs
	}
	var out []*session
	for _, s := range a.workspace.tabs {
		if a.sessionProject(s) == a.workspace.projectID {
			out = append(out, s)
		}
	}
	return out
}

func (a *localTerm) activateVisibleTab(index int) {
	tabs := a.visibleTabs()
	if len(tabs) == 0 || index < 0 {
		return
	}
	if index >= len(tabs) {
		index = len(tabs) - 1
	}
	a.activate(tabs[index])
}

func (a *localTerm) cycleVisibleTab(delta int) {
	tabs := a.visibleTabs()
	if len(tabs) <= 1 {
		return
	}
	cur := slices.Index(tabs, a.workspace.active)
	if cur < 0 {
		a.activate(tabs[0])
		return
	}
	next := (cur + delta + len(tabs)) % len(tabs)
	a.activate(tabs[next])
}

type tabDrag struct {
	session *session
}

func (a *localTerm) reorderTab(source, target *session, after bool) {
	if source == nil || target == nil || source == target {
		return
	}
	// Keep pinned tabs grouped before unpinned tabs.
	if source.pinned != target.pinned {
		return
	}
	srcIdx := slices.Index(a.workspace.tabs, source)
	dstIdx := slices.Index(a.workspace.tabs, target)
	if srcIdx < 0 || dstIdx < 0 {
		return
	}
	insertAt := dstIdx
	if after {
		insertAt = dstIdx + 1
	}
	a.workspace.tabs = slices.Delete(a.workspace.tabs, srcIdx, srcIdx+1)
	if srcIdx < insertAt {
		insertAt--
	}
	a.workspace.tabs = slices.Insert(a.workspace.tabs, insertAt, source)
}

func (a *localTerm) requestCloseTab(s *session) {
	if s == nil {
		return
	}
	if a.settings.prefs.ConfirmCloseActive && s.hasNonPersistentRunningProcess() {
		a.modals.confirmCloseTab = s
		a.modals.confirmCloseOpen = true
		return
	}
	a.closeTab(s)
}

func (a *localTerm) confirmCloseSessionModal(c *ui.Context) {
	if a.modals.confirmQuit {
		ui.Modal(c, &a.modals.confirmQuit, func() {
			ui.Column(c).Width(340).Gap(12).Children(func() {
				ui.Text(c, a.tr("关闭窗口", "Close Window")).FontSize(interfaceTextSize(c, 17)).Bold()
				ui.Text(c, a.tr("当前仍有正在运行的终端会话，确定要关闭窗口吗？", "There are active terminal sessions still running. Close the window anyway?"))
				ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).AutoFocus().OnClick(func() { a.modals.confirmQuit = false })
					ui.Button(c, a.tr("关闭", "Close")).TextColor(c.Theme().Danger).OnClick(func() {
						a.modals.confirmQuit = false
						a.workspace.windowClosing = true
						if a.win != nil {
							a.win.Close()
						}
					})
				})
			})
		})
		return
	}
	if a.modals.confirmCloseOpen && a.modals.confirmCloseTab != nil {
		target := a.modals.confirmCloseTab
		ui.Modal(c, &a.modals.confirmCloseOpen, func() {
			ui.Column(c).Width(340).Gap(12).Children(func() {
				ui.Text(c, a.tr("关闭页签", "Close Tab")).FontSize(interfaceTextSize(c, 17)).Bold()
				ui.Text(c, fmt.Sprintf(a.tr("页签「%s」中的进程仍在运行，确定要关闭吗？", "The process in “%s” is still running. Close this tab anyway?"), target.name))
				ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).AutoFocus().OnClick(func() {
						a.modals.confirmCloseOpen = false
						a.modals.confirmCloseTab = nil
					})
					ui.Button(c, a.tr("关闭页签", "Close Tab")).TextColor(c.Theme().Danger).OnClick(func() {
						a.modals.confirmCloseOpen = false
						a.modals.confirmCloseTab = nil
						a.closeTab(target)
					})
				})
			})
		})
	}
}

func (a *localTerm) notifyTerminalEvent(s *session, title, body string, isBell bool) {
	if s == nil {
		return
	}
	mark := func() {
		isForeground := a.workspace.active == s && (a.win == nil || a.workspace.windowFocused)
		if !isForeground {
			if isBell {
				s.hasBell = true
			} else {
				s.hasNotification = true
			}
		}
		if !isBell && a.win != nil && mygo.NotificationsSupported() && !isForeground {
			notifTitle := strings.TrimSpace(title)
			if notifTitle == "" {
				notifTitle = s.name
			}
			_ = mygo.NewNotification(mygo.NotificationOptions{
				Title: notifTitle,
				Body:  body,
			}).Show()
		}
	}
	if a.update != nil {
		a.update(mark)
		return
	}
	mark()
}
