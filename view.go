package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) view(c *ui.Context) {
	a.workspace.windowW, a.workspace.windowH = c.Size()
	a.applyTheme(c)
	if a.workspace.openOnStart {
		a.workspace.openOnStart = false
		if a.settings.prefs.HerdrCore && len(a.settings.state.Workspace) > 0 {
			a.workspace.restorePending = true
			a.refreshHerdrState()
		} else if !a.settings.prefs.SkipStartupTerminal {
			a.openLocal(c)
		}
	}
	for _, message := range a.workspace.terminalErrors {
		c.Toast(message)
	}
	a.workspace.terminalErrors = nil
	modalOpen := a.hasOpenModal()
	if a.workspace.wasModalOpen && !modalOpen && a.workspace.active != nil {
		a.focusActiveTerminal()
	}
	a.workspace.wasModalOpen = modalOpen
	a.handleShortcuts(c)
	ui.Column(c).Fill().Children(func() {
		if a.settings.open {
			a.settingsToolbar(c)
		} else {
			a.windowToolbar(c)
		}
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(c.Theme().Border)
		ui.Box(c).Grow(1).MinHeight(0).Children(func() {
			if a.settings.open {
				a.settingsView(c)
			} else if a.settings.prefs.ViewMode == viewModeProjects {
				a.projects(c)
			} else if a.settings.prefs.ViewMode == viewModeMinimal || a.workspace.sidebarHidden {
				a.terminals(c)
			} else {
				split := ui.Split(c, &a.workspace.sidebar, func() { a.connections(c) }, func() { a.terminals(c) }).Fill()
				if split.Changed() && a.settings.statePath != "" {
					next := a.settings.state.Clone()
					next.SidebarWidth = a.workspace.sidebar
					a.saveAppStateAsync(c, next)
				}
			}
		})
	})
	if a.modals.editor != nil && a.modals.editor.open {
		a.entryForm(c, a.modals.editor)
	}
	if a.modals.confirm {
		a.confirmDelete(c)
	}
	if a.modals.confirmCloseOpen || a.modals.confirmQuit {
		a.confirmCloseSessionModal(c)
	}
	if picker := a.modals.tabColorPicker; picker != nil && picker.open {
		a.tabColorView(c, picker)
	}
	if form := a.modals.tabTitle; form != nil && form.open {
		a.tabTitleView(c, form)
	}
	if form := a.modals.quickCommandForm; form != nil && form.open {
		a.quickCommandView(c, form)
	}
	if a.modals.palette.open {
		a.paletteView(c)
	}
	if form := a.modals.sshImport; form != nil && form.open {
		a.sshImportView(c, form)
	}
	if a.modals.sshPaste != nil {
		a.sshPasteView(c)
	}
	if a.herdr.modalOpen {
		a.herdrModalView(c)
	}
}

func (a *localTerm) windowToolbar(c *ui.Context) {
	bar := c.TitleBar()
	label := a.tr("隐藏侧栏", "Hide sidebar")
	if a.workspace.sidebarHidden || a.settings.prefs.ViewMode == viewModeProjects || a.settings.prefs.ViewMode == viewModeMinimal {
		label = a.tr("显示侧栏", "Show sidebar")
	}
	const controlWidth = 30
	const leftPadding = 8
	controlsEnd := bar.Left + leftPadding + controlWidth
	tabStart := controlsEnd
	if a.settings.prefs.ViewMode != viewModeProjects && a.settings.prefs.ViewMode != viewModeMinimal && !a.workspace.sidebarHidden {
		tabStart = max(tabStart, a.workspace.sidebar+1)
	}
	ui.Row(c).Height(max(bar.Height, 32)).Shrink(0).AlignItems(ui.Center).
		Padding(0, bar.Right+8, 0, bar.Left+leftPadding).Background(c.Theme().Background).DragWindow().Children(func() {
		button := ui.ButtonBase(c).Size(controlWidth, 26).Shrink(0).Radius(5).Label(label).Tooltip(label).OnClick(a.toggleSidebar)
		if button.Hovered() {
			button.Background(c.Theme().SurfaceHover)
		}
		button.Children(func() {
			color := c.Theme().TextMuted
			ui.Box(c).Size(18, 16).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, color, 3, 1.3)
				p.Line(r.X+6.5, r.Y+1.5, r.X+6.5, r.Y+r.H-1.5, 1.3, color)
			})
		})
		if tabStart > controlsEnd {
			ui.Box(c).Width(tabStart - controlsEnd).Shrink(0)
		}
		a.terminalTabs(c)
		if a.workspace.sidebarHidden || a.settings.prefs.ViewMode == viewModeProjects || a.settings.prefs.ViewMode == viewModeMinimal {
			ui.Spacer(c)
			a.herdrStatusButton(c, true)
		}
	})
}

