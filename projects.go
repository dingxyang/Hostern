package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) sessionProject(s *session) string {
	if a.tree.byID(s.entryID).IsProject() {
		return s.entryID
	}
	return ""
}

func (a *localTerm) projectSession(id string) *session {
	for i := len(a.workspace.tabs) - 1; i >= 0; i-- {
		if a.sessionProject(a.workspace.tabs[i]) == id {
			return a.workspace.tabs[i]
		}
	}
	return nil
}

func (a *localTerm) syncProject() {
	if a.settings.prefs.ViewMode != viewModeProjects {
		return
	}
	if a.workspace.active != nil {
		a.workspace.projectID = a.sessionProject(a.workspace.active)
	} else if !a.tree.byID(a.workspace.projectID).IsProject() {
		a.workspace.projectID = ""
		a.activate(a.projectSession(""))
	}
}

func (a *localTerm) openProject(e store.Entry) {
	if p := a.probes.gitBranches[e.Path]; p != nil {
		p.checked = time.Time{}
	}
	if a.workspace.projectID == e.ID && a.workspace.active != nil {
		a.activate(a.workspace.active)
		return
	}
	a.workspace.projectID = e.ID
	if tab := a.projectSession(e.ID); tab != nil {
		a.activate(tab)
	} else if e.ID != "" {
		a.launch(e)
	} else {
		a.activate(nil)
	}
	if a.settings.statePath != "" && a.settings.state.ProjectID != a.workspace.projectID {
		next := a.settings.state.Clone()
		next.ProjectID = a.workspace.projectID
		a.saveAppStateAsync(nil, next)
	}
}

func (a *localTerm) setProjectVisible(c *ui.Context, e store.Entry, visible bool) {
	if a.tree.savingEntries {
		return
	}
	entries := a.tree.entries()
	i := a.tree.index(e.ID)
	if i < 0 {
		return
	}
	switch entries[i].Kind {
	case store.Local:
		entries[i].HiddenInProjects = !visible
	case store.Host:
		entries[i].InProjects = visible
	default:
		return
	}
	if err := a.setEntries(entries); err != nil {
		c.Toast(a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(err))
		return
	}
	if visible {
		a.openProject(entries[i])
	} else {
		a.syncProject()
	}
}

func (a *localTerm) projects(c *ui.Context) {
	entries := a.tree.entries()
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(54).Shrink(0).Background(c.Theme().Background).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(6, 0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
					a.projectTab(c.Key("general"), store.Entry{Name: a.tr("终端", "Terminals"), Kind: store.Host})
					for _, e := range entries {
						if e.IsProject() {
							a.projectTab(c.Key(struct{ ID string }{e.ID}), e)
						}
					}
					label := a.tr("添加项目", "Add project")
					iconButton(c.Key("add"), "＋", label).Size(36, 34).Margin(4, 0, 0).
						Border(1, c.Theme().Border).Menu(func(m *ui.Menu) { a.addProjectMenu(m, c) })
				})
			})
			ui.Column(c).Shrink(0).Padding(0, 8, 10).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
				if a.hasPendingUpdate() {
					tooltip := a.tr("发现新版本 ", "New version ") + formatVersionLabel(a.updates.availableVersion)
					onClick := a.checkForUpdates
					if a.updates.installed {
						tooltip = a.tr("新版本已下载，点击重启应用", "Update downloaded, click to restart")
						onClick = a.relaunchForUpdate
					}
					iconButton(c.Key("update"), "↑", tooltip).Size(36, 30).Background(c.Theme().Selection).OnClick(onClick)
				}
				iconButton(c.Key("settings"), "⚙", a.tr("设置", "Settings")).Size(36, 32).OnClick(a.openSettings)
			})
		})
		ui.Box(c).Width(1).Shrink(0).Background(c.Theme().Border)
		ui.Box(c).Grow(1).MinWidth(0).Children(func() { a.terminals(c) })
	})
}

type gitBranchProbe struct {
	head    sysenv.GitHead
	checked time.Time
	pending bool
}

func (a *localTerm) ensureGitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	if a.probes.gitBranches == nil {
		a.probes.gitBranches = make(map[string]*gitBranchProbe)
	}
	probe := a.probes.gitBranches[dir]
	if probe == nil {
		probe = &gitBranchProbe{}
		a.probes.gitBranches[dir] = probe
	}
	if !probe.pending && time.Since(probe.checked) >= 5*time.Second {
		probe.pending = true
		old := probe.head
		a.runTask(func() func() {
			head := sysenv.RefreshGitHead(dir, old)
			return func() { probe.pending = false; probe.checked = time.Now(); probe.head = head }
		})
	}
	return probe.head.Branch
}

func (a *localTerm) projectStatus(id string) (activeCount int, hasAlert bool) {
	for _, s := range a.workspace.tabs {
		if a.sessionProject(s) == id {
			activeCount++
			if s.hasBell || s.hasNotification {
				hasAlert = true
			}
		}
	}
	return activeCount, hasAlert
}

