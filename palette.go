package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type paletteState struct {
	open       bool
	query      string
	selected   int
	focusInput bool
}

type paletteItem struct {
	id       string
	category string
	title    string
	subtitle string
	score    int
	run      func(c *ui.Context)
}

func (a *localTerm) openCommandPalette() {
	a.modals.palette = paletteState{
		open:       true,
		focusInput: true,
	}
}

func fuzzyMatch(query, target string) (int, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 1, true
	}
	t := strings.ToLower(target)
	if t == q {
		return 1000, true
	}
	if strings.HasPrefix(t, q) {
		return 800 - len(t), true
	}
	if idx := strings.Index(t, q); idx >= 0 {
		return 500 - idx*2 - len(t)/4, true
	}
	// Subsequence fuzzy match.
	qRunes := []rune(q)
	tRunes := []rune(t)
	qi := 0
	score := 0
	consecutive := 0
	for ti := 0; ti < len(tRunes) && qi < len(qRunes); ti++ {
		if tRunes[ti] == qRunes[qi] {
			qi++
			consecutive++
			score += 10 + consecutive*5
			if ti == 0 || tRunes[ti-1] == ' ' || tRunes[ti-1] == '/' || tRunes[ti-1] == '-' || tRunes[ti-1] == '_' {
				score += 15
			}
		} else {
			consecutive = 0
		}
	}
	if qi < len(qRunes) {
		return 0, false
	}
	return score, true
}