func (a *localTerm) connections(c *ui.Context) {
	disabled := a.tree.storeError != nil
	ui.Column(c).Fill().Background(c.Theme().Background).ContextMenu(func(m *ui.Menu) {
		if m.Item(a.tr("打开本地终端", "Open local terminal")).Chosen() {
			a.openLocal(c)
		}
		a.newEntryMenu(m, store.Entry{}, disabled)
		m.Separator()
		if m.Item(a.tr("从 ~/.ssh/config 导入…", "Import from ~/.ssh/config…")).Disabled(disabled).Chosen() {
			a.openSSHConfigImport()
		}
		if m.Item(a.tr("导出连接备份…", "Export Connections Backup…")).Disabled(disabled).Chosen() {
			a.exportConnectionsBackup(c)
		}
		if m.Item(a.tr("导入连接备份…", "Import Connections Backup…")).Disabled(disabled).Chosen() {
			a.importConnectionsBackup(c)
		}
		m.Separator()
		if m.Item(a.tr("隐藏侧栏", "Hide sidebar")).Chosen() {
			a.toggleSidebar()
		}
	}).Children(func() {
		ui.Row(c).Height(44).Shrink(0).PaddingX(12).AlignItems(ui.Center).Gap(8).Children(func() {
			label := a.tr("搜索连接", "Search connections")
			ui.TextInput(c, &a.tree.search).Label(label).Placeholder(label).
				Grow(1).MinWidth(0).Disabled(disabled)
			iconButton(c, "＋", a.tr("＋ 新建", "＋ New")).Disabled(disabled).OnClick(a.addEntry)
		})
		if disabled {
			ui.Text(c, a.tr("无法读取连接树", "Could not load connections")).Bold().Margin(16, 14, 0)
			ui.Text(c, a.formatError(a.tree.storeError)).TextColor(c.Theme().Danger).Margin(6, 14, 14)
			ui.Spacer(c)
		} else {
			scroll := ui.Scroll(c).Grow(1).MinHeight(0).Padding(0, 10, 10)
			var drop store.Drop
			scroll.Children(func() {
				searching := strings.TrimSpace(a.tree.search) != ""
				if a.tree.sections[0] == nil || a.tree.projectionTree != a.tree.tree || a.tree.projectionSearch != a.tree.search {
					a.tree.sections = splitConnectionTrees(a.filteredConnections())
					a.tree.projectionTree, a.tree.projectionSearch = a.tree.tree, a.tree.search
				}
				sections := a.tree.sections
				if searching && len(sections[0][""])+len(sections[1][""])+len(sections[2][""]) == 0 {
					ui.Text(c, a.tr("没有匹配的连接", "No matching connections")).TextColor(c.Theme().TextMuted).Margin(6)
				}

				titles := [...]string{
					a.tr("本地目录", "Local directories"),
					a.tr("远程主机", "Remote hosts"),
					a.tr("分组", "Groups"),
				}
				for i, children := range sections {
					if len(children[""]) == 0 {
						continue
					}
					if i < len(a.tree.collapsedSections) && !searching {
						if !connectionSectionToggle(c.Key(titles[i]), titles[i], &a.tree.collapsedSections[i]) {
							continue
						}
					} else {
						connectionSectionTitle(c.Key(titles[i]), titles[i])
					}
					tree := ui.TreeBase(c.Key(titles[i] + "-tree"))
					tree.Root.Children(func() { a.treeItems(c, tree, children, "", &drop) })
				}
				if !searching {
					a.recentConnectionRows(c.Key("recent"))
				}
			})
			if !a.tree.savingEntries {
				if source, ok := ui.Drop[connectionDrag](scroll); ok {
					drop = store.Drop{Source: string(source), Position: store.MoveInside}
				}
				if drop.Source != "" {
					a.moveConnection(c, drop)
				}
			}
		}
		ui.Row(c).Height(44).Shrink(0).PaddingX(12).AlignItems(ui.Center).Gap(6).Children(func() {
			iconButton(c, "⚙", a.tr("设置", "Settings")).Size(30, 30).OnClick(a.openSettings)
			a.herdrStatusButton(c, false)
			if a.hasPendingUpdate() {
				label := a.tr("更新 ", "Update ") + formatVersionLabel(a.updates.availableVersion)
				tooltip := a.tr("发现新版本，点击查看更新", "New version available, click to update")
				onClick := a.checkForUpdates
				if a.updates.installed {
					label = a.tr("重启更新", "Restart")
					tooltip = a.tr("新版本已下载，点击重启应用", "Update downloaded, click to restart")
					onClick = a.relaunchForUpdate
				}
				btn := ui.ButtonBase(c.Key("update-status")).Height(26).PaddingX(8).Radius(5).Center().
					Label(label).Tooltip(tooltip).Background(c.Theme().Selection).OnClick(onClick)
				if btn.Hovered() {
					btn.Background(c.Theme().SurfaceHover)
				}
				btn.Children(func() {
					ui.Text(c, "↑ "+label).SingleLine().FontSize(interfaceTextSize(c, 11)).Bold().TextColor(c.Theme().Accent)
				})
			}
			ui.Spacer(c)
			iconButton(c, "⋯", a.tr("导入与备份", "Import & Backup")).Size(30, 30).Menu(func(m *ui.Menu) {
				if m.Item(a.tr("从 ~/.ssh/config 导入…", "Import from ~/.ssh/config…")).Disabled(disabled).Chosen() {
					a.openSSHConfigImport()
				}
				m.Separator()
				if m.Item(a.tr("导出连接备份…", "Export Connections Backup…")).Disabled(disabled).Chosen() {
					a.exportConnectionsBackup(c)
				}
				if m.Item(a.tr("导入连接备份…", "Import Connections Backup…")).Disabled(disabled).Chosen() {
					a.importConnectionsBackup(c)
				}
			})
		})
	})
}

const (
	connectionSectionFontSize = 12.5
	connectionItemIndent      = 18
)

func connectionSectionTitle(c *ui.Context, title string) {
	ui.Text(c, title).FontSize(interfaceTextSize(c, connectionSectionFontSize)).
		TextColor(c.Theme().TextMuted).Margin(6, 6, 2)
}

func connectionSectionToggle(c *ui.Context, title string, collapsed *bool) bool {
	theme := c.Theme()
	fontSize := interfaceTextSize(c, connectionSectionFontSize)
	button := ui.ButtonBase(c).FillWidth().Height(max(24, fontSize+8)).Shrink(0).Margin(4, 0, 0).
		PaddingX(6).Gap(4).Justify(ui.Start).AlignItems(ui.Center).
		Radius(5).Background(ui.Transparent).Role(ui.RoleDisclosure).Label(title)
	if button.Clicked() {
		*collapsed = !*collapsed
	}
	button.Expanded(!*collapsed)
	if button.Hovered() {
		button.Background(theme.SurfaceHover)
	}
	button.Children(func() {
		connectionChevron(c, !*collapsed)
		ui.Text(c, title).FontSize(fontSize).TextColor(theme.TextMuted)
	})
	return !*collapsed
}

