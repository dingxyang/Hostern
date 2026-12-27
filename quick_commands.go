package main

import (
	"regexp"
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

var quickCommandParamRe = regexp.MustCompile(`\{\{([^{}=\r\n]+?)(?:=([^{}\r\n]*))?\}\}`)

type quickCommandParam struct {
	Name    string
	Default string
}

type quickCommandVarsModal struct {
	open        bool
	session     *session
	cmd         store.QuickCommand
	params      []quickCommandParam
	values      []string
	autoExecute bool
}

func parseQuickCommandParams(tmpl string) []quickCommandParam {
	matches := quickCommandParamRe.FindAllStringSubmatch(tmpl, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []quickCommandParam
	indexByName := make(map[string]int)
	for _, m := range matches {
		name := strings.TrimSpace(m[1])
		if name == "" {
			continue
		}
		def := m[2]
		if idx, exists := indexByName[name]; exists {
			if out[idx].Default == "" && def != "" {
				out[idx].Default = def
			}
			continue
		}
		indexByName[name] = len(out)
		out = append(out, quickCommandParam{Name: name, Default: def})
	}
	return out
}

func expandQuickCommandParams(tmpl string, values map[string]string) string {
	return quickCommandParamRe.ReplaceAllStringFunc(tmpl, func(raw string) string {
		sub := quickCommandParamRe.FindStringSubmatch(raw)
		if len(sub) < 2 {
			return raw
		}
		name := strings.TrimSpace(sub[1])
		if name == "" {
			return raw
		}
		if val, ok := values[name]; ok {
			return val
		}
		return sub[2]
	})
}

type quickCommandForm struct {
	store.QuickCommand
	editIndex int
	open      bool
	err       string
}

func (a *localTerm) runQuickCommand(s *session, cmd store.QuickCommand) {
	if s == nil || s.activeTerm() == nil {
		return
	}
	params := parseQuickCommandParams(cmd.Command)
	if len(params) > 0 {
		vals := make([]string, len(params))
		for i, p := range params {
			vals[i] = p.Default
		}
		a.modals.quickCommandVars = &quickCommandVarsModal{
			open:        true,
			session:     s,
			cmd:         cmd,
			params:      params,
			values:      vals,
			autoExecute: cmd.AutoExecute,
		}
		return
	}
	a.executeResolvedQuickCommand(s, cmd.Command, cmd.AutoExecute)
}

func (a *localTerm) executeResolvedQuickCommand(s *session, command string, autoExecute bool) {
	if s == nil {
		return
	}
	activePane := s.activePaneNode()
	term := s.activeTerm()
	if term == nil {
		return
	}
	normalized := store.NormalizeQuickCommand(command)
	term.Paste(normalized)
	if autoExecute {
		term.Send([]byte("\r"))
	}
	if activePane != nil && a.isPaneBroadcasting(activePane) {
		a.broadcastToPeers(activePane, nil, normalized, true)
		if autoExecute {
			a.broadcastToPeers(activePane, []byte("\r"), "", false)
		}
	}
	a.workspace.focusTab = true
}

func (a *localTerm) quickCommandVarsView(c *ui.Context, modal *quickCommandVarsModal) {
	if modal == nil || !modal.open {
		return
	}
	c = c.Key(modal)
	theme := c.Theme()
	valMap := make(map[string]string, len(modal.params))
	for i, p := range modal.params {
		if i < len(modal.values) {
			valMap[p.Name] = modal.values[i]
		}
	}
	expanded := store.NormalizeQuickCommand(expandQuickCommandParams(modal.cmd.Command, valMap))
	submit := func() {
		target := modal.session
		autoExec := modal.autoExecute
		modal.open = false
		a.executeResolvedQuickCommand(target, expanded, autoExec)
	}

	ui.Modal(c, &modal.open, func() {
		ui.Column(c).Width(440).Gap(10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, modal.cmd.Name).FontSize(interfaceTextSize(c, 17)).Bold()
				ui.Text(c, a.tr("填写命令参数后插入终端", "Fill parameters before inserting into terminal")).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			ui.Scroll(c).FillWidth().MaxHeight(220).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					for i := range modal.params {
						idx := i
						param := modal.params[idx]
						inp := formInput(c.Key(param.Name), param.Name, &modal.values[idx], param.Default).OnSubmit(submit)
						if idx == 0 {
							inp.AutoFocus()
						}
					}
				})
			})
			ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(6).
				Background(theme.Surface).Border(1, theme.Border).Children(func() {
				ui.Text(c, a.tr("预览命令", "Command preview")).FontSize(interfaceTextSize(c, 10.5)).Bold().TextColor(theme.TextMuted)
				ui.Text(c, expanded).Font(terminalFontFor(a.settings.prefs).Family).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.Text)
			})
			ui.Checkbox(c, &modal.autoExecute, a.tr("插入后自动回车执行", "Auto-execute (append Enter)"))
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { modal.open = false })
				actionLabel := a.tr("插入命令", "Insert")
				if modal.autoExecute {
					actionLabel = a.tr("立即执行", "Run Now")
				}
				ui.PrimaryButton(c, actionLabel).OnClick(submit)
			})
		})
	})
}

