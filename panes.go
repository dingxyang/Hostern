package main

import (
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
	view         ui.Handle
	launchEntry  store.Entry
	initialSize  herdr.InitialSize
	createdMS    uint64
	herdrAddress string
	reconnecting bool
}

func (a *localTerm) focusActiveTerminal() {
	s := a.workspace.active
	if s == nil {
		return
	}
	a.workspace.focusTab = true
	if s.isTerminal() {
		if node := s.activePaneNode(); node != nil {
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
			if leaf.view.FocusWithin(c) {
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
	} else if s.rootPane.isLeaf() && s.rootPane.term == nil && s.term != nil {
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

func (s *session) activePaneNode() *paneNode {
	s.ensureRootPane()
	return s.activePane
}

func (s *session) activeTerm() *terminal.Terminal {
	if p := s.activePaneNode(); p != nil && p.term != nil {
		return p.term
	}
	return s.term
}

func (s *session) setActivePane(node *paneNode) {
	if node == nil || !node.isLeaf() {
		return
	}
	s.activePane = node
	s.term = node.term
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
		if leaf.term == nil || leaf.herdrAddress != "" {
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
	if entry.Kind == "" {
		entry = s.launchEntry
	}
	if entry.Kind == store.Local && target.term != nil {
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
	if target.term != nil {
		newLeaf.initialSize.Cols, newLeaf.initialSize.Rows = target.term.Size()
	}
	if axis == splitVertical {
		newLeaf.initialSize.Rows = max(1, newLeaf.initialSize.Rows/2)
	} else {
		newLeaf.initialSize.Cols = max(1, newLeaf.initialSize.Cols/2)
	}
	defaultSize := float32(360)
	if axis == splitVertical {
		defaultSize = 240
	}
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
	wasHerdr := target.herdrAddress != ""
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
	a.focusActiveTerminal()
}

func (a *localTerm) reconnectPane(s *session, node *paneNode) {
	if s == nil || node == nil || node.reconnecting || node.term == nil {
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
			a.applyTerminalPrefsTo(term, a.settings.prefs)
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
	if p := s.activePaneNode(); p != nil && p.launchEntry.Kind != "" {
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
	if multiPane && isActivePane {
		box.Border(1, c.Theme().Focus)
	}
	box.Children(func() {
		if node.term == nil {
			ui.Text(key, a.tr("正在启动终端…", "Starting terminal…")).TextColor(c.Theme().TextMuted).Margin(12)
			return
		}
		view := terminal.ViewWithMenu(key.Key(node.term), node.term, a.tr, func(m *ui.Menu, selection string) {
			s.setActivePane(node)
			a.terminalMenu(c, m, s, selection)
		}).Grow(1).MinHeight(0).Bind(&node.view)
		if view.Focused() || view.Pressed() {
			s.setActivePane(node)
		}
		if isActivePane && a.workspace.focusTab {
			node.view.Focus()
			a.workspace.focusTab = false
		}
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
	if s.searchQuery == "" {
		s.searchMatches = nil
		s.searchCurrent = 0
		s.searchErr = ""
		term.SetSearchHighlight(nil, 0)
		return
	}
	matches, err := term.Search(s.searchQuery, s.searchRegex)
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
		if s.searchQuery != s.lastSearchQuery || s.searchRegex != s.lastSearchRegex || s.searchTerm != s.activeTerm() {
			if s.searchTimer != nil {
				s.searchTimer.Stop()
			}
			if s.searchTerm != nil {
				s.searchTerm.SetSearchHighlight(nil, 0)
			}
			s.searchCurrent, s.searchMatches, s.searchErr = 0, nil, ""
			term, query, regex := s.activeTerm(), s.searchQuery, s.searchRegex
			s.searchTerm, s.lastSearchQuery, s.lastSearchRegex = term, query, regex
			if a.update == nil || query == "" {
				a.runTerminalSearch(s, true)
			} else {
				s.searchTimer = time.AfterFunc(100*time.Millisecond, func() {
					a.update(func() {
						if s.searchOpen && s.searchQuery == query && s.searchRegex == regex && s.activeTerm() == term && slices.Contains(a.workspace.tabs, s) {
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
