package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	palettematch "github.com/dingxyang/localterm/internal/palette"
	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type paletteState struct {
	cached           bool
	cachedQuery      string
	items            []paletteItem
	open             bool
	query            string
	selected         int
	focusInput       bool
	scrollToSelected bool
}

type paletteItem struct {
	id       string
	category string
	title    string
	subtitle string
	shortcut string
	score    int
	run      func(c *ui.Context)
}

func (a *localTerm) openCommandPalette() {
	a.modals.palette = paletteState{
		open:       true,
		focusInput: true,
	}
}

func (a *localTerm) shortcutDisplay(index int) string {
	chord := a.settings.prefs.Shortcuts[index]
	if !validShortcut(chord) {
		chord = shortcutActions[index].defaultChord
	}
	if chord == "—" {
		return ""
	}
	return chord
}

func (a *localTerm) paletteItems(query string) []paletteItem {
	recentRank := make(map[string]int, len(a.settings.state.RecentConnections))
	for i, id := range a.settings.state.RecentConnections {
		recentRank[id] = len(a.settings.state.RecentConnections) - i
	}

	var items []paletteItem
	add := func(id, category, title, subtitle, shortcut, searchText string, boost int, run func(*ui.Context)) {
		score, ok := palettematch.Match(query, searchText)
		if !ok {
			return
		}
		items = append(items, paletteItem{
			id:       id,
			category: category,
			title:    title,
			subtitle: subtitle,
			shortcut: shortcut,
			score:    score + boost,
			run:      run,
		})
	}

	// 1. Open tabs
	for i, s := range a.workspace.tabs {
		tab := s
		sub := a.tr("已打开页签", "Open tab")
		if tab.files != nil && tab.files.localOnly {
			sub = a.tr("本地文件页签", "Local files tab")
		} else if tab.files != nil {
			sub = a.tr("SFTP 页签", "SFTP tab")
		} else if tab.preview != nil {
			sub = a.tr("远程文件预览", "Remote File Preview")
		}
		chord := ""
		if i < 9 && (a.settings.prefs.ViewMode != viewModeProjects || a.sessionProject(tab) == a.workspace.projectID) {
			if visIdx := slices.Index(a.visibleTabs(), tab); visIdx >= 0 && visIdx < 9 {
				chord = fmt.Sprintf("⌘%d", visIdx+1)
			}
		}
		title, dir := a.tabCaption(tab)
		add(fmt.Sprintf("tab:%p", tab), a.tr("页签", "Tab"), title, sub, chord, title+" "+tab.name+" "+dir+" "+sub, 80, func(_ *ui.Context) {
			a.activate(tab)
		})
	}

	// 2. Saved hosts, SFTP, and local directories
	for _, e := range a.tree.entries() {
		entry := e
		boost := recentRank[entry.ID] * 12
		switch entry.Kind {
		case store.Host:
			add("ssh:"+entry.ID, "SSH", entry.Name, entry.Host, "", entry.Name+" "+entry.Host+" "+entry.User+" ssh", boost+40, func(_ *ui.Context) {
				a.launch(entry)
			})
			add("sftp:"+entry.ID, "SFTP", entry.Name+" · SFTP", entry.Host, "", entry.Name+" "+entry.Host+" sftp", boost+20, func(_ *ui.Context) {
				a.launchSFTP(entry)
			})
		case store.Local:
			add("local:"+entry.ID, a.tr("目录", "Dir"), entry.Name, entry.Path, "", entry.Name+" "+entry.Path+" local", boost+35, func(_ *ui.Context) {
				a.launch(entry)
			})
		}
	}

	// 3. Quick commands (when active terminal is running)
	if s := a.workspace.active; s != nil && s.isTerminal() {
		if term := s.activeTerm(); term != nil {
			running := true
			select {
			case <-term.Done():
				running = false
			default:
			}
			if running {
				for i, cmd := range a.quickCommandsForSession(s) {
					if !store.ValidQuickCommand(cmd.Command) {
						continue
					}
					title := cmd.Name
					if g := store.NormalizeQuickCommandGroup(cmd.Group); g != "" {
						title = g + " / " + cmd.Name
					}
					add(fmt.Sprintf("qc:%d", i), a.tr("命令", "Cmd"), title, cmd.Command, "", cmd.Group+" "+cmd.Name+" "+cmd.Command, 10, func(_ *ui.Context) {
						a.runQuickCommand(s, cmd)
					})
				}
			}
		}
	}

	// 4. Session, split pane, and Agent actions
	actionCat := a.tr("操作", "Act")
	add("action:new-terminal", actionCat,
		a.tr("新建默认终端", "New Default Terminal"),
		a.tr("在当前工作目录或项目打开新终端", "Open a new terminal in the current directory or project"),
		a.shortcutDisplay(0),
		"新建终端 本地终端 new local default terminal shell", 18, func(c *ui.Context) {
			a.openDefaultTerminal(c)
		})
	add("action:local-files", actionCat,
		a.tr("打开本地文件管理", "Open Local File Manager"),
		a.tr("浏览和管理本机目录文件", "Browse and manage local files"),
		"",
		"本地文件管理 文件浏览器 local file manager finder browse", 12, func(_ *ui.Context) {
			dir, pid := "", ""
			if a.settings.prefs.ViewMode == viewModeProjects {
				if p := a.tree.byID(a.workspace.projectID); p.Kind == store.Local {
					dir, pid = p.Path, p.ID
				}
			}
			a.launchLocalFiles(dir, pid)
		})

	a.ensureAgentProbes()
	project := store.Entry{}
	if a.settings.prefs.ViewMode == viewModeProjects {
		project = a.tree.byID(a.workspace.projectID)
	}
	for _, ag := range a.effectiveAgents() {
		agent := ag
		name := strings.TrimSpace(agent.Name)
		if name == "" {
			name = agent.Command
		}
		resolved := a.probes.agentPaths[strings.TrimSpace(agent.Command)]
		if resolved == "" {
			continue
		}
		add("agent:"+agent.ID+":"+name, "Agent",
			a.tr("启动 ", "Launch ")+name,
			resolved, "",
			"agent ai cli 启动 launch "+name+" "+agent.Command, 16, func(c *ui.Context) {
				a.launchAgentInEntry(c, project, agent, resolved)
			})
	}

	if active := a.workspace.active; active != nil {
		if active.isTerminal() {
			add("action:split-right", actionCat,
				a.tr("向右分屏", "Split Right"),
				active.name, "⌘D",
				"向右分屏 左右分屏 split right horizontal pane", 14, func(_ *ui.Context) {
					a.splitActiveTab(splitHorizontal)
				})
			add("action:split-down", actionCat,
				a.tr("向下分屏", "Split Down"),
				active.name, "⌘⇧D",
				"向下分屏 上下分屏 split down vertical pane", 14, func(_ *ui.Context) {
					a.splitActiveTab(splitVertical)
				})
			if _, isHost := a.sessionHostEntry(active, active.activePaneNode()); isHost {
				add("action:split-right-sftp", actionCat,
					a.tr("向右分屏打开 SFTP", "Split Right with SFTP"),
					active.name, "",
					"向右分屏 sftp split right sftp files", 13, func(_ *ui.Context) {
						a.splitTabWithSFTP(active, splitHorizontal)
					})
					add("action:split-down-sftp", actionCat,
						a.tr("向下分屏打开 SFTP", "Split Down with SFTP"),
						active.name, "",
						"向下分屏 sftp split down sftp files", 13, func(_ *ui.Context) {
							a.splitTabWithSFTP(active, splitVertical)
						})
				}
				if a.canManageSessionTunnels(active) {
					add("action:ssh-tunnels", actionCat,
						a.tr("管理 SSH 动态隧道…", "Manage SSH Tunnels…"),
						active.name, "",
						"隧道 端口转发 ssh tunnel port forward local remote socks", 14, func(_ *ui.Context) {
							a.openTunnelManager(active)
						})
				}
			if active.paneCount() > 1 {
				zoomTitle := a.tr("最大化当前分屏", "Maximize Active Pane")
				if active.zoomedPane != nil {
					zoomTitle = a.tr("还原分屏布局", "Restore Split Layout")
				}
				add("action:zoom-pane", actionCat, zoomTitle, active.name, "⌘⇧↩",
					"最大化 还原 分屏 zoom maximize restore pane", 13, func(_ *ui.Context) {
						a.toggleZoomActivePane()
					})
			}
			if active.activeTerm() != nil {
				add("action:find-terminal", actionCat,
					a.tr("在终端中查找…", "Find in Terminal…"),
					active.name, "⌘F",
					"查找 搜索 终端 find search scrollback", 13, func(_ *ui.Context) {
						a.openTerminalSearch()
					})
				add("action:zoom-in", actionCat,
					a.tr("放大终端字号", "Zoom In Terminal"),
					"", "⌘+",
					"放大 字号 字体 zoom in font size bigger", 8, func(_ *ui.Context) {
						a.zoomActiveTerminal(1)
					})
				add("action:zoom-out", actionCat,
					a.tr("缩小终端字号", "Zoom Out Terminal"),
					"", "⌘-",
					"缩小 字号 字体 zoom out font size smaller", 8, func(_ *ui.Context) {
						a.zoomActiveTerminal(-1)
					})
				add("action:zoom-reset", actionCat,
					a.tr("重置终端字号", "Reset Terminal Font Size"),
					"", "⌘0",
					"重置 实际 字号 字体 reset actual zoom font size", 8, func(_ *ui.Context) {
						a.zoomActiveTerminal(0)
					})
				logTitle := a.tr("录制终端输出到文件…", "Record Terminal Output to File…")
				if lp := active.activeTerm().LogPath(); lp != "" {
					logTitle = a.tr("停止终端日志录制", "Stop Terminal Session Logging")
				}
				add("action:session-log", actionCat, logTitle, active.name, "",
					"录制 日志 输出 文件 record session log output file", 9, func(_ *ui.Context) {
						a.toggleSessionLogging(active, active.activePaneNode())
					})
			}
		}
	}
	if len(a.allLiveTerminalPanes()) >= 2 {
		bTitle := a.tr("多终端广播输入…", "Broadcast Input to Terminals…")
		if a.activeBroadcastCount() >= 2 {
			bTitle = a.tr("停止多终端广播输入", "Stop Terminal Broadcast Input")
		}
		add("action:broadcast-toggle", actionCat, bTitle, "", "⌘⇧I",
			"广播 同步 多终端 输入 broadcast multi exec sync input", 13, func(_ *ui.Context) {
				a.toggleTabBroadcast(a.workspace.active)
			})
		add("action:broadcast-picker", actionCat,
			a.tr("选择广播目标终端…", "Select Broadcast Targets…"),
			"", "",
			"选择 广播 目标 终端 select broadcast targets", 11, func(_ *ui.Context) {
				a.openBroadcastPicker()
			})
	}
	if active := a.workspace.active; active != nil {
		add("action:rename-tab", actionCat,
			a.tr("重命名当前页签…", "Rename Current Tab…"),
			active.name, "",
			"重命名 页签 标题 rename tab title", 11, func(_ *ui.Context) {
				a.openTabTitle(active)
			})
		if active.preview == nil {
			add("action:duplicate-tab", actionCat,
				a.tr("复制当前页签", "Duplicate Current Tab"),
				active.name, "",
				"复制 克隆 页签 duplicate clone tab", 11, func(_ *ui.Context) {
					a.duplicateTab(active)
				})
		}
		add("action:close-tab", actionCat,
			a.tr("关闭当前页签", "Close Current Tab"),
			active.name, a.shortcutDisplay(1),
			"关闭 页签 close current tab", 9, func(_ *ui.Context) {
				a.requestCloseTab(active)
			})
	}

	// 5. Connection tree & import actions
	if a.tree.storeError == nil {
		add("action:new-host", actionCat,
			a.tr("新建远程主机连接…", "New SSH Connection…"),
			"", "",
			"新建 添加 远程 主机 连接 new add ssh host connection", 12, func(_ *ui.Context) {
				a.newEntry(store.Host, a.selectedEntry(), true)
			})
		add("action:new-local-dir", actionCat,
			a.tr("新建本地工作目录…", "New Local Directory…"),
			"", "",
			"新建 添加 本地 工作 目录 new add local working directory folder", 12, func(_ *ui.Context) {
				a.newEntry(store.Local, a.selectedEntry(), true)
			})
		add("action:import-ssh", actionCat,
			a.tr("从 ~/.ssh/config 导入主机…", "Import Hosts from ~/.ssh/config…"),
			"~/.ssh/config", "",
			"导入 ssh config import hosts", 12, func(_ *ui.Context) {
				a.openSSHConfigImport()
			})
	}

	// 6. View mode, theme, settings, herdr-core & updates
	viewCat := a.tr("视图", "View")
	add("action:toggle-sidebar", viewCat,
		a.tr("切换侧栏显示", "Toggle Sidebar"),
		"", a.shortcutDisplay(2),
		"切换 显示 隐藏 侧栏 toggle show hide sidebar", 10, func(_ *ui.Context) {
			a.toggleSidebar()
		})
	for _, mode := range workspaceViewModes {
		targetMode := mode.id
		if a.currentViewMode() == targetMode {
			continue
		}
		label := a.tr("切换到", "Switch to ") + a.tr(mode.zh, mode.en)
		add("action:view-"+string(targetMode), viewCat, label, "", a.shortcutDisplay(4),
			"切换 视图 布局 switch view mode layout "+mode.zh+" "+mode.en, 10, func(_ *ui.Context) {
				a.setViewMode(targetMode)
			})
	}
	add("action:open-settings", viewCat,
		a.tr("打开系统设置…", "Open Settings…"),
		a.tr("外观、快捷键、Agent、快捷命令与主题", "Appearance, shortcuts, Agents, snippets, and themes"),
		a.shortcutDisplay(3),
		"打开 系统 设置 偏好 open settings preferences appearance theme shortcuts", 14, func(_ *ui.Context) {
			a.openSettings()
		})

	{
		total, detached, _ := a.herdrCounts()
		sub := a.tr("查看与管理后台运行的 herdr-core 终端", "View and manage background herdr-core terminals")
		if a.herdr.connected {
			sub = fmt.Sprintf(a.tr("共 %d 个运行中，%d 个在后台", "%d running, %d detached"), total, detached)
		}
		add("action:herdr-background", a.tr("后台", "BG"),
			a.tr("后台终端 (herdr-core)", "Background Terminals (herdr-core)"),
			sub, "", "herdr herdr-core hc background 后台 终端 持久化", 15, func(_ *ui.Context) {
				a.openHerdrModal()
			})
	}
	if a.updates.installed {
		add("action:relaunch-update", a.tr("更新", "Update"),
			a.tr("重启以完成更新", "Restart to Apply Update"),
			formatVersionLabel(a.updates.availableVersion), "",
			"更新 重启 update restart relaunch github", 5, func(_ *ui.Context) {
				a.relaunchForUpdate()
			})
	} else {
		sub := "GitHub Releases"
		if a.updates.availableVersion != "" {
			sub = a.tr("发现新版本 ", "New version ") + formatVersionLabel(a.updates.availableVersion)
		}
		add("action:check-updates", a.tr("更新", "Update"),
			a.tr("检查更新…", "Check for Updates…"),
			sub, "",
			"检查更新 更新 版本 check for updates update version github", 5, func(_ *ui.Context) {
				a.checkForUpdates()
			})
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	if len(items) > 60 {
		items = items[:60]
	}
	return items
}

func (a *localTerm) paletteView(c *ui.Context) {
	p := &a.modals.palette
	defer func() {
		if !p.open {
			p.items = nil
			p.cached = false
		}
	}()
	open := p.open
	if !p.cached || p.cachedQuery != p.query {
		p.items = a.paletteItems(p.query)
		p.cached, p.cachedQuery = true, p.query
	}
	items := p.items
	if p.selected >= len(items) {
		p.selected = max(0, len(items)-1)
	}
	if p.selected < 0 {
		p.selected = 0
	}

	chooseSelected := func() {
		if len(items) > 0 && p.selected < len(items) {
			chosen := items[p.selected]
			p.open = false
			chosen.run(c)
		}
	}

	ui.Modal(c, &open, func() {
		col := ui.Column(c).Width(560).MaxHeight(460).Gap(8)
		col.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown {
				return false
			}
			switch ev.Key {
			case ui.KeyEscape:
				p.open = false
				a.workspace.focusTab = a.workspace.active != nil
				return true
			case ui.KeyDown:
				if len(items) > 0 {
					p.selected = (p.selected + 1) % len(items)
					p.scrollToSelected = true
				}
				return true
			case ui.KeyUp:
				if len(items) > 0 {
					p.selected = (p.selected - 1 + len(items)) % len(items)
					p.scrollToSelected = true
				}
				return true
			case ui.KeyEnter:
				chooseSelected()
				return true
			}
			return false
		})
		col.Children(func() {
			input := ui.TextInput(c, &p.query).
				Label(a.tr("快速启动器", "Command Palette")).
				Placeholder(a.tr("搜索主机、目录、页签、分屏操作、Agent 或快捷命令…", "Search hosts, directories, tabs, pane actions, Agents, or snippets…")).
				FillWidth().AutoFocus().OnSubmit(chooseSelected)
			if p.focusInput {
				input.Focus()
				p.focusInput = false
			}
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(360).Children(func() {
				if len(items) == 0 {
					ui.Text(c, a.tr("没有匹配项", "No matching items")).TextColor(c.Theme().TextMuted).Margin(8)
					return
				}
				theme := c.Theme()
				for i, item := range items {
					it := item
					idx := i
					selected := idx == p.selected
					row := ui.ButtonBase(c.Key(it.id)).
						FillWidth().Height(34).PaddingX(10).Gap(10).AlignItems(ui.Center).
						Radius(5).Selected(selected).Background(ui.Transparent).
						Label(it.title).OnClick(func() {
						p.open = false
						it.run(c)
					})
					if selected {
						row.Background(theme.Selection)
						if p.scrollToSelected {
							row.ScrollIntoView()
							p.scrollToSelected = false
						}
					} else if row.Hovered() {
						row.Background(theme.SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, it.category).Width(42).Shrink(0).FontSize(interfaceTextSize(c, 11)).
							TextColor(theme.Accent).Bold()
						ui.Text(c, it.title).SingleLine().MinWidth(0).FontSize(interfaceTextSize(c, 13)).
							TextColor(theme.Text)
						ui.Spacer(c)
						if it.subtitle != "" {
							ui.Text(c, it.subtitle).SingleLine().Shrink(1).MinWidth(0).FontSize(interfaceTextSize(c, 11)).
								TextColor(theme.TextMuted)
						}
						if it.shortcut != "" {
							ui.Box(c).Padding(2, 6).Radius(4).Shrink(0).
								Background(theme.Surface).Border(1, theme.Border).Children(func() {
								ui.Text(c, it.shortcut).SingleLine().FontSize(interfaceTextSize(c, 10.5)).
									TextColor(theme.TextMuted)
							})
						}
					})
				}
			})
		})
	})
	if !open {
		p.open = false
		a.workspace.focusTab = a.workspace.active != nil
	}
}