func (a *localTerm) projectTab(c *ui.Context, e store.Entry) {
	selected := a.workspace.projectID == e.ID
	title := e.ProjectTitle
	if title == "" {
		title = e.Name
	}
	label := title
	target := e.Path
	if e.Kind == store.Host {
		target = e.Host
	}
	if target != "" {
		label += " · " + target
	}
	if e.Kind == store.Local && e.Path != "" {
		if branch := a.ensureGitBranch(e.Path); branch != "" {
			label += " · ⎇ " + branch
		}
	}
	sessionCount, hasAlert := a.projectStatus(e.ID)
	theme := c.Theme()
	tile := ui.ButtonBase(c).Size(36, 36).Center().Radius(7).Role(ui.RoleTab).
		Label(title).Tooltip(label).Selected(selected).Background(theme.Surface).
		OnClick(func() { a.openProject(e) })
	color := theme.TextMuted
	if selected {
		tile.Background(theme.Selection)
		color = theme.Text
	} else if tile.Hovered() {
		tile.Background(theme.SurfaceHover)
	}
	bitmap := a.tree.projectBitmap(e)
	tile.Children(func() {
		if selected {
			ui.Box(c).Absolute().Left(0).Top(8).Bottom(8).Width(2).Background(theme.Focus)
		}
		if bitmap != nil {
			ui.Image(c, bitmap).Size(24, 24).Fit(ui.Contain)
		} else if e.ProjectIcon != "" {
			ui.Text(c, e.ProjectIcon).SingleLine().MaxWidth(32).FontSize(interfaceTextSize(c, 16)).TextColor(color)
		} else if e.ID != "" {
			initials := []rune(strings.TrimSpace(title))
			ui.Text(c, string(initials[:min(2, len(initials))])).FontSize(interfaceTextSize(c, 12)).Bold().TextColor(color)
		} else {
			connectionIcon(c, store.Host, color)
		}
		if hasAlert && !selected {
			ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).Radius(3).Background(theme.Accent)
		}
		if sessionCount > 0 {
			ui.Box(c).Absolute().Bottom(1).Right(2).Padding(0, 3).Radius(3).Background(theme.Background).Children(func() {
				ui.Text(c, strconv.Itoa(sessionCount)).FontSize(9).Bold().TextColor(theme.TextMuted)
			})
		}
	})
	if e.ID != "" {
		tile.ContextMenu(func(m *ui.Menu) {
			if m.Item(a.tr("打开终端", "Open terminal")).Chosen() {
				a.launch(e)
			}
			if e.Kind == store.Host && m.Item(a.tr("打开 SFTP", "Open SFTP")).Chosen() {
				a.launchSFTP(e)
			}
			if e.Kind == store.Local {
				if m.Item(a.tr("打开本地目录", "Open local directory")).Disabled(!filepath.IsAbs(e.Path)).Chosen() {
					a.openDirectory(c, e.Path)
				}
				a.directoryAgentMenu(c, m, e)
			}
			m.Separator()
			if m.Item(a.tr("编辑配置", "Edit configuration")).Chosen() {
				a.editEntry(e.ID)
			}
			if m.Item(a.tr("关闭项目页签", "Close project tab")).Disabled(a.tree.savingEntries).Chosen() {
				a.setProjectVisible(c, e, false)
			}
		})
	}
}

func (a *localTerm) addProjectMenu(m *ui.Menu, c *ui.Context) {
	entries := a.tree.entries()
	disabled := a.tree.storeError != nil || a.tree.savingEntries
	for _, item := range []struct {
		kind  store.EntryKind
		label string
	}{
		{store.Local, a.tr("添加本地工作目录…", "Add local directory…")},
		{store.Host, a.tr("新建连接配置…", "New connection configuration…")},
	} {
		if m.Item(item.label).Disabled(disabled).Chosen() {
			a.newEntry(item.kind, store.Entry{}, true)
			a.modals.editor.addToProjects = true
			a.modals.editor.entry.InProjects = item.kind == store.Host
		}
	}
	available := func(e store.Entry) bool { return e.Kind == store.Host && !e.InProjects }
	m.Submenu(a.tr("添加已有连接配置", "Add existing connection"), func(sub *ui.Menu) {
		for _, e := range entries {
			if available(e) && sub.Item(e.Name+" · "+e.Host).Chosen() {
				a.setProjectVisible(c, e, true)
			}
		}
	}).Disabled(disabled || !slices.ContainsFunc(entries, available))
	hiddenDirectory := func(e store.Entry) bool { return e.Kind == store.Local && e.HiddenInProjects }
	m.Submenu(a.tr("恢复本地工作目录", "Restore local directory"), func(sub *ui.Menu) {
		for _, e := range entries {
			if hiddenDirectory(e) && sub.Item(e.Name+" · "+e.Path).Chosen() {
				a.setProjectVisible(c, e, true)
			}
		}
	}).Disabled(disabled || !slices.ContainsFunc(entries, hiddenDirectory))
}