func (a *localTerm) quickCommandsForSession(s *session) []store.QuickCommand {
	var out []store.QuickCommand
	for _, cmd := range a.settings.prefs.QuickCommands {
		if cmd.HostID == "" || (s != nil && cmd.HostID == s.entryID) {
			out = append(out, cmd)
		}
	}
	return out
}

func quickCommandGroups(cmds []store.QuickCommand) []string {
	var groups []string
	for _, cmd := range cmds {
		g := store.NormalizeQuickCommandGroup(cmd.Group)
		if g != "" && !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	return groups
}

func (a *localTerm) quickCommandGroupMenu(m *ui.Menu, cmds []store.QuickCommand, current string, set func(string)) {
	current = store.NormalizeQuickCommandGroup(current)
	if m.Item(a.tr("未分组", "Ungrouped")).Checked(current == "").Chosen() {
		set("")
		return
	}
	groups := quickCommandGroups(cmds)
	if len(groups) > 0 {
		m.Separator()
		for _, g := range groups {
			group := g
			if m.Item(group).Checked(current == group).Chosen() {
				set(group)
			}
		}
	}
}

func (a *localTerm) quickCommandsMenu(c *ui.Context, m *ui.Menu, s *session, selection string) {
	_ = c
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
		var ungrouped []store.QuickCommand
		var groupOrder []string
		grouped := make(map[string][]store.QuickCommand)
		for _, cmd := range scoped {
			g := store.NormalizeQuickCommandGroup(cmd.Group)
			if g == "" {
				ungrouped = append(ungrouped, cmd)
				continue
			}
			if _, ok := grouped[g]; !ok {
				groupOrder = append(groupOrder, g)
			}
			grouped[g] = append(grouped[g], cmd)
		}

		for _, cmd := range ungrouped {
			if m.Item(cmd.Name).Disabled(ended || !store.ValidQuickCommand(cmd.Command)).Chosen() {
				a.runQuickCommand(s, cmd)
			}
		}
		if len(ungrouped) > 0 && len(groupOrder) > 0 {
			m.Separator()
		}
		for _, g := range groupOrder {
			cmds := grouped[g]
			m.Submenu(g, func(m *ui.Menu) {
				for _, cmd := range cmds {
					if m.Item(cmd.Name).Disabled(ended || !store.ValidQuickCommand(cmd.Command)).Chosen() {
						a.runQuickCommand(s, cmd)
					}
				}
			})
		}
		if len(scoped) > 0 {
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
		if m.Item(a.tr("管理快捷命令…", "Manage Quick Commands…")).Chosen() {
			a.openSettings()
			a.settings.tab = settingsQuickCommandsTab
		}
	})
}

func (a *localTerm) saveQuickCommand(form *quickCommandForm) {
	cmd := form.QuickCommand
	cmd.Name = strings.TrimSpace(cmd.Name)
	cmd.Group = store.NormalizeQuickCommandGroup(cmd.Group)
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
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, a.tr("分组", "Group")).FontSize(interfaceTextSize(c, 12)).Bold()
				ui.Row(c).AlignItems(ui.Center).Gap(6).FillWidth().Children(func() {
					ui.TextInput(c, &form.Group).Label(a.tr("分组", "Group")).Placeholder(a.tr("可选，留空为未分组", "Optional, leave blank for ungrouped")).Grow(1).MinWidth(0)
					if len(quickCommandGroups(a.settings.prefs.QuickCommands)) > 0 {
						ui.Button(c, a.tr("选择", "Choose")).Menu(func(m *ui.Menu) {
							a.quickCommandGroupMenu(m, a.settings.prefs.QuickCommands, form.Group, func(g string) { form.Group = g })
						})
					}
				})
			})
			ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Checkbox(c, &form.AutoExecute, a.tr("插入后自动回车执行", "Auto-execute (append Enter)"))
				ui.Spacer(c)
				ui.Button(c, a.tr("范围：", "Scope: ")+a.quickCommandScopeLabel(form.HostID)).Menu(func(m *ui.Menu) {
					a.quickCommandScopeMenu(m, form.HostID, func(id string) { form.HostID = id })
				})
			})
			ui.Text(c, a.tr("支持 {{变量}} 或 {{端口=8080}} 参数占位符；勾选自动执行后会立即按回车运行。", "Supports {{var}} or {{port=8080}} placeholders; runs immediately when Auto-execute is checked.")).
				FontSize(interfaceTextSize(c, 11.5)).TextColor(c.Theme().TextMuted)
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
		ui.Text(c, a.tr("集中管理快捷命令：支持分组、排序、设置自动执行以及按全局或指定主机分类。", "Manage quick commands centrally: group, reorder, toggle auto-execute, and scope globally or to a specific host.")).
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
	existingGroups := quickCommandGroups(a.settings.draft.QuickCommands)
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
			ui.Row(key).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(key, &cmd.Group).Label(a.tr("分组", "Group")).Placeholder(a.tr("分组（可选）", "Group (optional)")).Width(130)
				if len(existingGroups) > 0 {
					ui.Button(key, "▾").Tooltip(a.tr("选择已有分组", "Choose existing group")).Menu(func(m *ui.Menu) {
						a.quickCommandGroupMenu(m, a.settings.draft.QuickCommands, cmd.Group, func(g string) { cmd.Group = g })
					})
				}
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
