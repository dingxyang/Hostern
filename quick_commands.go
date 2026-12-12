package main

import (
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

type quickCommandForm struct {
	store.QuickCommand
	editIndex int
	open      bool
	err       string
}

func (a *localTerm) runQuickCommand(s *session, cmd store.QuickCommand) {
	term := s.activeTerm()
	if term == nil {
		return
	}
	term.Paste(store.NormalizeQuickCommand(cmd.Command))
	if cmd.AutoExecute {
		term.Send([]byte("\r"))
	}
	a.workspace.focusTab = true
}

func (a *localTerm) quickCommandsForSession(s *session) []struct {
	index int
	cmd   store.QuickCommand
} {
	var out []struct {
		index int
		cmd   store.QuickCommand
	}
	for i, cmd := range a.settings.prefs.QuickCommands {
		if cmd.HostID == "" || (s != nil && cmd.HostID == s.entryID) {
			out = append(out, struct {
				index int
				cmd   store.QuickCommand
			}{index: i, cmd: cmd})
		}
	}
	return out
}

func (a *localTerm) quickCommandsMenu(c *ui.Context, m *ui.Menu, s *session, selection string) {
	selection = strings.TrimSpace(selection)
	term := s.activeTerm()
	ended := term == nil
	if !ended {
		select {
		case <-term.Done():
			ended = true
		default:
		}
	}

	m.Submenu(a.tr("快捷命令", "Quick Commands"), func(m *ui.Menu) {
		scoped := a.quickCommandsForSession(s)
		for _, item := range scoped {
			cmd := item.cmd
			if m.Item(cmd.Name).Disabled(ended || !store.ValidQuickCommand(cmd.Command)).Chosen() {
				a.runQuickCommand(s, cmd)
			}
		}
		if len(a.settings.prefs.QuickCommands) > 0 {
			m.Separator()
			m.Submenu(a.tr("管理快捷命令", "Manage Quick Commands"), func(m *ui.Menu) {
				for i, cmd := range a.settings.prefs.QuickCommands {
					idx := i
					item := cmd
					m.Submenu(item.Name, func(m *ui.Menu) {
						if m.Item(a.tr("编辑…", "Edit…")).Chosen() {
							a.modals.quickCommandForm = &quickCommandForm{
								QuickCommand: item,
								editIndex:    idx,
								open:         true,
							}
						}
						if m.Item(a.tr("删除", "Delete")).Chosen() {
							a.deleteQuickCommand(c, idx)
						}
					})
				}
				m.Separator()
				if m.Item(a.tr("在设置中集中管理…", "Manage in Settings…")).Chosen() {
					a.openSettings()
					a.settings.tab = settingsQuickCommandsTab
				}
			})
			m.Separator()
		}
		if m.Item(a.tr("将选中内容添加为快捷命令…", "Add Selection as Quick Command…")).Disabled(selection == "").Chosen() {
			a.modals.quickCommandForm = &quickCommandForm{
				QuickCommand: store.QuickCommand{Command: store.NormalizeQuickCommand(selection)},
				editIndex:    -1,
				open:         true,
			}
		}
		if m.Item(a.tr("手动添加快捷命令…", "Add Quick Command…")).Chosen() {
			a.modals.quickCommandForm = &quickCommandForm{editIndex: -1, open: true}
		}
	})
}

func (a *localTerm) deleteQuickCommand(c *ui.Context, index int) {
	if index < 0 || index >= len(a.settings.prefs.QuickCommands) {
		return
	}
	if a.settings.path == "" {
		c.Toast(a.formatError(&store.ValidationError{Code: store.ErrSettingsUnavailable}))
		return
	}
	next := a.settings.prefs.WithDefaults(defaultInterfaceSizeString())
	next.QuickCommands = slices.Delete(slices.Clone(next.QuickCommands), index, index+1)
	if err := a.savePreferencesNow(next); err != nil {
		c.Toast(a.tr("无法删除快捷命令：", "Could not delete quick command: ") + a.formatError(err))
		return
	}
	a.settings.prefs = next
}

func (a *localTerm) saveQuickCommand(form *quickCommandForm) {
	cmd := form.QuickCommand
	cmd.Name = strings.TrimSpace(cmd.Name)
	cmd.Command = store.NormalizeQuickCommand(cmd.Command)
	if !store.ValidSingleLine(cmd.Name) {
		form.err = a.formatError(&store.ValidationError{Code: store.ErrQuickCommandName})
		return
	}
	if !store.ValidQuickCommand(cmd.Command) {
		form.err = a.formatError(&store.ValidationError{Code: store.ErrQuickCommandBody})
		return
	}
	if a.settings.path == "" {
		form.err = a.formatError(&store.ValidationError{Code: store.ErrSettingsUnavailable})
		return
	}
	next := a.settings.prefs.WithDefaults(defaultInterfaceSizeString())
	cmds := slices.Clone(next.QuickCommands)
	if form.editIndex >= 0 && form.editIndex < len(cmds) {
		cmds[form.editIndex] = cmd
	} else {
		cmds = append(cmds, cmd)
	}
	next.QuickCommands = cmds
	if err := a.savePreferencesNow(next); err != nil {
		form.err = a.tr("无法保存快捷命令：", "Could not save quick command: ") + a.formatError(err)
		return
	}
	a.settings.prefs = next
	form.open = false
}

func (a *localTerm) quickCommandScopeLabel(hostID string) string {
	if hostID == "" {
		return a.tr("全局", "Global")
	}
	if e := a.tree.byID(hostID); e.ID != "" {
		return e.Name
	}
	return a.tr("全局", "Global")
}

func (a *localTerm) quickCommandScopeMenu(m *ui.Menu, current string, set func(string)) {
	if m.Item(a.tr("全局（所有会话）", "Global (all sessions)")).Checked(current == "").Chosen() {
		set("")
		return
	}
	hosts := make([]store.Entry, 0)
	for _, e := range a.tree.entries() {
		if e.Kind == store.Host {
			hosts = append(hosts, e)
		}
	}
	if len(hosts) > 0 {
		m.Separator()
		for _, h := range hosts {
			host := h
			if m.Item(host.Name + " · " + host.Host).Checked(current == host.ID).Chosen() {
				set(host.ID)
			}
		}
	}
}

func (a *localTerm) quickCommandView(c *ui.Context, form *quickCommandForm) {
	c = c.Key(form)
	ui.Modal(c, &form.open, func() {
		ui.Column(c).Width(430).Gap(12).Children(func() {
			title := a.tr("添加快捷命令", "Add Quick Command")
			if form.editIndex >= 0 {
				title = a.tr("编辑快捷命令", "Edit Quick Command")
			}
			ui.Text(c, title).FontSize(interfaceTextSize(c, 23)).Bold()
			formInput(c, a.tr("名称", "Name"), &form.Name, a.tr("例如：查看 Git 状态", "Example: Git status")).AutoFocus()
			ui.Text(c, a.tr("命令", "Command")).FontSize(interfaceTextSize(c, 12)).Bold()
			ui.TextArea(c, &form.Command).Label(a.tr("命令", "Command")).Height(76).FillWidth()
			ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Checkbox(c, &form.AutoExecute, a.tr("插入后自动回车执行", "Auto-execute (append Enter)"))
				ui.Spacer(c)
				ui.Button(c, a.tr("范围：", "Scope: ")+a.quickCommandScopeLabel(form.HostID)).Menu(func(m *ui.Menu) {
					a.quickCommandScopeMenu(m, form.HostID, func(id string) { form.HostID = id })
				})
			})
			ui.Text(c, a.tr("默认将命令插入终端，勾选自动执行后会立即按回车运行。", "Inserts the command into the terminal, or runs it immediately when Auto-execute is checked.")).
				TextColor(c.Theme().TextMuted)
			if form.err != "" {
				ui.Text(c, form.err).TextColor(c.Theme().Danger)
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				ui.PrimaryButton(c, a.tr("保存", "Save")).OnClick(func() { a.saveQuickCommand(form) })
			})
		})
	})
}

