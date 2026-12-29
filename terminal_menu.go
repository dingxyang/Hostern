package main

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) tabMenu(m *ui.Menu, s *session) {
	index := slices.Index(a.workspace.tabs, s)
	if index < 0 {
		return
	}
	if m.Item(a.tr("重命名页签…", "Rename Tab…")).Chosen() {
		a.openTabTitle(s)
		return
	}
	pinLabel := a.tr("固定页签", "Pin Tab")
	if s.pinned {
		pinLabel = a.tr("取消固定页签", "Unpin Tab")
	}
	if m.Item(pinLabel).Chosen() {
		a.workspace.tabs = slices.Delete(a.workspace.tabs, index, index+1)
		boundary := 0
		for boundary < len(a.workspace.tabs) && a.workspace.tabs[boundary].pinned {
			boundary++
		}
		s.pinned = !s.pinned
		a.workspace.tabs = slices.Insert(a.workspace.tabs, boundary, s)
		if a.workspace.active == s {
			a.workspace.focusTab = true
		}
		return
	}
	if m.Item(a.tr("设置页签颜色…", "Set Tab Color…")).Chosen() {
		a.modals.tabColorPicker = &tabColorPicker{session: s, open: true}
		return
	}
	if s.preview == nil && m.Item(a.tr("复制页签", "Duplicate Tab")).Chosen() {
		a.duplicateTab(s)
		return
	}
	if s.isTerminal() {
		if m.Item(a.tr("向右分屏", "Split Right")).Shortcut(ui.Super, ui.KeyD).Chosen() {
			a.activate(s)
			a.splitActiveTab(splitHorizontal)
			return
		}
		if m.Item(a.tr("向下分屏", "Split Down")).Shortcut(ui.Super|ui.Shift, ui.KeyD).Chosen() {
			a.activate(s)
			a.splitActiveTab(splitVertical)
			return
		}
		if len(a.allLiveTerminalPanes()) >= 2 {
			bLabel := a.tr("多终端广播输入…", "Broadcast Input…")
			if a.activeBroadcastCount() >= 2 {
				bLabel = a.tr("停止广播输入", "Stop Broadcast Input")
			}
			if m.Item(bLabel).Shortcut(ui.Super|ui.Shift, ui.KeyI).Chosen() {
				a.activate(s)
				a.toggleTabBroadcast(s)
				return
			}
		}
		if _, ok := a.sessionHostEntry(s, s.activePane); ok {
			if m.Item(a.tr("向右分屏打开 SFTP", "Split Right with SFTP")).Chosen() {
				a.activate(s)
				a.splitTabWithSFTP(s, splitHorizontal)
				return
			}
			if m.Item(a.tr("向下分屏打开 SFTP", "Split Down with SFTP")).Chosen() {
				a.activate(s)
				a.splitTabWithSFTP(s, splitVertical)
				return
			}
			if a.canManageSessionTunnels(s) && m.Item(a.tr("管理 SSH 隧道…", "Manage SSH Tunnels…")).Chosen() {
				a.openTunnelManager(s)
				return
			}
		}
	}
	m.Separator()
	if a.closeSideMenuItem(m, a.tr("关闭左侧页签", "Close Tabs to the Left"), s, a.workspace.tabs[:index]) ||
		a.closeSideMenuItem(m, a.tr("关闭右侧页签", "Close Tabs to the Right"), s, a.workspace.tabs[index+1:]) {
		return
	}
	closeLabel := a.tr("关闭此页签", "Close This Tab")
	if s.isHerdrBacked() {
		closeLabel = a.tr("关闭页签（保留后台运行）", "Close Tab (Keep Running)")
	}
	closeItem := m.Item(closeLabel)
	if mods, key := a.shortcutBinding(closeTabShortcut); key != ui.KeyUnknown {
		closeItem.Shortcut(mods, key)
	}
	if closeItem.Chosen() {
		a.requestCloseTab(s)
		return
	}
	if s.isHerdrBacked() && m.Item(a.tr("结束后台进程并关闭", "Kill Process & Close Tab")).Chosen() {
		a.killSessionHerdrProcesses(s)
	}
}

func (a *localTerm) closeSideMenuItem(m *ui.Menu, label string, anchor *session, side []*session) bool {
	var targets []*session
	for _, tab := range side {
		if !tab.pinned && (a.settings.prefs.ViewMode != viewModeProjects || a.sessionProject(tab) == a.workspace.projectID) {
			targets = append(targets, tab)
		}
	}
	if !m.Item(label).Disabled(len(targets) == 0).Chosen() {
		return false
	}
	if slices.Contains(targets, a.workspace.active) {
		a.activate(anchor)
	}
	for _, tab := range targets {
		a.closeTab(tab)
	}
	return true
}