func connectionChevron(c *ui.Context, open bool) ui.Element {
	color := c.Theme().TextMuted
	return ui.Box(c).Size(12, 16).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X+r.W/2, r.Y+r.H/2
		var path ui.Path
		if open {
			path.MoveTo(x-3, y-1.5).LineTo(x, y+1.5).LineTo(x+3, y-1.5)
		} else {
			path.MoveTo(x-1.5, y-3).LineTo(x+1.5, y).LineTo(x-1.5, y+3)
		}
		p.StrokePath(&path, 1.5, color)
	})
}

func (a *localTerm) recentConnectionRows(c *ui.Context) {
	entries := a.recentEntries()
	if len(entries) == 0 {
		return
	}
	title := a.tr("最近", "Recent")
	if !connectionSectionToggle(c.Key(title), title, &a.tree.recentCollapsed) {
		return
	}
	theme := c.Theme()
	nameSize := interfaceTextSize(c, 12)
	for _, entry := range entries {
		key := c.Key(entry.ID)
		btn := ui.ButtonBase(key).FillWidth().Height(max(26, nameSize+8)).
			Padding(0, 8, 0, connectionItemIndent).Justify(ui.Start).AlignItems(ui.Center).
			Radius(5).Background(ui.Transparent).Label(entry.Name).Tooltip(entry.Name)
		if btn.Shortcut(0, ui.KeyEnter) {
			a.launch(entry)
		}
		pressKey := "recent:" + entry.ID
		if btn.DoubleClicked() {
			a.tree.doublePress = pressKey
		}
		clicked := btn.Clicked()
		if a.tree.doublePress == pressKey && (clicked || !btn.Pressed()) {
			a.tree.doublePress = ""
			if clicked {
				a.launch(entry)
			}
		}
		if clicked {
			a.selectConnection(c, entry.ID)
		}
		selected := entry.ID == a.tree.selected
		btn.Selected(selected)
		if selected {
			btn.Background(theme.Selection).TextColor(theme.Text)
		} else if btn.Hovered() {
			btn.Background(theme.SurfaceHover)
		}
		btn.Children(func() {
			ui.Text(key, entry.Name).SingleLine().MinWidth(0).FontSize(nameSize)
		})
	}
}

// splitConnectionTrees projects the saved tree into local, remote, and empty groups.
func splitConnectionTrees(entries []store.Entry) [3]map[string][]store.Entry {
	children := make(map[string][]store.Entry)
	for _, entry := range entries {
		children[entry.Parent] = append(children[entry.Parent], entry)
	}

	const (
		localSection = iota
		remoteSection
		emptySection
	)
	kinds := make(map[string]uint8, len(entries))
	var collectKinds func(string) uint8
	collectKinds = func(parent string) uint8 {
		var mask uint8
		for _, entry := range children[parent] {
			switch entry.Kind {
			case store.Local:
				kinds[entry.ID] = 1<<localSection | collectKinds(entry.ID)
			case store.Host:
				kinds[entry.ID] = 1 << remoteSection
			case store.Category:
				kinds[entry.ID] = collectKinds(entry.ID)
			}
			mask |= kinds[entry.ID]
		}
		return mask
	}
	collectKinds("")

	var sections [3]map[string][]store.Entry
	for i := range sections {
		sections[i] = make(map[string][]store.Entry)
	}
	var project func(string, int)
	project = func(parent string, fallback int) {
		for _, entry := range children[parent] {
			mask := kinds[entry.ID]
			if mask == 0 {
				mask = 1 << fallback
			}
			first := -1
			for i, section := range sections {
				if mask&(1<<i) != 0 {
					section[parent] = append(section[parent], entry)
					if first == -1 {
						first = i
					}
				}
			}
			if entry.Kind != store.Host {
				project(entry.ID, first)
			}
		}
	}
	project("", emptySection)
	return sections
}

func (a *localTerm) filteredConnections() []store.Entry {
	entries := a.tree.entries()
	query := strings.ToLower(strings.TrimSpace(a.tree.search))
	if query == "" {
		return entries
	}
	included := make(map[string]bool)
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Name+" "+e.Host+" "+e.Path), query) {
			for id := e.ID; id != "" && !included[id]; id = a.tree.byID(id).Parent {
				included[id] = true
			}
		}
	}
	var matches []store.Entry
	for _, e := range entries {
		if included[e.ID] {
			matches = append(matches, e)
		}
	}
	return matches
}

func (a *localTerm) newEntryMenu(m *ui.Menu, target store.Entry, disabled bool) {
	for _, item := range []struct {
		kind  store.EntryKind
		label string
	}{
		{store.Category, a.tr("新建分组", "New group")},
		{store.Host, a.tr("新建连接", "New connection")},
		{store.Local, a.tr("新建本地工作目录", "New local directory")},
	} {
		if m.Item(item.label).Disabled(disabled).Chosen() {
			a.newEntry(item.kind, target, true)
		}
	}
}

func iconButton(c *ui.Context, glyph, label string) ui.Element {
	button := ui.ButtonBase(c).Size(24, 24).Radius(5).Label(label).Tooltip(label)
	if button.Hovered() {
		button.Background(c.Theme().SurfaceHover)
	}
	button.Children(func() {
		ui.Text(c, glyph).FontSize(interfaceTextSize(c, 16)).TextColor(c.Theme().TextMuted)
	})
	return button
}

