package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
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
	}
	m.Separator()
	if a.closeSideMenuItem(m, a.tr("关闭左侧页签", "Close Tabs to the Left"), s, a.workspace.tabs[:index]) ||
		a.closeSideMenuItem(m, a.tr("关闭右侧页签", "Close Tabs to the Right"), s, a.workspace.tabs[index+1:]) {
		return
	}
	closeItem := m.Item(a.tr("关闭此页签", "Close This Tab"))
	if mods, key := a.shortcutBinding(closeTabShortcut); key != ui.KeyUnknown {
		closeItem.Shortcut(mods, key)
	}
	if closeItem.Chosen() {
		a.requestCloseTab(s)
	}
}

func (a *localTerm) closeSideMenuItem(m *ui.Menu, label string, anchor *session, side []*session) bool {
	var targets []*session
	for _, tab := range side {
		if !tab.pinned && (!a.workspace.projectView || a.sessionProject(tab) == a.workspace.projectID) {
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
	ui.Modal(c, &picker.open, func() {
		ui.Column(c).Width(260).Gap(4).Children(func() {
			ui.Text(c, a.tr("设置页签颜色", "Set Tab Color")).Bold().Margin(0, 0, 8)
			for _, option := range []struct {
				chinese, english string
				color            ui.Color
			}{
				{"默认", "Default", ui.Transparent},
				{"红色", "Red", ui.Hex("#D35C69")},
				{"橙色", "Orange", ui.Hex("#CF873B")},
				{"绿色", "Green", ui.Hex("#579B68")},
				{"青色", "Teal", ui.Hex("#429D9E")},
				{"蓝色", "Blue", ui.Hex("#588BD4")},
				{"紫色", "Purple", ui.Hex("#9674D1")},
			} {
				label := a.tr(option.chinese, option.english)
				selected := picker.session.tabColor == option.color
				button := ui.ButtonBase(c).FillWidth().Height(30).PaddingX(8).Gap(8).
					AlignItems(ui.Center).Label(label).Selected(selected).Background(ui.Transparent).
					OnClick(func() {
						picker.session.tabColor = option.color
						picker.open = false
					})
				if button.Hovered() {
					button.Background(c.Theme().SurfaceHover)
				}
				button.Children(func() {
					swatch := ui.Box(c).Size(14, 14).Radius(3).Background(option.color)
					if option.color == ui.Transparent {
						swatch.Border(1, c.Theme().TextMuted)
					}
					ui.Text(c, label)
					if selected {
						ui.Spacer(c)
						ui.Text(c, "✓")
					}
				})
			}
			ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { picker.open = false })
		})
	})
}

type tabTitleForm struct {
	session *session
	title   string
	open    bool
}

func (a *localTerm) openTabTitle(s *session) {
	a.modals.tabTitle = &tabTitleForm{session: s, title: s.name, open: true}
}

func (a *localTerm) terminalMenu(c *ui.Context, m *ui.Menu, s *session, selection string) {
	term := s.activeTerm()
	m.Separator()
	if m.Item(a.tr("查找…", "Find…")).Shortcut(ui.Super, ui.KeyF).Chosen() {
		a.openTerminalSearch()
		return
	}
	a.quickCommandsMenu(c, m, s, selection)
	if s.kind == store.Host && term != nil {
		dir := term.Dir()
		if m.Item(a.tr("在 SFTP 中打开当前目录", "Open Current Directory in SFTP")).Disabled(!validRemoteDirectory(dir)).Chosen() {
			entry := s.activePaneNode().launchEntry
			if entry.Kind != store.Host {
				entry = s.launchEntry
			}
			a.launchSFTPAt(entry, dir)
			return
		}
	}
	if s.kind == store.Host && m.Item(a.tr("打开此主机的 SFTP", "Open SFTP for This Host")).Chosen() {
		e := a.tree.byID(s.entryID)
		if e.Kind != store.Host {
			e = s.launchEntry
		}
		if e.Kind == store.Host {
			a.launchSFTP(e)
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
		if a.workspace.minimalView {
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
		if code, ok := term.CommandExitCode(); ok {
			label := a.tr("命令 · 退出码 ", "Command · exit code ") + strconv.Itoa(code)
			m.Submenu(label, func(sub *ui.Menu) {
				if sub.Item(a.tr("跳到上一条命令", "Previous Command")).Shortcut(ui.Super|ui.Shift, ui.KeyUp).Chosen() {
					a.jumpTerminalCommand(c, term, -1)
				}
				if sub.Item(a.tr("跳到下一条命令", "Next Command")).Shortcut(ui.Super|ui.Shift, ui.KeyDown).Chosen() {
					a.jumpTerminalCommand(c, term, 1)
				}
				if sub.Item(a.tr("复制该命令的输出", "Copy Command Output")).Chosen() {
					if output, found := term.CommandOutput(); found && output != "" {
						c.Services().WriteClipboard(output)
					} else {
						c.Toast(a.tr("没有可复制的命令输出", "No command output to copy"))
					}
				}
			})
		}
	}
	m.Separator()
	if m.Item(a.tr("向右分屏", "Split Right")).Shortcut(ui.Super, ui.KeyD).Chosen() {
		a.splitActiveTab(splitHorizontal)
	}
	if m.Item(a.tr("向下分屏", "Split Down")).Shortcut(ui.Super|ui.Shift, ui.KeyD).Chosen() {
		a.splitActiveTab(splitVertical)
	}
	if m.Item(a.tr("复制页签", "Duplicate Tab")).Chosen() {
		a.duplicateTab(s)
	}
	m.Separator()
	if m.Item(a.tr("设置页签标题…", "Set Tab Title…")).Chosen() {
		a.openTabTitle(s)
	}
	if s.paneCount() > 1 {
		if m.Item(a.tr("关闭当前分屏", "Close Active Pane")).Chosen() {
			a.closePaneNode(s, s.activePaneNode())
		}
	}
	if m.Item(a.tr("关闭当前页签", "Close Current Tab")).Chosen() {
		a.requestCloseTab(s)
	}
}

func (a *localTerm) jumpTerminalCommand(c *ui.Context, term *terminal.Terminal, delta int) {
	if code, ok := term.JumpCommand(delta); ok {
		c.Toast(a.tr("命令退出码 ", "Command exit code ") + strconv.Itoa(code))
	}
}

func (a *localTerm) tabTitleView(c *ui.Context, form *tabTitleForm) {
	c = c.Key(form)
	title := a.tr("重命名页签", "Rename Tab")
	ui.Modal(c, &form.open, func() {
		ui.Column(c).Width(340).Gap(12).Children(func() {
			ui.Text(c, title).FontSize(interfaceTextSize(c, 20)).Bold()
			formInput(c, a.tr("页签标题", "Tab title"), &form.title, a.tr("输入新标题", "Enter a new title")).AutoFocus()
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				ui.PrimaryButton(c, a.tr("保存", "Save")).Disabled(strings.TrimSpace(form.title) == "").OnClick(func() {
					form.session.name = strings.TrimSpace(form.title)
					form.session.manualTitle = true
					form.open = false
				})
			})
		})
	})
}