// --- Recently Used Connections (MRU) ---

const maxRecentConnections = 10

func (a *localTerm) recordRecentConnection(id string) {
	if id == "" || a.tree.byID(id).ID == "" {
		return
	}
	next := a.settings.state.Clone()
	recent := make([]string, 0, maxRecentConnections)
	recent = append(recent, id)
	for _, existing := range next.RecentConnections {
		if existing != id && len(recent) < maxRecentConnections {
			recent = append(recent, existing)
		}
	}
	if slices.Equal(recent, next.RecentConnections) {
		return
	}
	next.RecentConnections = recent
	a.saveAppStateAsync(nil, next)
}

func (a *localTerm) removeRecentConnection(c *ui.Context, id string) {
	if id == "" {
		return
	}
	next := a.settings.state.Clone()
	filtered := slices.DeleteFunc(slices.Clone(next.RecentConnections), func(existing string) bool {
		return existing == id
	})
	if slices.Equal(filtered, next.RecentConnections) {
		return
	}
	next.RecentConnections = filtered
	a.saveAppStateAsync(c, next)
}

func (a *localTerm) clearRecentConnections(c *ui.Context) {
	if len(a.settings.state.RecentConnections) == 0 {
		return
	}
	next := a.settings.state.Clone()
	next.RecentConnections = nil
	a.saveAppStateAsync(c, next)
}