func (a *localTerm) treeItems(c *ui.Context, parts ui.TreeParts, children map[string][]store.Entry, parent string, drop *store.Drop) {
	tree := a.tree.ensure()
	theme := c.Theme()
	for _, e := range children[parent] {
		var open *bool
		if e.Kind == store.Category || len(children[e.ID]) > 0 {
			open = a.expansion(e.ID)
			if strings.TrimSpace(a.tree.search) != "" {
				open = new(true)
			}
		}
		key := c.Key(e.ID)
		item := parts.Item(open)
		row := item.Row.Height(theme.Space(7)).Gap(theme.Space(0.5)).AlignItems(ui.Center).
			Padding(0, theme.Space(2)).PaddingStart(connectionItemIndent + theme.Space(4*float32(item.Depth())))
		if e.Kind != store.Category {
			target := e.Path
			if e.Kind == store.Host {
				target = e.Host
			}
			row.Tooltip(target)
			if row.Shortcut(0, ui.KeyEnter) {
				a.launch(e)
			}
		}
		// MyGo reports a double-click on press, before it can distinguish a drag.
		if row.DoubleClicked() {
			a.tree.doublePress = e.ID
		}
		clicked := row.Clicked()
		if a.tree.doublePress == e.ID && (clicked || !row.Pressed()) {
			a.tree.doublePress = ""
			if clicked {
				if e.Kind == store.Category {
					*open = !*open
				} else {
					a.launch(e)
				}
			}
		}
		if clicked {
			a.selectConnection(c, e.ID)
		}
		selected := e.ID == a.tree.selected
		row.Radius(5).Selected(selected).Label(e.Name).Children(func() {
			iconColor := c.Theme().TextMuted
			if selected {
				iconColor = c.Theme().Text
			}
			connectionIcon(key, e.Kind, iconColor)
			ui.Text(key, e.Name).SingleLine().MinWidth(0)
			if open != nil && connectionChevron(key, *open).Clicked() {
				*open = !*open
			}
		})
		if selected {
			row.Background(c.Theme().Selection).TextColor(c.Theme().Text)
		} else if row.Hovered() {
			row.Background(theme.SurfaceHover)
		}
		if !a.tree.savingEntries {
			row.Drag(connectionDrag(e.ID))
			source, dropped := ui.Drop[connectionDrag](row)
			if !dropped {
				source, _ = ui.DragOver[connectionDrag](row)
			}
			if source != "" {
				_, y, _ := row.PointerPosition()
				height := row.Bounds().H
				position := store.MoveBefore
				switch {
				case e.CanContain(a.tree.byID(string(source)).Kind) && y >= height/4 && y < 3*height/4:
					position = store.MoveInside
				case y >= height/2:
					position = store.MoveAfter
				}
				target := store.Drop{Source: string(source), Target: e.ID, Position: position}
				if dropped {
					*drop = target
				} else if _, _, ok := tree.Destination(target); ok {
					row.DrawOver(func(p *ui.Painter, r ui.Rect) {
						color := c.Theme().Accent
						if position == store.MoveInside {
							p.Stroke(r, color, 5, 1.5)
						} else {
							y := r.Y + 1
							if position == store.MoveAfter {
								y = r.Y + r.H - 1
							}
							p.Line(r.X+2, y, r.X+r.W-2, y, 2, color)
						}
					})
				}
			}
		}
		menu := func(m *ui.Menu) {
			if e.Kind != store.Category {
				if m.Item(a.tr("打开终端", "Open terminal")).Chosen() {
					a.launch(e)
				}
				if e.Kind == store.Local && m.Item(a.tr("打开本地目录", "Open local directory")).Disabled(!filepath.IsAbs(e.Path)).Chosen() {
					a.openDirectory(c, e.Path)
				}
				if e.Kind == store.Host && m.Item(a.tr("打开 SFTP", "Open SFTP")).Chosen() {
					a.launchSFTP(e)
				}
				m.Separator()
			}
			if e.Kind == store.Local && m.Item(a.tr("添加子目录…", "Add subdirectory…")).Disabled(a.tree.savingEntries).Chosen() {
				a.newEntry(store.Local, e, true)
				a.modals.editor.entry.Parent = e.ID
			}
			a.newEntryMenu(m, e, false)
			m.Separator()
			if m.Item(a.tr("编辑", "Edit")).Chosen() {
				a.editEntry(e.ID)
			}
			if e.Kind != store.Category && m.Item(a.tr("复制配置", "Duplicate")).Disabled(a.tree.savingEntries).Chosen() {
				a.cloneEntry(c, e)
			}
			if m.Item(a.tr("删除", "Delete")).Disabled(a.tree.savingEntries).Chosen() {
				a.modals.deleteID, a.modals.confirm = e.ID, true
			}
		}
		row.ContextMenu(menu)
		showActions := selected || row.Hovered() || row.FocusWithin()
		row.Children(func() {
			ui.Spacer(key)
			button := iconButton(key, "⋯", a.tr("更多操作", "More actions")).Menu(menu)
			// Keep the menu owner in the tree while the native menu tracks the pointer.
			if !showActions {
				button.Invisible()
			}
		})
		item.Group(func() { a.treeItems(c, parts, children, e.ID, drop) })
	}
}

func connectionIcon(c *ui.Context, kind store.EntryKind, color ui.Color) {
	ui.Box(c).Size(16, 16).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X, r.Y
		const stroke = 1.25
		switch kind {
		case store.Category, store.Local:
			var folder ui.Path
			folder.MoveTo(x+1.5, y+13).LineTo(x+1.5, y+3).LineTo(x+6, y+3).
				LineTo(x+8, y+5).LineTo(x+14.5, y+5).LineTo(x+14.5, y+13).Close()
			p.StrokePath(&folder, stroke, color)
		case store.Host:
			p.Stroke(ui.Rect{X: x + 2, Y: y + 2, W: 12, H: 5}, color, 1.5, stroke)
			p.Stroke(ui.Rect{X: x + 2, Y: y + 9, W: 12, H: 5}, color, 1.5, stroke)
			p.Fill(ui.Rect{X: x + 4.25, Y: y + 3.75, W: 1.5, H: 1.5}, color, 0.75)
			p.Fill(ui.Rect{X: x + 4.25, Y: y + 10.75, W: 1.5, H: 1.5}, color, 0.75)
			p.Line(x+8.5, y+4.5, x+11.5, y+4.5, stroke, color)
			p.Line(x+8.5, y+11.5, x+11.5, y+11.5, stroke, color)
		}
	})
}

