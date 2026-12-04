package main

import (
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) view(c *ui.Context) {
	a.applyTheme(c)
	if a.workspace.openOnStart {
		a.workspace.openOnStart = false
		if !a.settings.prefs.SkipStartupTerminal {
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
			} else if a.workspace.projectView {
				a.projects(c)
			} else if a.workspace.minimalView || a.workspace.sidebarHidden {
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
}

func (a *localTerm) windowToolbar(c *ui.Context) {
	bar := c.TitleBar()
	label := a.tr("隐藏侧栏", "Hide sidebar")
	if a.workspace.sidebarHidden || a.workspace.projectView || a.workspace.minimalView {
		label = a.tr("显示侧栏", "Show sidebar")
	}
	const controlWidth = 30
	const modeButtonMargin = 4
	const leftPadding = 8
	controlsEnd := bar.Left + leftPadding + 2*controlWidth + 2*modeButtonMargin
	tabStart := controlsEnd
	if !a.workspace.projectView && !a.workspace.minimalView && !a.workspace.sidebarHidden {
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
		showMinimal := a.workspace.projectView
		modeLabel := a.tr("切换到项目视图", "Switch to project view")
		switchMode := a.toggleProjects
		if showMinimal {
			modeLabel = a.tr("切换到极简模式", "Switch to minimal mode")
			switchMode = a.toggleMinimal
		}
		theme := c.Theme()
		mode := ui.ButtonBase(c).Size(controlWidth, 26).Margin(0, modeButtonMargin).Shrink(0).Radius(5).Center().
			Label(modeLabel).Tooltip(modeLabel).Background(ui.Transparent).OnClick(switchMode)
		if mode.Hovered() {
			mode.Background(theme.SurfaceHover)
		}
		mode.Children(func() {
			iconColor := theme.TextMuted
			ui.Box(c).Size(18, 16).Draw(func(p *ui.Painter, r ui.Rect) {
				if showMinimal {
					p.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, iconColor, 3, 1.3)
					var prompt ui.Path
					prompt.MoveTo(r.X+5, r.Y+5.5).LineTo(r.X+7.5, r.Y+8).LineTo(r.X+5, r.Y+10.5)
					p.StrokePath(&prompt, 1.3, iconColor)
					p.Line(r.X+9.5, r.Y+10.5, r.X+13, r.Y+10.5, 1.3, iconColor)
					return
				}
				for _, offset := range []float32{1, 6.5, 12} {
					p.Fill(ui.Rect{X: r.X + 1, Y: r.Y + offset, W: 3, H: 3}, iconColor, 0.8)
				}
				p.Stroke(ui.Rect{X: r.X + 7, Y: r.Y + 1, W: 10, H: 14}, iconColor, 2, 1.3)
			})
		})
		if tabStart > controlsEnd {
			ui.Box(c).Width(tabStart - controlsEnd).Shrink(0)
		}
		a.terminalTabs(c)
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
				if !searching {
					a.recentConnectionRows(c)
				}
				entries := a.filteredConnections()
				if len(entries) == 0 && searching {
					ui.Text(c, a.tr("没有匹配的连接", "No matching connections")).TextColor(c.Theme().TextMuted).Margin(6)
				}
				sections := splitConnectionTrees(entries)
				titles := [...]string{
					a.tr("本地目录", "Local directories"),
					a.tr("远程主机", "Remote hosts"),
					a.tr("分组", "Groups"),
				}
				for i, children := range sections {
					if len(children[""]) == 0 {
						continue
					}
					key := c.Key(titles[i])
					connectionSectionTitle(key, titles[i])
					ui.Tree(key, func() { a.treeItems(key, children, "", &drop) })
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

func connectionSectionTitle(c *ui.Context, title string) {
	ui.Text(c, title).FontSize(interfaceTextSize(c, 11)).
		TextColor(c.Theme().TextMuted).Margin(6, 6, 2)
}

func (a *localTerm) recentConnectionRows(c *ui.Context) {
	entries := a.recentEntries()
	if len(entries) == 0 {
		return
	}
	theme := c.Theme()
	nameSize := interfaceTextSize(c, 12)
	rowInset := theme.Space(6) // Match the root tree's disclosure gutter.
	for _, section := range []struct {
		kind  store.EntryKind
		title string
	}{
		{store.Local, a.tr("最近使用 · 本地目录", "Recent · Local directories")},
		{store.Host, a.tr("最近使用 · 远程主机", "Recent · Remote hosts")},
	} {
		if !slices.ContainsFunc(entries, func(e store.Entry) bool { return e.Kind == section.kind }) {
			continue
		}
		connectionSectionTitle(c.Key(section.kind), section.title)
		for _, entry := range entries {
			if entry.Kind != section.kind {
				continue
			}
			key := c.Key("recent:" + entry.ID)
			btn := ui.ButtonBase(key).FillWidth().Height(max(26, nameSize+8)).
				Padding(0, 8, 0, rowInset).Gap(theme.Space(0.5)).Justify(ui.Start).AlignItems(ui.Center).
				Radius(5).Background(ui.Transparent).Label(entry.Name).Tooltip(entry.Name).
				OnClick(func() { a.launch(entry) })
			if btn.Hovered() {
				btn.Background(theme.SurfaceHover)
			}
			btn.Children(func() {
				connectionIcon(key, entry.Kind, theme.TextMuted)
				ui.Text(key, entry.Name).SingleLine().MinWidth(0).FontSize(nameSize)
			})
		}
	}
	ui.Box(c).Height(1).FillWidth().Margin(4, 6, 6).Background(theme.Border)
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
				kinds[entry.ID] = 1 << localSection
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
			if entry.Kind == store.Category {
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

func (a *localTerm) treeItems(c *ui.Context, children map[string][]store.Entry, parent string, drop *store.Drop) {
	tree := a.tree.ensure()
	for _, e := range children[parent] {
		key := c.Key(e.ID)
		var row ui.Element
		var open *bool
		if e.Kind == store.Category {
			open = a.expansion(e.ID)
			if strings.TrimSpace(a.tree.search) != "" {
				open = new(true)
			}
			row = ui.TreeItem(key, "", open, func() { a.treeItems(key, children, e.ID, drop) })
		} else {
			target := e.Path
			if e.Kind == store.Host {
				target = e.Host
			}
			row = ui.TreeItem(key, "", nil, nil).Tooltip(target)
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
				if open != nil {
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
		})
		if selected {
			row.Background(c.Theme().Selection).TextColor(c.Theme().Text)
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
				case e.Kind == store.Category && y >= height/4 && y < 3*height/4:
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
				if e.Kind == store.Host && m.Item(a.tr("打开 SFTP", "Open SFTP")).Chosen() {
					a.launchSFTP(e)
				}
				m.Separator()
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
				a.requestDelete(c, e)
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
	}
}

func connectionIcon(c *ui.Context, kind store.EntryKind, color ui.Color) {
	ui.Box(c).Size(16, 16).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X, r.Y
		const stroke = 1.25
		switch kind {
		case store.Category:
			var folder ui.Path
			folder.MoveTo(x+1.5, y+13).LineTo(x+1.5, y+3).LineTo(x+6, y+3).
				LineTo(x+8, y+5).LineTo(x+14.5, y+5).LineTo(x+14.5, y+13).Close()
			p.StrokePath(&folder, stroke, color)
		case store.Host:
			p.Stroke(ui.Rect{X: x + 1.5, Y: y + 2.5, W: 13, H: 11}, color, 2, stroke)
			var prompt ui.Path
			prompt.MoveTo(x+4.5, y+5.5).LineTo(x+7, y+8).LineTo(x+4.5, y+10.5)
			p.StrokePath(&prompt, stroke, color)
			p.Line(x+8.5, y+10.5, x+11.5, y+10.5, stroke, color)
		case store.Local:
			p.Stroke(ui.Rect{X: x + 1.5, Y: y + 2.5, W: 13, H: 9}, color, 2, stroke)
			p.Line(x+8, y+11.5, x+8, y+14, stroke, color)
			p.Line(x+5, y+14, x+11, y+14, stroke, color)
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
					if !a.workspace.projectView || a.sessionProject(s) == a.workspace.projectID {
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
	indicator := s.tabColor
	height := float32(1)
	if active {
		height = 2
		if indicator == ui.Transparent {
			indicator = theme.Focus
		}
	}
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		const inset = 7
		p.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + inset, W: 1, H: r.H - 2*inset}, theme.Border, 0)
		if indicator != ui.Transparent {
			const width = 24
			p.Fill(ui.Rect{X: r.X + (r.W-width)/2, Y: r.Y + r.H - height, W: width, H: height}, indicator, 0)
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
			if !active && (s.hasNotification || s.hasBell) {
				dotColor := theme.Focus
				if s.hasNotification {
					dotColor = theme.Accent
				}
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(dotColor)
			}
			label := ui.Text(c, s.name).SingleLine().MinWidth(0).FontSize(interfaceTextSize(c, 12)).TextColor(color)
			if active {
				label.Bold()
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
	ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
	return ui.TextInput(c, value).Label(label).Placeholder(hint).FillWidth()
}

func (a *localTerm) entryForm(c *ui.Context, form *editor) {
	open := form.open
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(390).MinHeight(0).Shrink(1).Gap(12).Disabled(a.tree.savingEntries).Children(func() {
			title := a.tr("新建条目", "New connection")
			switch {
			case form.add && form.fixedKind:
				title = a.tr("新建", "New ") + a.kindLabel(form.entry.Kind)
			case !form.add:
				title = a.tr("编辑", "Edit ") + a.kindLabel(form.entry.Kind)
			}
			ui.Text(c, title).FontSize(interfaceTextSize(c, 20)).Bold().Margin(0, 0, 4)
			ui.Scroll(c).MinHeight(0).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Children(func() {
					if form.add && !form.fixedKind {
						ui.Row(c).Gap(6).Children(func() {
							for _, kind := range []store.EntryKind{store.Category, store.Host, store.Local} {
								b := ui.Button(c.Key(kind), a.kindLabel(kind)).OnClick(func() {
									form.entry.Kind, form.error, form.focusName = kind, "", true
									if kind == store.Host {
										a.ensureSSHIdentities()
									}
								})
								if form.entry.Kind == kind {
									b.Selected(true).Background(c.Theme().Selection).TextColor(c.Theme().Text)
								}
							}
						})
					}
					if form.add && form.entry.Parent != "" {
						ui.Checkbox(c, &form.atRoot, a.tr("放在根层", "Add at top level"))
						if !form.atRoot {
							ui.Text(c, a.tr("添加到 ", "Add to ")+a.tree.byID(form.entry.Parent).Name).
								TextColor(c.Theme().TextMuted).SingleLine()
						}
					}
					name := formInput(c, a.tr("名称", "Name"), &form.entry.Name, a.tr("显示在连接树中", "Shown in the sidebar")).AutoFocus()
					if form.focusName {
						name.Focus()
						form.focusName = false
					}
					switch form.entry.Kind {
					case store.Host:
						formInput(c, a.tr("SSH 别名或主机地址", "SSH alias or host address"), &form.entry.Host, a.tr("例如 dev 或 server.example.com", "e.g. dev or server.example.com"))
						formInput(c, a.tr("用户名（可选）", "Username (optional)"), &form.entry.User, a.tr("留空时使用 SSH 配置", "Uses SSH config if blank"))
						formInput(c, a.tr("端口（可选）", "Port (optional)"), &form.entry.Port, a.tr("留空时使用 SSH 配置", "Uses SSH config if blank"))
					case store.Local:
						ui.Text(c, a.tr("工作目录", "Working directory")).FontSize(interfaceTextSize(c, 12)).Bold()
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &form.entry.Path).Label(a.tr("工作目录", "Working directory")).Placeholder("/Users/…").Grow(1).MinWidth(0)
							browse := a.tr("选择…", "Browse…")
							if form.picking {
								browse = a.tr("正在打开…", "Opening…")
							}
							ui.Button(c, browse).Disabled(form.picking || a.tree.savingEntries).OnClick(func() { a.pickDirectory(form) })
						})
					}
					if form.entry.Kind != store.Category {
						hint := a.tr("在本地工作目录中执行", "Run in the local working directory")
						if form.entry.Kind == store.Host {
							hint = a.tr("连接后在远程主机上执行", "Run on the remote host after connecting")
						}
						formInput(c, a.tr("启动命令（可选）", "Startup command (optional)"), &form.entry.StartupCommand, hint)
					}
					if form.entry.Kind == store.Host {
						a.ensureSSHIdentities()
						label := a.tr("SSH 私钥（可选）", "SSH private key (optional)")
						ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &form.entry.IdentityFile).Label(label).Grow(1).MinWidth(0).
								Placeholder(a.tr("留空时使用 SSH 默认认证", "Uses default SSH authentication if blank"))
							ui.Button(c, a.tr("从 ~/.ssh 选择", "Choose from ~/.ssh")).Menu(func(m *ui.Menu) {
								if m.Item(a.tr("使用默认认证", "Use default authentication")).Checked(form.entry.IdentityFile == "").Chosen() {
									form.entry.IdentityFile = ""
									return
								}
								names := a.probes.sshIdentities
								if len(names) == 0 {
									m.Item(a.tr("未找到 SSH 私钥", "No SSH private keys found")).Disabled(true)
								}
								for _, name := range names {
									path := "~/.ssh/" + name
									if m.Item(name).Checked(form.entry.IdentityFile == path).Chosen() {
										form.entry.IdentityFile = path
									}
								}
							})
						})
					}
					if a.workspace.projectView && form.entry.IsProject() {
						ui.Row(c).Gap(8).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Children(func() {
								formInput(c, a.tr("项目页签文字", "Project tab title"), &form.entry.ProjectTitle, a.tr("默认使用配置名称", "Defaults to configuration name"))
							})
							ui.Column(c).Width(100).Shrink(0).Children(func() {
								formInput(c, a.tr("项目图标", "Project icon"), &form.entry.ProjectIcon, a.tr("例如 📁", "e.g. 📁"))
							})
						})
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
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
					}
					if form.entry.Kind == store.Host {
						formInput(c, a.tr("跳板机 ProxyJump（可选）", "ProxyJump (optional)"), &form.entry.ProxyJump, a.tr("例如 bastion 或 user@jump:22", "e.g. bastion or user@jump:22"))
						formInput(c, a.tr("心跳保活间隔秒数（可选）", "ServerAliveInterval seconds (optional)"), &form.keepAliveInput, a.tr("例如 60（留空关闭）", "e.g. 60 (blank to disable)"))
						ui.Text(c, a.tr("端口转发（可选，每行一条）", "Port forwards (optional, one per line)")).FontSize(interfaceTextSize(c, 12)).Bold()
						ui.TextArea(c, &form.entry.PortForwards).Label(a.tr("端口转发", "Port forwards")).
							Placeholder("-L 8080:127.0.0.1:80\n-D 1080").Height(60).FillWidth()
						formInput(c, a.tr("附加 SSH 参数（可选）", "Extra SSH arguments (optional)"), &form.entry.ExtraSSHArgs, a.tr("例如 -o StrictHostKeyChecking=no", "e.g. -o StrictHostKeyChecking=no"))
					}
					if form.error != "" {
						ui.Text(c, form.error).TextColor(c.Theme().Danger)
					}
				})
			})
			ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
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

func (a *localTerm) requestDelete(c *ui.Context, e store.Entry) {
	if a.tree.ensure().HasChildren(e.ID) {
		a.modals.deleteID, a.modals.confirm = e.ID, true
		return
	}
	if err := a.deleteEntry(e.ID); err != nil {
		c.Toast(a.tr("无法删除条目：", "Could not delete connection: ") + a.formatError(err))
	}
}

func (a *localTerm) confirmDelete(c *ui.Context) {
	ui.Modal(c, &a.modals.confirm, func() {
		ui.Column(c).Width(320).Gap(12).Children(func() {
			ui.Text(c, a.tr("删除分组", "Delete group")).FontSize(interfaceTextSize(c, 17)).Bold()
			ui.Text(c, a.tr("删除「", "Delete “")+a.tree.byID(a.modals.deleteID).Name+a.tr("」及其包含的所有条目？", "” and all its connections?"))
			ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).AutoFocus().OnClick(func() { a.modals.confirm = false })
				ui.Button(c, a.tr("删除", "Delete")).TextColor(c.Theme().Danger).OnClick(func() {
					a.modals.confirm = false
					if err := a.deleteEntry(a.modals.deleteID); err != nil {
						c.Toast(a.tr("无法删除分组：", "Could not delete group: ") + a.formatError(err))
					}
				})
			})
		})
	})
}