func (a *localTerm) recentEntries() []store.Entry {
	var out []store.Entry
	for _, id := range a.settings.state.RecentConnections {
		e := a.tree.byID(id)
		if e.ID != "" && e.Kind != store.Category {
			out = append(out, e)
		}
		if len(out) >= maxRecentConnections {
			break
		}
	}
	return out
}

// --- Clone Entry ---

func (a *localTerm) cloneEntry(c *ui.Context, e store.Entry) {
	if e.Kind == store.Category || a.tree.savingEntries || a.tree.storeError != nil {
		return
	}
	cloned := e
	cloned.ID = rand.Text()
	cloned.Name = e.Name + a.tr("（副本）", " (Copy)")
	nextTree, err := store.NewTree(a.tree.entries())
	if err != nil {
		c.Toast(a.tr("无法复制条目：", "Could not clone entry: ") + a.formatError(err))
		return
	}
	if err := nextTree.Upsert(cloned); err != nil {
		c.Toast(a.tr("无法复制条目：", "Could not clone entry: ") + a.formatError(err))
		return
	}
	if err := a.saveEntriesAsync(nextTree); err != nil {
		c.Toast(a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(err))
		return
	}
	a.selectConnection(c, cloned.ID)
	a.editEntry(cloned.ID)
}

// --- JSON Backup Export / Import ---