func (a *localTerm) moveConnection(c *ui.Context, drop store.Drop) {
	nextTree, err := store.NewTree(a.tree.entries())
	if err != nil {
		c.Toast(a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(err))
		return
	}
	parent, changed := nextTree.Move(drop)
	if !changed {
		return
	}
	if err := a.saveEntriesAsync(nextTree); err != nil {
		c.Toast(a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(err))
		return
	}
	if drop.Position == store.MoveInside && parent != "" {
		*a.expansion(parent) = true
	}
}

const terminalTabContentHeight = 31

func (a *localTerm) terminalTabs(c *ui.Context) {
	ui.Row(c).Height(terminalTabContentHeight).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Height(terminalTabContentHeight).AlignItems(ui.Center).Gap(3).Children(func() {
				// Tab menus can reorder or close sessions while their headers are built.
				for _, s := range slices.Clone(a.workspace.tabs) {
					if a.settings.prefs.ViewMode != viewModeProjects || a.sessionProject(s) == a.workspace.projectID {
						a.tabHeader(c.Key(s), s)
					}
				}
			})
		})
		iconButton(c, "＋", a.tr("新建终端", "New terminal")).Shrink(0).
			Menu(func(m *ui.Menu) { a.newTerminalMenu(c, m) })
	})
}

func (a *localTerm) terminals(c *ui.Context) {
	ui.Column(c).Fill().Background(a.workspace.consoleTheme.Background).Children(func() {
		ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Clip().Children(func() {
			if a.workspace.active == nil {
				return
			}
			current := a.workspace.active
			if current.files != nil {
				a.fileBrowser(c.Key(current), current)
				return
			}
			if current.preview != nil {
				a.filePreviewView(c.Key(current.preview), current.preview)
				return
			}
			if current.rootPane == nil && current.term == nil {
				ui.Text(c, a.tr("正在启动终端…", "Starting terminal…")).TextColor(c.Theme().TextMuted).Margin(12)
				return
			}
			a.renderTerminalSearch(c.Key(struct{ search *session }{current}), current)
			ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Children(func() {
				a.renderPaneNode(c.Key(struct{ pane *session }{current}), current, current.ensureRootPane())
			})
		})
	})
}

func (a *localTerm) tabHeader(c *ui.Context, s *session) {
	active := a.workspace.active == s
	theme := c.Theme()
	color := theme.TextMuted
	row := ui.Row(c).Height(terminalTabContentHeight).MaxWidth(200).Shrink(0).AlignItems(ui.Center).Padding(0, 4, 0, 0).
		ContextMenu(func(m *ui.Menu) { a.tabMenu(m, s) })
	if row.Hovered() || active {
		color = theme.Text
	}
	if active && a.workspace.focusTab {
		row.ScrollIntoView()
	}
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		const inset = 7
		p.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + inset, W: 1, H: r.H - 2*inset}, theme.Border, 0)
		if active {
			p.Fill(ui.Rect{X: r.X + inset, Y: r.Y + r.H - 2, W: r.W - 2*inset, H: 2}, theme.Focus, 0)
		}
	})
	row.Children(func() {
		tab := ui.ButtonBase(c).MinWidth(0).Height(terminalTabContentHeight-2).Padding(0, 4, 0, 8).
			AlignItems(ui.Center).Gap(5).Role(ui.RoleTab).Selected(active).Background(ui.Transparent).FocusRing(false).Label(s.name).Tooltip(s.name).
			Drag(tabDrag{session: s}).
			OnClick(func() { a.activate(s) })
		tab.Children(func() {
			if tab.FocusVisible() {
				ui.Box(c).Absolute().Top(3).Bottom(3).Left(2).Right(1).Border(1, theme.Focus)
			}
			if s.tabColor != ui.Transparent {
				tabColorSwatch(c, s.tabColor, 10, 2)
			}
			if s.pinned {
				ui.Box(c).Size(10, 12).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
					x, y := r.X, r.Y
					p.Line(x+2, y+2, x+8, y+2, 1, color)
					p.Line(x+3.5, y+2, x+2, y+7.5, 1, color)
					p.Line(x+6.5, y+2, x+8, y+7.5, 1, color)
					p.Line(x+2, y+7.5, x+8, y+7.5, 1, color)
					p.Line(x+5, y+7.5, x+5, y+11, 1, color)
				})
			}
			label := ui.Text(c, s.name).SingleLine().MinWidth(0).FontSize(interfaceTextSize(c, 12)).TextColor(color)
			if active {
				label.Bold()
			}
			if status := a.tabHerdrStatus(s); status != nil {
				label, color := a.herdrStatusLabel(status)
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(color).Tooltip(label)
				tab.Tooltip(s.name + " · " + label)
			} else if !active && (s.hasNotification || s.hasBell) {
				dotColor := theme.Focus
				if s.hasNotification {
					dotColor = theme.Accent
				}
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(dotColor)
			}
		})
		closeButton := ui.ButtonBase(c).Size(22, 22).Shrink(0).Center().Background(ui.Transparent).FocusRing(false).
			Label(a.tr("关闭 ", "Close ") + s.name).Tooltip(a.tr("关闭页签", "Close tab")).
			OnClick(func() { a.requestCloseTab(s) })
		closeColor := theme.TextMuted
		if closeButton.Hovered() {
			closeColor = theme.Text
		}
		closeButton.Children(func() {
			if closeButton.FocusVisible() {
				ui.Box(c).Absolute().Top(1).Bottom(1).Left(1).Right(1).Border(1, theme.Focus)
			}
			ui.Box(c).Size(10, 10).Draw(func(p *ui.Painter, r ui.Rect) {
				var cross ui.Path
				cross.MoveTo(r.X+2, r.Y+2).LineTo(r.X+8, r.Y+8)
				cross.MoveTo(r.X+8, r.Y+2).LineTo(r.X+2, r.Y+8)
				p.StrokePath(&cross, 1.4, closeColor)
			})
		})
	})
	if dragged, dropped := ui.Drop[tabDrag](row); dropped && dragged.session != nil && dragged.session != s {
		x, _, _ := row.PointerPosition()
		a.reorderTab(dragged.session, s, x >= row.Bounds().W/2)
	} else if over, isOver := ui.DragOver[tabDrag](row); isOver && over.session != nil && over.session != s && over.session.pinned == s.pinned {
		x, _, _ := row.PointerPosition()
		after := x >= row.Bounds().W/2
		row.DrawOver(func(p *ui.Painter, r ui.Rect) {
			edgeX := r.X + 1
			if after {
				edgeX = r.X + r.W - 2
			}
			p.Line(edgeX, r.Y+4, edgeX, r.Y+r.H-4, 2, theme.Accent)
		})
	}
}