func (a *localTerm) paletteItems(query string) []paletteItem {
	recentRank := make(map[string]int, len(a.settings.state.RecentConnections))
	for i, id := range a.settings.state.RecentConnections {
		recentRank[id] = len(a.settings.state.RecentConnections) - i
	}

	var items []paletteItem
	add := func(id, category, title, subtitle, searchText string, boost int, run func(*ui.Context)) {
		score, ok := fuzzyMatch(query, searchText)
		if !ok {
			return
		}
		items = append(items, paletteItem{
			id:       id,
			category: category,
			title:    title,
			subtitle: subtitle,
			score:    score + boost,
			run:      run,
		})
	}

	// 1. Open tabs
	for _, s := range a.workspace.tabs {
		tab := s
		sub := a.tr("已打开页签", "Open tab")
		if tab.files != nil && tab.files.localOnly {
			sub = a.tr("本地文件页签", "Local files tab")
		} else if tab.files != nil {
			sub = a.tr("SFTP 页签", "SFTP tab")
		} else if tab.preview != nil {
			sub = a.tr("远程文件预览", "Remote File Preview")
		}
		add("tab:"+tab.name, a.tr("页签", "Tab"), tab.name, sub, tab.name+" "+sub, 80, func(_ *ui.Context) {
			a.activate(tab)
		})
	}

	// 2. Saved hosts, SFTP, and local directories
	for _, e := range a.tree.entries() {
		entry := e
		boost := recentRank[entry.ID] * 12
		switch entry.Kind {
		case store.Host:
			add("ssh:"+entry.ID, "SSH", entry.Name, entry.Host, entry.Name+" "+entry.Host+" "+entry.User+" ssh", boost+40, func(_ *ui.Context) {
				a.launch(entry)
			})
			add("sftp:"+entry.ID, "SFTP", entry.Name+" · SFTP", entry.Host, entry.Name+" "+entry.Host+" sftp", boost+20, func(_ *ui.Context) {
				a.launchSFTP(entry)
			})
		case store.Local:
			add("local:"+entry.ID, a.tr("目录", "Dir"), entry.Name, entry.Path, entry.Name+" "+entry.Path+" local", boost+35, func(_ *ui.Context) {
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
				for _, item := range a.quickCommandsForSession(s) {
					cmd := item.cmd
					if !store.ValidQuickCommand(cmd.Command) {
						continue
					}
					add("qc:"+cmd.Name, a.tr("命令", "Cmd"), cmd.Name, cmd.Command, cmd.Name+" "+cmd.Command, 10, func(_ *ui.Context) {
						a.runQuickCommand(s, cmd)
					})
				}
			}
		}
	}

	// 4. App actions (herdr-core background terminals / Check for updates)
	{
		total, detached, _ := a.herdrCounts()
		sub := a.tr("查看与管理后台运行的 herdr-core 终端", "View and manage background herdr-core terminals")
		if a.herdr.connected {
			sub = fmt.Sprintf(a.tr("共 %d 个运行中，%d 个在后台", "%d running, %d detached"), total, detached)
		}
		add("action:herdr-background", a.tr("后台", "BG"),
			a.tr("后台终端 (herdr-core)", "Background Terminals (herdr-core)"),
			sub, "herdr herdr-core hc background 后台 终端 持久化", 15, func(_ *ui.Context) {
				a.openHerdrModal()
			})
	}
	if a.updates.installed {
		add("action:relaunch-update", a.tr("更新", "Update"),
			a.tr("重启以完成更新", "Restart to Apply Update"),
			formatVersionLabel(a.updates.availableVersion),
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
			sub,
			"检查更新 更新 版本 check for updates update version github", 5, func(_ *ui.Context) {
				a.checkForUpdates()
			})
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	if len(items) > 40 {
		items = items[:40]
	}
	return items
}

func (a *localTerm) paletteView(c *ui.Context) {
	p := &a.modals.palette
	open := p.open
	items := a.paletteItems(p.query)
	if p.selected >= len(items) {
		p.selected = max(0, len(items)-1)
	}
	if p.selected < 0 {
		p.selected = 0
	}

	ui.Modal(c, &open, func() {
		col := ui.Column(c).Width(520).MaxHeight(440).Gap(8)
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
				}
				return true
			case ui.KeyUp:
				if len(items) > 0 {
					p.selected = (p.selected - 1 + len(items)) % len(items)
				}
				return true
			case ui.KeyEnter:
				if len(items) > 0 && p.selected < len(items) {
					chosen := items[p.selected]
					p.open = false
					chosen.run(c)
				}
				return true
			}
			return false
		})
		col.Children(func() {
			input := ui.TextInput(c, &p.query).
				Label(a.tr("快速启动器", "Command Palette")).
				Placeholder(a.tr("搜索主机、目录、页签、SFTP 或快捷命令…", "Search hosts, directories, tabs, SFTP, or quick commands…")).
				FillWidth().AutoFocus()
			if p.focusInput {
				input.Focus()
				p.focusInput = false
			}
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(340).Children(func() {
				if len(items) == 0 {
					ui.Text(c, a.tr("没有匹配项", "No matching items")).TextColor(c.Theme().TextMuted).Margin(8)
					return
				}
				for i, item := range items {
					it := item
					idx := i
					selected := idx == p.selected
					row := ui.ButtonBase(c.Key(it.id + ":" + string(rune(idx)))).
						FillWidth().Height(34).PaddingX(10).Gap(10).AlignItems(ui.Center).
						Radius(5).Selected(selected).Background(ui.Transparent).
						Label(it.title).OnClick(func() {
						p.open = false
						it.run(c)
					})
					if selected {
						row.Background(c.Theme().Selection)
					} else if row.Hovered() {
						row.Background(c.Theme().SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, it.category).Width(42).Shrink(0).FontSize(interfaceTextSize(c, 11)).
							TextColor(c.Theme().Accent).Bold()
						ui.Text(c, it.title).SingleLine().FontSize(interfaceTextSize(c, 13)).
							TextColor(c.Theme().Text)
						ui.Spacer(c)
						if it.subtitle != "" {
							ui.Text(c, it.subtitle).SingleLine().FontSize(interfaceTextSize(c, 11)).
								TextColor(c.Theme().TextMuted)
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

func (a *localTerm) recentEntries() []store.Entry {
	var out []store.Entry
	for _, id := range a.settings.state.RecentConnections {
		e := a.tree.byID(id)
		if e.ID != "" && e.Kind != store.Category {
			out = append(out, e)
		}
		if len(out) >= 5 {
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