func (a *localTerm) exportConnectionsBackup(c *ui.Context) {
	entries := a.tree.entries()
	title := a.tr("导出连接备份", "Export Connections Backup")
	a.runTask(func() func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.win,
			Title:       title,
			DefaultPath: "hostern-connections.json",
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || path == "" {
			return func() {
				if err != nil {
					a.workspace.terminalErrors = append(a.workspace.terminalErrors,
						a.tr("无法导出备份：", "Could not export backup: ")+a.formatError(err))
				}
			}
		}
		data, err := store.ExportBackup(entries)
		if err == nil {
			err = os.WriteFile(path, data, 0o600)
		}
		return func() {
			if err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("无法导出备份：", "Could not export backup: ")+a.formatError(err))
				return
			}
			a.workspace.terminalErrors = append(a.workspace.terminalErrors,
				a.tr("已导出连接备份", "Connections backup exported"))
		}
	})
}

func (a *localTerm) importConnectionsBackup(c *ui.Context) {
	if a.tree.savingEntries || a.tree.storeError != nil {
		return
	}
	title := a.tr("导入连接备份", "Import Connections Backup")
	a.runTask(func() func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  a.win,
			Title:   title,
			Filters: []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || len(paths) == 0 {
			return func() {
				if err != nil {
					a.workspace.terminalErrors = append(a.workspace.terminalErrors,
						a.tr("无法导入备份：", "Could not import backup: ")+a.formatError(err))
				}
			}
		}
		data, err := os.ReadFile(paths[0])
		if err != nil {
			return func() {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("无法读取备份文件：", "Could not read backup file: ")+a.formatError(err))
			}
		}
		imported, err := store.ImportBackup(data)
		if err != nil {
			return func() {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("备份文件无效：", "Invalid backup file: ")+a.formatError(err))
			}
		}
		return func() {
			// Remap imported IDs so importing never collides with existing entries.
			idMap := make(map[string]string, len(imported))
			for _, e := range imported {
				idMap[e.ID] = rand.Text()
			}
			nextTree, err := store.NewTree(a.tree.entries())
			if err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.formatError(err))
				return
			}
			for _, e := range imported {
				e.ID = idMap[e.ID]
				if e.Parent != "" {
					e.Parent = idMap[e.Parent]
				}
				if err := nextTree.Upsert(e); err != nil {
					a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.formatError(err))
					return
				}
			}
			if err := a.saveEntriesAsync(nextTree); err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("无法保存导入的连接：", "Could not save imported connections: ")+a.formatError(err))
				return
			}
			a.workspace.terminalErrors = append(a.workspace.terminalErrors,
				a.tr("已导入连接备份", "Connections backup imported"))
		}
	})
}