func formInput(c *ui.Context, label string, value *string, hint string) ui.Element {
	var input ui.Element
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
		input = ui.TextInput(c, value).Label(label).Placeholder(hint).FillWidth()
	})
	return input
}

func formCard(c *ui.Context, title string, body func()) {
	theme := c.Theme()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(interfaceTextSize(c, 11)).Bold().TextColor(theme.TextMuted).Margin(0, 2)
		}
		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).
			Background(theme.Surface).Border(1, theme.Border).Radius(8).Children(body)
	})
}

func (a *localTerm) entrySubtitle(kind store.EntryKind) string {
	switch kind {
	case store.Category:
		return a.tr("用于在侧边栏中归类和整理连接条目。", "Organize connections into groups in the sidebar.")
	case store.Host:
		return a.tr("配置 SSH 主机连接、密钥认证与高级转发选项。", "Configure SSH host connection, key authentication, and advanced options.")
	default:
		return a.tr("指定本地工作目录以及打开终端时执行的命令。", "Choose a local working directory and optional startup command.")
	}
}

func entryModalSize(kind store.EntryKind, windowWidth, windowHeight, margin float32) (width, bodyHeight float32) {
	if kind == store.Category {
		width = 480
	} else {
		width = max(720, min(920, windowWidth*0.68))
	}
	width = max(0, min(width, windowWidth-margin))
	bodyHeight = max(380, min(620, windowHeight*0.56))
	bodyHeight = min(bodyHeight, max(240, windowHeight-260))
	return width, bodyHeight
}

func (a *localTerm) entryForm(c *ui.Context, form *editor) {
	open := form.open
	theme := c.Theme()
	windowWidth, windowHeight := c.Size()
	modalWidth, bodyHeight := entryModalSize(form.entry.Kind, windowWidth, windowHeight, theme.Space(20))
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(modalWidth).MinHeight(0).Shrink(1).Disabled(a.tree.savingEntries).Children(func() {
			title := a.tr("新建条目", "New connection")
			switch {
			case form.add && form.fixedKind:
				title = a.tr("新建", "New ") + a.kindLabel(form.entry.Kind)
			case !form.add:
				title = a.tr("编辑", "Edit ") + a.kindLabel(form.entry.Kind)
			}
			// Header
			ui.Column(c).FillWidth().Shrink(0).Gap(8).Padding(0, 0, 10).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Text(c, title).FontSize(interfaceTextSize(c, 17)).Bold()
					ui.Text(c, a.entrySubtitle(form.entry.Kind)).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
				})
				if form.add && !form.fixedKind {
					ui.Row(c).FillWidth().Children(func() {
						settingsSegmented(c, func() {
							for _, kind := range []store.EntryKind{store.Category, store.Host, store.Local} {
								settingsSegmentButton(c.Key(kind), a.kindLabel(kind), form.entry.Kind == kind, func() {
									form.entry.Kind, form.error, form.focusName, form.page = kind, "", true, connectionGeneral
									if kind == store.Host {
										a.refreshSSHIdentities()
									}
								})
							}
						})
					})
				}
				if form.add && form.entry.Parent != "" {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(6).AlignItems(ui.Center).Gap(8).
						Background(theme.Surface).Border(1, theme.Border).Children(func() {
						dest := a.tr("添加到「", "Add to “") + a.tree.byID(form.entry.Parent).Name + a.tr("」", "”")
						if form.atRoot {
							dest = a.tr("添加到根层", "Add at top level")
						}
						ui.Text(c, dest).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted).SingleLine().Grow(1).MinWidth(0)
						ui.Checkbox(c, &form.atRoot, a.tr("放在根层", "Add at top level"))
					})
				}
			})
			ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)

			a.connectionEditorBody(c, form, bodyHeight)

			if form.error != "" {
				ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
				ui.Row(c).FillWidth().Shrink(0).Padding(8, 2).Children(func() {
					ui.Text(c, form.error).FontSize(interfaceTextSize(c, 12)).TextColor(theme.Danger).Grow(1).MinWidth(0)
				})
			}

			// Footer
			ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).Padding(10, 0, 0).Shrink(0).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).Disabled(a.tree.savingEntries).OnClick(func() { form.open = false })
				save := a.tr("保存", "Save")
				if a.tree.savingEntries {
					save = a.tr("正在保存…", "Saving…")
				}
				ui.PrimaryButton(c, save).Disabled(form.picking || a.tree.savingEntries).OnClick(func() { a.saveEditor(form) })
			})
		})
	})
	if !open && !a.tree.savingEntries {
		form.open = false
	}
}