func (a *localTerm) settingsQuickCommands(c *ui.Context) {
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, a.tr("集中管理快捷命令：支持排序、设置自动执行以及按全局或指定主机分类。", "Manage quick commands centrally: reorder, toggle auto-execute, and scope globally or to a specific host.")).
			TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
		ui.PrimaryButton(c, a.tr("＋ 添加命令", "＋ Add Command")).OnClick(func() {
			a.settings.draft.QuickCommands = append(a.settings.draft.QuickCommands, store.QuickCommand{
				Name: a.tr("新快捷命令", "New Quick Command"),
			})
		})
	})
	if len(a.settings.draft.QuickCommands) == 0 {
		ui.Text(c, a.tr("暂无快捷命令，点击右上角添加。", "No quick commands yet. Click Add Command to create one.")).
			TextColor(c.Theme().TextMuted).Margin(8, 0)
		return
	}
	moveUp, moveDown, deleteIdx := -1, -1, -1
	for i := range a.settings.draft.QuickCommands {
		cmd := &a.settings.draft.QuickCommands[i]
		key := c.Key(i)
		ui.Box(key).Height(1).FillWidth().Background(c.Theme().Border)
		ui.Column(key).FillWidth().Gap(6).Padding(6, 0).Children(func() {
			ui.Row(key).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.TextInput(key, &cmd.Name).Label(a.tr("名称", "Name")).Placeholder(a.tr("命令名称", "Command name")).Grow(1).MinWidth(0)
				if ui.Button(key, "↑").Disabled(i == 0).Tooltip(a.tr("上移", "Move up")).Clicked() {
					moveUp = i
				}
				if ui.Button(key, "↓").Disabled(i == len(a.settings.draft.QuickCommands)-1).Tooltip(a.tr("下移", "Move down")).Clicked() {
					moveDown = i
				}
				if ui.Button(key, a.tr("删除", "Delete")).TextColor(c.Theme().Danger).Clicked() {
					deleteIdx = i
				}
			})
			ui.TextArea(key, &cmd.Command).Label(a.tr("命令", "Command")).Height(54).FillWidth()
			ui.Row(key).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Checkbox(key, &cmd.AutoExecute, a.tr("自动执行", "Auto-execute"))
				ui.Spacer(key)
				ui.Button(key, a.tr("范围：", "Scope: ")+a.quickCommandScopeLabel(cmd.HostID)).Menu(func(m *ui.Menu) {
					a.quickCommandScopeMenu(m, cmd.HostID, func(id string) { cmd.HostID = id })
				})
			})
		})
	}
	switch {
	case deleteIdx >= 0:
		a.settings.draft.QuickCommands = slices.Delete(a.settings.draft.QuickCommands, deleteIdx, deleteIdx+1)
	case moveUp > 0:
		a.settings.draft.QuickCommands[moveUp-1], a.settings.draft.QuickCommands[moveUp] = a.settings.draft.QuickCommands[moveUp], a.settings.draft.QuickCommands[moveUp-1]
	case moveDown >= 0 && moveDown+1 < len(a.settings.draft.QuickCommands):
		a.settings.draft.QuickCommands[moveDown], a.settings.draft.QuickCommands[moveDown+1] = a.settings.draft.QuickCommands[moveDown+1], a.settings.draft.QuickCommands[moveDown]
	}
}