// --- ~/.ssh/config Import Modal ---

type sshImportItem struct {
	config   sshconfig.HostConfig
	selected bool
	exists   bool
}

type sshImportForm struct {
	open    bool
	loading bool
	err     string
	items   []sshImportItem
}

func (a *localTerm) openSSHConfigImport() {
	form := &sshImportForm{open: true, loading: true}
	a.modals.sshImport = form
	existingHosts := make(map[string]bool)
	for _, e := range a.tree.entries() {
		if e.Kind == store.Host {
			existingHosts[e.Host] = true
		}
	}
	a.runTask(func() func() {
		hosts, err := sshconfig.ParseDefault()
		return func() {
			form.loading = false
			if err != nil {
				form.err = a.formatError(err)
				return
			}
			form.items = make([]sshImportItem, 0, len(hosts))
			for _, h := range hosts {
				exists := existingHosts[h.Alias]
				form.items = append(form.items, sshImportItem{
					config:   h,
					selected: !exists,
					exists:   exists,
				})
			}
		}
	})
}

func (a *localTerm) commitSSHConfigImport(c *ui.Context, form *sshImportForm) {
	if a.tree.savingEntries || a.tree.storeError != nil {
		return
	}
	nextTree, err := store.NewTree(a.tree.entries())
	if err != nil {
		form.err = a.formatError(err)
		return
	}
	count := 0
	for _, item := range form.items {
		if !item.selected {
			continue
		}
		h := item.config
		var forwards []string
		for _, f := range h.LocalForwards {
			forwards = append(forwards, "-L "+f)
		}
		for _, f := range h.RemoteForwards {
			forwards = append(forwards, "-R "+f)
		}
		for _, f := range h.DynamicForwards {
			forwards = append(forwards, "-D "+f)
		}
		e := store.Entry{
			ID:                  rand.Text(),
			Kind:                store.Host,
			Name:                h.Alias,
			Host:                h.Alias,
			User:                h.User,
			Port:                h.Port,
			IdentityFile:        h.IdentityFile,
			ProxyJump:           h.ProxyJump,
			ServerAliveInterval: h.ServerAliveInterval,
			PortForwards:        strings.Join(forwards, "\n"),
		}
		if valid, verr := e.Validated(); verr == nil {
			_ = nextTree.Upsert(valid)
			count++
		}
	}
	if count > 0 {
		if err := a.saveEntriesAsync(nextTree); err != nil {
			form.err = a.formatError(err)
			return
		}
	}
	form.open = false
}