type connectionPage int

const (
	connectionGeneral connectionPage = iota
	connectionStartup
	connectionAppearance
	connectionTunnels
	connectionProxy
)

func (a *localTerm) connectionEditorBody(c *ui.Context, form *editor, bodyHeight float32) {
	if form.entry.Kind == store.Category {
		ui.Scroll(c).MinHeight(0).Shrink(1).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 0).Children(func() { a.connectionGeneralFields(c, form) })
		})
		return
	}

	theme := c.Theme()
	type page struct {
		id    connectionPage
		label string
	}
	pages := []page{
		{connectionGeneral, a.tr("常规配置", "General")},
		{connectionStartup, a.tr("启动命令", "Startup command")},
	}
	if form.entry.IsProject() {
		pages = append(pages, page{connectionAppearance, a.tr("项目页签", "Project tab")})
	}
	if form.entry.Kind == store.Host {
		pages = append(pages, page{connectionTunnels, a.tr("隧道配置", "Tunnels")})
	}
	pages = append(pages, page{connectionProxy, a.tr("网络代理", "Network proxy")})
	ui.Row(c).FillWidth().Height(bodyHeight).MinHeight(0).Shrink(1).AlignItems(ui.Stretch).Children(func() {
		ui.Scroll(c).Width(160).Shrink(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 0).Gap(2).Children(func() {
				for _, page := range pages {
					selected := form.page == page.id
					tab := ui.ButtonBase(c.Key(page.id)).FillWidth().Height(34).Shrink(0).
						PaddingX(10).Justify(ui.Start).AlignItems(ui.Center).Role(ui.RoleTab).
						Label(page.label).Selected(selected).Background(ui.Transparent).FocusRingOffset(0).
						OnClick(func() { form.page = page.id })
					color := theme.Text
					if selected {
						color = theme.Focus
						tab.DrawOver(func(p *ui.Painter, r ui.Rect) {
							p.Fill(ui.Rect{X: r.X + r.W - 2, Y: r.Y + 4, W: 2, H: r.H - 8}, theme.Focus, 0)
						})
					}
					if tab.Hovered() {
						tab.Background(theme.SurfaceHover)
					}
					tab.Children(func() {
						ui.Text(c, page.label).SingleLine().FontSize(interfaceTextSize(c, 13)).TextColor(color)
					})
				}
			})
		})
		ui.Box(c).Width(1).Shrink(0).Background(theme.Border)
		ui.Scroll(c.Key(form.page)).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 2, 10, 14).Gap(10).Children(func() {
				switch form.page {
				case connectionGeneral:
					a.connectionGeneralFields(c, form)
				case connectionStartup:
					formCard(c, "", func() {
						hint := a.tr("在本地工作目录中执行", "Run in the local working directory")
						if form.entry.Kind == store.Host {
							hint = a.tr("连接后在远程主机上执行", "Run on the remote host after connecting")
						}
						label := a.tr("启动命令（可选）", "Startup command (optional)")
						ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
						ui.TextArea(c, &form.entry.StartupCommand).Label(label).Placeholder(hint).Height(220).FillWidth()
					})
				case connectionAppearance:
					a.connectionAppearanceFields(c, form)
				case connectionTunnels:
					formCard(c, "", func() {
						label := a.tr("端口转发（每行一条）", "Port forwards (one per line)")
						ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
						ui.TextArea(c, &form.entry.PortForwards).Label(label).
							Placeholder("-L 8080:127.0.0.1:80\n-D 1080").Height(160).FillWidth()
					})
				case connectionProxy:
					a.connectionProxyFields(c, form)
				}
			})
		})
	})
}