type tabColorPicker struct {
	session *session
	open    bool
}

func (a *localTerm) tabColorView(c *ui.Context, picker *tabColorPicker) {
	c = c.Key(picker)
	theme := c.Theme()
	title := a.tr("设置页签颜色", "Set Tab Color")
	ui.Modal(c, &picker.open, func() {
		ui.Column(c).Width(272).Gap(12).Children(func() {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				ui.Text(c, title).FontSize(interfaceTextSize(c, 16)).Bold()
				ui.Text(c, picker.session.name).SingleLine().MinWidth(0).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			ui.Column(c).FillWidth().Gap(8).Role(ui.RoleRadioGroup).Label(title).Children(func() {
				tabColorOption(c, picker, a.tr("默认", "Default"), ui.Transparent)
				ui.Grid(c).FillWidth().Columns(2).Gap(8).Children(func() {
					for _, option := range []struct {
						chinese, english string
						color            ui.Color
					}{
						{"红色", "Red", ui.Hex("#D35C69")},
						{"橙色", "Orange", ui.Hex("#CF873B")},
						{"绿色", "Green", ui.Hex("#579B68")},
						{"青色", "Teal", ui.Hex("#429D9E")},
						{"蓝色", "Blue", ui.Hex("#588BD4")},
						{"紫色", "Purple", ui.Hex("#9674D1")},
					} {
						tabColorOption(c, picker, a.tr(option.chinese, option.english), option.color)
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { picker.open = false })
			})
		})
	}).Label(title)
}

func tabColorOption(c *ui.Context, picker *tabColorPicker, label string, color ui.Color) {
	theme := c.Theme()
	selected := picker.session.tabColor == color
	button := ui.ButtonBase(c.Key(color)).FillWidth().MinWidth(0).
		Height(max(36, theme.FontSize+14)).PaddingX(10).Gap(8).Radius(6).
		Justify(ui.Start).AlignItems(ui.Center).Role(ui.RoleRadio).Label(label).Checked(selected).
		Background(theme.Surface).Border(1, theme.Border).
		OnClick(func() {
			picker.session.tabColor = color
			picker.open = false
		})
	if selected {
		button.Background(theme.Selection).Border(1, theme.Focus).AutoFocus()
	}
	if button.Hovered() {
		button.Background(theme.SurfaceHover)
	}
	button.Children(func() {
		tabColorSwatch(c, color, 16, 3)
		name := ui.Text(c, label).SingleLine().MinWidth(0).TextColor(theme.Text)
		if selected {
			name.Bold()
			ui.Spacer(c)
			ui.Text(c, "✓").Bold().TextColor(theme.Focus).Role(ui.RoleNone)
		}
	})
}

func tabColorSwatch(c *ui.Context, color ui.Color, size, radius float32) {
	outline := c.Theme().TextMuted
	if color != ui.Transparent {
		outline = color.Mix(c.Theme().Text, 0.35)
	}
	ui.Box(c).Size(size, size).Shrink(0).Radius(radius).Background(color).Border(1, outline).Role(ui.RoleNone)
}

type tabTitleForm struct {
	session *session
	title   string
	open    bool
}

func (a *localTerm) openTabTitle(s *session) {
	title, _ := a.tabCaption(s)
	a.modals.tabTitle = &tabTitleForm{session: s, title: title, open: true}
}

// Derive the caption without overwriting the initial or user-supplied name.
func (a *localTerm) tabCaption(s *session) (string, string) {
	if !s.isTerminal() || s.kind != store.Local || s.activeTerm() == nil {
		return s.name, s.name
	}
	pane := s.activePaneNode()
	if pane != nil && (pane.files != nil || pane.launchEntry.Kind == store.Host) {
		return s.name, s.name
	}
	dir := a.localTerminalDir(s)
	title := s.name
	if !s.manualTitle {
		switch a.settings.prefs.TabTitleMode {
		case store.TitleFixed:
		case store.TitleShell:
			if term := s.activeTerm(); term != nil {
				if shellTitle := term.Title(); shellTitle != "" {
					title = shellTitle
				}
			}
		default:
			if dir != "" {
				title = filepath.Base(dir)
				if home, err := os.UserHomeDir(); err == nil && filepath.Clean(dir) == filepath.Clean(home) {
					title = "~"
				}
			}
		}
	}
	if dir == "" {
		dir = title
	}
	return title, dir
}

func (a *localTerm) localTerminalDir(s *session) string {
	if s == nil || s.kind != store.Local {
		return ""
	}
	if term := s.activeTerm(); term != nil {
		if dir := term.ProcessDir(); filepath.IsAbs(dir) {
			return dir
		}
		if dir := term.Dir(); filepath.IsAbs(dir) {
			return dir
		}
	}
	if p := s.activePaneNode(); p != nil && p.launchEntry.Kind == store.Local {
		if p.herdrAddress != "" {
			for _, info := range a.herdr.terminals {
				if info.Address == p.herdrAddress && filepath.IsAbs(info.CWD) {
					return info.CWD
				}
			}
		}
		if filepath.IsAbs(p.launchEntry.Path) {
			return p.launchEntry.Path
		}
	}
	if s.launchEntry.Kind == store.Local && filepath.IsAbs(s.launchEntry.Path) {
		return s.launchEntry.Path
	}
	return ""
}

func (a *localTerm) terminalMenu(c *ui.Context, m *ui.Menu, s *session, selection string) {
	term := s.activeTerm()
	m.Separator()
	if m.Item(a.tr("查找…", "Find…")).Shortcut(ui.Super, ui.KeyF).Chosen() {
		a.openTerminalSearch()
		return
	}
	a.quickCommandsMenu(c, m, s, selection)
	if term != nil && s.kind == store.Local {
		entry := s.launchEntry
		if node := s.activePaneNode(); node != nil && node.launchEntry.Kind != "" {
			entry = node.launchEntry
		}
		if entry.Kind == store.Local {
			m.Submenu(a.tr("网络代理", "Network proxy"), func(m *ui.Menu) {
				command := enableProxyCommand(resolveProxy(entry, a.settings.prefs, true))
				if m.Item(a.tr("填入启用代理命令", "Insert Enable Proxy Command")).Disabled(command == "").Chosen() {
					term.Paste(command)
					a.workspace.focusTab = true
				}
				if m.Item(a.tr("填入关闭代理命令", "Insert Disable Proxy Command")).Chosen() {
					term.Paste("unset " + strings.Join(proxyNames, " ") + " no_proxy NO_PROXY")
					a.workspace.focusTab = true
				}
				m.Separator()
				if m.Item(a.tr("全局代理设置…", "Global Proxy Settings…")).Chosen() {
					a.openSettings()
					a.settings.tab = settingsProxyTab
				}
			})
		}
	}
	hostEntry, isHost := a.sessionHostEntry(s, s.activePaneNode())
	if isHost && term != nil {
		dir := term.Dir()
		if m.Item(a.tr("在 SFTP 中打开当前目录", "Open Current Directory in SFTP")).Disabled(!validRemoteDirectory(dir)).Chosen() {
			a.launchSFTPAt(hostEntry, dir)
			return
		}
	}
	if isHost && m.Item(a.tr("打开此主机的 SFTP", "Open SFTP for This Host")).Chosen() {
		a.launchSFTP(hostEntry)
	}
	if isHost && a.canManageSessionTunnels(s) && m.Item(a.tr("管理 SSH 隧道…", "Manage SSH Tunnels…")).Chosen() {
		a.openTunnelManager(s)
	}
	if s.kind == store.Local {
		dir := a.localTerminalDir(s)
		if m.Item(a.tr("打开本地目录", "Open Local Directory")).Disabled(dir == "").Chosen() {
			a.openDirectory(c, dir)
			return
		}
	}
	if s.kind == store.Local && term != nil && m.Item(a.tr("将当前路径添加到本地工作目录…", "Add Current Path to Local Directories…")).
		Disabled(a.tree.savingEntries || a.tree.storeError != nil).Chosen() {
		path := term.ProcessDir()
		if !filepath.IsAbs(path) {
			c.Toast(a.tr("无法获取当前工作目录", "Could not get the current working directory"))
			return
		}
		target := a.selectedEntry()
		if a.settings.prefs.ViewMode == viewModeMinimal {
			target = store.Entry{}
		}
		a.newEntry(store.Local, target, true)
		a.modals.editor.entry.Name = filepath.Base(path)
		a.modals.editor.entry.Path = path
	}
	if term != nil && m.Item(a.tr("复制终端输出", "Copy Terminal Output")).Chosen() {
		if output := term.Text(); output != "" {
			c.Services().WriteClipboard(output)
		}
	}
	if term != nil {
		logLabel := a.tr("录制终端输出到文件…", "Record Output to File…")
		if currentLog := term.LogPath(); currentLog != "" {
			logLabel = a.tr("停止日志录制（", "Stop Recording (") + filepath.Base(currentLog) + a.tr("）", ")")
		}
		if m.Item(logLabel).Chosen() {
			a.toggleSessionLogging(s, s.activePaneNode())
		}
	}
	if len(a.allLiveTerminalPanes()) >= 2 {
		if a.activeBroadcastCount() >= 2 {
			if m.Item(a.tr("停止广播输入", "Stop Broadcast Input")).Shortcut(ui.Super|ui.Shift, ui.KeyI).Chosen() {
				a.stopBroadcast()
			}
		} else if s.paneCount() > 1 {
			if m.Item(a.tr("向当前页签全部分屏广播", "Broadcast to All Panes in Tab")).Shortcut(ui.Super|ui.Shift, ui.KeyI).Chosen() {
				a.toggleTabBroadcast(s)
			}
		}
		if m.Item(a.tr("选择广播目标终端…", "Select Broadcast Targets…")).Chosen() {
			a.openBroadcastPicker()
		}
	}
	m.Separator()
	if m.Item(a.tr("向右分屏", "Split Right")).Shortcut(ui.Super, ui.KeyD).Chosen() {
		a.splitActiveTab(splitHorizontal)
	}
	if m.Item(a.tr("向下分屏", "Split Down")).Shortcut(ui.Super|ui.Shift, ui.KeyD).Chosen() {
		a.splitActiveTab(splitVertical)
	}
	if isHost {
		if m.Item(a.tr("向右分屏打开 SFTP", "Split Right with SFTP")).Chosen() {
			a.splitTabWithSFTP(s, splitHorizontal)
		}
		if m.Item(a.tr("向下分屏打开 SFTP", "Split Down with SFTP")).Chosen() {
			a.splitTabWithSFTP(s, splitVertical)
		}
	}
	if m.Item(a.tr("复制页签", "Duplicate Tab")).Chosen() {
		a.duplicateTab(s)
	}
	m.Separator()
	if m.Item(a.tr("设置页签标题…", "Set Tab Title…")).Chosen() {
		a.openTabTitle(s)
	}
	if s.paneCount() > 1 {
		zoomLabel := a.tr("最大化当前分屏", "Maximize Active Pane")
		if s.zoomedPane != nil {
			zoomLabel = a.tr("还原分屏布局", "Restore Split Layout")
		}
		if m.Item(zoomLabel).Shortcut(ui.Super|ui.Shift, ui.KeyEnter).Chosen() {
			a.toggleZoomActivePane()
		}
		if m.Item(a.tr("关闭当前分屏", "Close Active Pane")).Chosen() {
			a.closePaneNode(s, s.activePaneNode())
		}
	}
	if m.Item(a.tr("关闭当前页签", "Close Current Tab")).Chosen() {
		a.requestCloseTab(s)
	}
}

func (a *localTerm) tabTitleView(c *ui.Context, form *tabTitleForm) {
	c = c.Key(form)
	title := a.tr("重命名页签", "Rename Tab")
	submit := func() {
		if trimmed := strings.TrimSpace(form.title); trimmed != "" {
			form.session.name = trimmed
			form.session.manualTitle = true
			form.open = false
		}
	}
	ui.Modal(c, &form.open, func() {
		ui.Column(c).Width(340).Gap(12).Children(func() {
			ui.Text(c, title).FontSize(interfaceTextSize(c, 20)).Bold()
			formInput(c, a.tr("页签标题", "Tab title"), &form.title, a.tr("输入新标题", "Enter a new title")).
				AutoFocus().OnSubmit(submit)
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				ui.PrimaryButton(c, a.tr("保存", "Save")).Disabled(strings.TrimSpace(form.title) == "").OnClick(submit)
			})
		})
	})
}

// Never paste credentials into a terminal or shell history.
func enableProxyCommand(e store.Entry) string {
	if e.ProxyURL == "" || store.ValidateProxy(e.ProxyURL, e.NoProxy) != nil {
		return ""
	}
	u, err := url.Parse(e.ProxyURL)
	if err != nil || u.User != nil {
		return ""
	}
	env := localProxyEnv(e)
	if e.NoProxy == "" {
		env = append(env, "no_proxy=", "NO_PROXY=")
	}
	for i, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		env[i] = k + "=" + shellQuote(v)
	}
	return "export " + strings.Join(env, " ")
}