func (a *localTerm) sshImportView(c *ui.Context, form *sshImportForm) {
	open := form.open
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(440).MaxHeight(460).Gap(10).Children(func() {
			ui.Text(c, a.tr("从 ~/.ssh/config 导入", "Import from ~/.ssh/config")).
				FontSize(interfaceTextSize(c, 18)).Bold()
			if form.loading {
				ui.Text(c, a.tr("正在解析 SSH 配置…", "Parsing SSH config…")).TextColor(c.Theme().TextMuted)
			} else if form.err != "" {
				ui.Text(c, form.err).TextColor(c.Theme().Danger)
			} else if len(form.items) == 0 {
				ui.Text(c, a.tr("未在 ~/.ssh/config 中找到可导入的主机。", "No importable hosts found in ~/.ssh/config.")).
					TextColor(c.Theme().TextMuted)
			} else {
				ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(300).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for i := range form.items {
							item := &form.items[i]
							label := item.config.Alias
							if item.config.HostName != "" && item.config.HostName != item.config.Alias {
								label += " (" + item.config.HostName + ")"
							}
							if item.exists {
								label += a.tr(" · 已存在", " · exists")
							}
							ui.Checkbox(c.Key(item.config.Alias), &item.selected, label)
						}
					})
				})
			}
			ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				hasSelection := false
				for _, it := range form.items {
					if it.selected {
						hasSelection = true
						break
					}
				}
				ui.PrimaryButton(c, a.tr("导入所选", "Import Selected")).
					Disabled(form.loading || !hasSelection).
					OnClick(func() { a.commitSSHConfigImport(c, form) })
			})
		})
	})
	if !open {
		form.open = false
	}
}