func (a *localTerm) connectionGeneralFields(c *ui.Context, form *editor) {
	formCard(c, "", func() {
		name := formInput(c, a.tr("名称", "Name"), &form.entry.Name, a.tr("显示在连接树中", "Shown in the sidebar")).AutoFocus()
		if form.focusName {
			name.Focus()
			form.focusName = false
		}
		switch form.entry.Kind {
		case store.Host:
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					formInput(c, a.tr("SSH 别名或主机地址", "SSH alias or host"), &form.entry.Host, a.tr("例如 dev 或 server.example.com", "e.g. dev or server.example.com"))
				})
				ui.Column(c).Width(96).Shrink(0).Children(func() {
					formInput(c, a.tr("端口", "Port"), &form.entry.Port, "22")
				})
			})
			formInput(c, a.tr("用户名（可选）", "Username (optional)"), &form.entry.User, a.tr("留空时使用 SSH 配置", "Uses SSH config if blank"))
		case store.Local:
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, a.tr("工作目录", "Working directory")).FontSize(interfaceTextSize(c, 12)).Bold()
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &form.entry.Path).Label(a.tr("工作目录", "Working directory")).Placeholder("/Users/…").Grow(1).MinWidth(0)
					browse := a.tr("选择…", "Browse…")
					if form.picking {
						browse = a.tr("正在打开…", "Opening…")
					}
					ui.Button(c, browse).Disabled(form.picking || a.tree.savingEntries).OnClick(func() { a.pickDirectory(form) })
				})
			})
		}
	})

	if form.entry.Kind == store.Host {
		theme := c.Theme()
		formCard(c, a.tr("SSH 认证", "SSH authentication"), func() {
			a.ensureSSHIdentities()
			label := a.tr("SSH 私钥（可选）", "SSH private key (optional)")
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &form.entry.IdentityFile).Label(label).Grow(1).MinWidth(0).
						Placeholder(a.tr("留空时使用 SSH 默认认证", "Uses default SSH authentication if blank"))
					ui.Button(c, a.tr("从 ~/.ssh 选择", "Choose from ~/.ssh")).Menu(func(m *ui.Menu) {
						if m.Item(a.tr("使用默认认证", "Use default authentication")).Checked(form.entry.IdentityFile == "").Chosen() {
							form.entry.IdentityFile = ""
							return
						}
						names := a.refreshSSHIdentitiesSync()
						if len(names) == 0 {
							m.Item(a.tr("未找到 SSH 私钥", "No SSH private keys found")).Disabled(true)
						}
						for _, name := range names {
							path := "~/.ssh/" + name
							if m.Item(name).Checked(form.entry.IdentityFile == path).Chosen() {
								form.entry.IdentityFile = path
							}
						}
						m.Separator()
						if m.Item(a.tr("打开密钥目录", "Open ~/.ssh")).Chosen() {
							a.openSSHDir(form)
						}
					})
					ui.Button(c, a.tr("打开密钥目录", "Open ~/.ssh")).OnClick(func() { a.openSSHDir(form) })
				})
				ui.Text(c, a.tr("留空时使用 ~/.ssh/config 或 SSH Agent；密码认证在连接后输入。", "Leave blank for ~/.ssh/config or SSH Agent; password prompts appear in the terminal.")).
					FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
			})
		})
		formCard(c, a.tr("SSH 会话选项", "SSH session options"), func() {
			formInput(c, a.tr("心跳保活（秒）", "Keep-alive (s)"), &form.keepAliveInput, a.tr("例如 60", "e.g. 60"))
			formInput(c, a.tr("附加 SSH 参数", "Extra SSH arguments"), &form.entry.ExtraSSHArgs, a.tr("例如 -o ConnectTimeout=10", "e.g. -o ConnectTimeout=10"))
		})
	}
}

func (a *localTerm) connectionAppearanceFields(c *ui.Context, form *editor) {
	formCard(c, "", func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				formInput(c, a.tr("项目页签文字", "Project tab title"), &form.entry.ProjectTitle, a.tr("默认使用配置名称", "Defaults to configuration name"))
			})
			ui.Column(c).Width(104).Shrink(0).Children(func() {
				formInput(c, a.tr("项目图标", "Project icon"), &form.entry.ProjectIcon, "")
			})
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if bitmap := form.projectBitmap; bitmap != nil {
				ui.Image(c, bitmap).Size(24, 24).Fit(ui.Contain)
			}
			ui.Button(c, a.tr("选择本地图标…", "Choose local icon…")).Disabled(form.picking).
				OnClick(func() { a.pickProjectIcon(form) })
			if form.entry.ProjectImage != "" {
				ui.Button(c, a.tr("移除本地图标", "Remove local icon")).Disabled(form.picking).OnClick(func() {
					form.entry.ProjectImage, form.projectBitmap, form.error = "", nil, ""
				})
			}
		})
	})
}

func (a *localTerm) connectionProxyFields(c *ui.Context, form *editor) {
	formCard(c, "", func() {
		if form.entry.Kind == store.Local {
			formInput(c, a.tr("代理地址（可选）", "Proxy URL (optional)"), &form.entry.ProxyURL, "http://127.0.0.1:7890")
			formInput(c, a.tr("绕过代理（可选）", "Proxy bypass (optional)"), &form.entry.NoProxy, "localhost,127.0.0.1")
			ui.Text(c, a.tr("应用于此目录下终端及其子进程。支持 HTTP、HTTPS 和 SOCKS5，绕过列表用逗号分隔。留空时继承应用环境。", "Applies to this directory’s terminal and its child processes. Supports HTTP, HTTPS, and SOCKS5. Separate bypass entries with commas. Blank fields inherit the app environment.")).
				FontSize(interfaceTextSize(c, 12)).TextColor(c.Theme().TextMuted)
			return
		}
		formInput(c, a.tr("跳板机 ProxyJump", "ProxyJump"), &form.entry.ProxyJump, a.tr("例如 bastion 或 user@jump:22", "e.g. bastion or user@jump:22"))

	})
}

func (a *localTerm) confirmDelete(c *ui.Context) {
	entry := a.tree.byID(a.modals.deleteID)
	title := a.tr("删除条目", "Delete connection")
	message := a.tr("删除「%s」？", "Delete “%s”?")
	errorPrefix := a.tr("无法删除条目：", "Could not delete connection: ")
	if entry.Kind == store.Local && a.tree.ensure().HasChildren(entry.ID) {
		message = a.tr("从侧栏移除「%s」及其所有子目录？磁盘文件不会删除。", "Remove “%s” and all its subdirectories from the sidebar? Files on disk will be kept.")
	}
	if entry.Kind == store.Category {
		title = a.tr("删除分组", "Delete group")
		errorPrefix = a.tr("无法删除分组：", "Could not delete group: ")
		if a.tree.ensure().HasChildren(entry.ID) {
			message = a.tr("删除「%s」及其包含的所有条目？", "Delete “%s” and all its connections?")
		}
	}
	ui.Modal(c, &a.modals.confirm, func() {
		ui.Column(c).Width(320).Gap(12).Children(func() {
			ui.Text(c, title).FontSize(interfaceTextSize(c, 17)).Bold()
			ui.Text(c, fmt.Sprintf(message, entry.Name))
			ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).AutoFocus().OnClick(func() { a.modals.confirm = false })
				ui.Button(c, a.tr("确认删除", "Confirm Delete")).TextColor(c.Theme().Danger).OnClick(func() {
					a.modals.confirm = false
					if err := a.deleteEntry(entry.ID); err != nil {
						c.Toast(errorPrefix + a.formatError(err))
					}
				})
			})
		})
	})
}
