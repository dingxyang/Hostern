package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) effectiveAgents() []store.AgentConfig {
	if len(a.settings.prefs.Agents) > 0 {
		return a.settings.prefs.Agents
	}
	return a.settings.prefs.WithDefaults(defaultInterfaceSizeString()).Agents
}

func (a *localTerm) agentProbeKey() string {
	var b strings.Builder
	b.WriteString(os.Getenv("PATH"))
	if a.probes.useExtendedAgentPATH {
		b.WriteString("|ext")
	}
	for _, ag := range a.effectiveAgents() {
		b.WriteByte('|')
		b.WriteString(ag.Command)
		b.WriteByte('=')
		b.WriteString(ag.CustomPath)
	}
	return b.String()
}

func (a *localTerm) ensureAgentProbes() {
	key := a.agentProbeKey()
	if a.probes.agentsProbed && a.probes.agentProbeKey == key {
		return
	}
	if a.probes.agentsProbing && a.probes.agentProbeKey == key {
		return
	}
	agents := a.effectiveAgents()
	cmds := make([]string, 0, len(agents))
	customPaths := make(map[string]string, len(agents))
	for _, ag := range agents {
		cmd := strings.TrimSpace(ag.Command)
		if cmd == "" {
			continue
		}
		if !slices.Contains(cmds, cmd) {
			cmds = append(cmds, cmd)
		}
		if cp := strings.TrimSpace(ag.CustomPath); cp != "" {
			customPaths[cmd] = cp
		}
	}
	a.probes.agentsProbing = true
	a.probes.agentProbeKey = key
	extended := a.probes.useExtendedAgentPATH
	if a.win == nil && a.update != nil && !extended {
		opts := sysenv.DefaultProbeOptions(customPaths, false)
		a.probes.agentsProbing = false
		a.probes.agentsProbed = true
		a.probes.agentPaths = sysenv.ProbeExecutables(context.Background(), cmds, opts)
		return
	}
	a.runTask(func() func() {
		opts := sysenv.DefaultProbeOptions(customPaths, extended)
		found := sysenv.ProbeExecutables(context.Background(), cmds, opts)
		return func() {
			if a.probes.agentProbeKey != key {
				return
			}
			a.probes.agentsProbing = false
			a.probes.agentsProbed = true
			a.probes.agentPaths = found
		}
	})
}

func shellQuote(arg string) string {
	if arg == "" {
		return "''"
	}
	if !strings.ContainsAny(arg, " \t\n'\"\\$`!*?[](){}<>;|&~") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func buildAgentStartupCommand(resolved string, ag store.AgentConfig) string {
	var parts []string
	for _, line := range strings.Split(strings.ReplaceAll(ag.Env, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t'\"\\;") {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%s", k, shellQuote(strings.TrimSpace(v))))
	}
	parts = append(parts, shellQuote(resolved))
	cmd := strings.Join(parts, " ")
	if args := strings.TrimSpace(ag.Arguments); args != "" {
		cmd = fmt.Sprintf("%s %s", cmd, args)
	}
	return cmd
}

func (a *localTerm) newTerminalMenu(c *ui.Context, m *ui.Menu) {
	project := store.Entry{}
	if a.settings.prefs.ViewMode == viewModeProjects {
		project = a.tree.byID(a.workspace.projectID)
	}
	if m.Item(a.tr("本地终端", "Local Terminal")).Chosen() {
		if project.Kind == store.Local {
			a.launch(project)
		} else {
			a.openLocal(c)
		}
	}
	if m.Item(a.tr("本地文件管理", "Local File Manager")).Chosen() {
		dir := ""
		if project.Kind == store.Local {
			dir = project.Path
		}
		a.launchLocalFiles(dir, project.ID)
	}
	if project.Kind == store.Host && m.Item(a.tr("SSH 终端", "SSH Terminal")).Chosen() {
		a.launch(project)
	}
	if project.Kind == store.Host && m.Item(a.tr("打开 SFTP", "Open SFTP")).Chosen() {
		a.launchSFTP(project)
	}
	if a.settings.prefs.ViewMode == viewModeMinimal {
		children := make(map[string][]store.Entry)
		for _, e := range a.tree.entries() {
			children[e.Parent] = append(children[e.Parent], e)
		}
		if len(children[""]) > 0 {
			m.Separator()
			a.connectionTreeMenu(m, children, "")
		}
	}
	m.Separator()
	a.ensureAgentProbes()
	for _, ag := range a.effectiveAgents() {
		agent := ag
		name := strings.TrimSpace(agent.Name)
		if name == "" {
			name = agent.Command
		}
		resolved := a.probes.agentPaths[strings.TrimSpace(agent.Command)]
		if m.Item(name).Disabled(resolved == "").Chosen() {
			a.launchAgentInEntry(c, project, agent, resolved)
		}
	}
	m.Separator()
	if m.Item(a.tr("配置 Agent 启动器…", "Configure Agent Launchers…")).Chosen() {
		a.openSettings()
		a.settings.tab = settingsAgentsTab
	}
	if a.settings.prefs.ViewMode == viewModeMinimal && m.Item(a.tr("设置…", "Settings…")).Chosen() {
		a.openSettings()
	}
}

func (a *localTerm) launchAgentInEntry(c *ui.Context, base store.Entry, agent store.AgentConfig, resolved string) {
	if resolved == "" {
		return
	}
	name := strings.TrimSpace(agent.Name)
	if name == "" {
		name = agent.Command
	}
	target := base
	if target.Kind != store.Local {
		dir, err := os.UserHomeDir()
		if err != nil {
			if c != nil {
				c.Toast(a.tr("无法获取用户主目录：", "Could not find your home directory: ") + a.formatError(err))
			}
			return
		}
		target = store.Entry{Kind: store.Local, Path: dir}
	}
	target.Name = name
	target.StartupCommand = buildAgentStartupCommand(resolved, agent)
	a.launch(target)
}

func (a *localTerm) directoryAgentMenu(c *ui.Context, m *ui.Menu, dirEntry store.Entry) {
	if dirEntry.Kind != store.Local {
		return
	}
	a.ensureAgentProbes()
	agents := a.effectiveAgents()
	hasAny := false
	for _, ag := range agents {
		if a.probes.agentPaths[strings.TrimSpace(ag.Command)] != "" {
			hasAny = true
			break
		}
	}
	m.Submenu(a.tr("在此目录启动 Agent", "Launch Agent Here"), func(sub *ui.Menu) {
		for _, ag := range agents {
			agent := ag
			name := strings.TrimSpace(agent.Name)
			if name == "" {
				name = agent.Command
			}
			resolved := a.probes.agentPaths[strings.TrimSpace(agent.Command)]
			if sub.Item(name).Disabled(resolved == "").Chosen() {
				a.launchAgentInEntry(c, dirEntry, agent, resolved)
			}
		}
	}).Disabled(!hasAny)
}

func (a *localTerm) connectionTreeMenu(m *ui.Menu, children map[string][]store.Entry, parent string) {
	for _, e := range children[parent] {
		switch e.Kind {
		case store.Category:
			items := children[e.ID]
			m.Submenu(e.Name, func(sub *ui.Menu) {
				a.connectionTreeMenu(sub, children, e.ID)
			}).Disabled(len(items) == 0)
		case store.Host, store.Local:
			if m.Item(e.Name).Chosen() {
				a.launch(e)
			}
		}
	}
}

type agentArgPreset struct {
	flag  string
	group string
	zh    string
	en    string
}

var (
	claudeArgPresets = []agentArgPreset{
		{flag: "--permission-mode bypassPermissions", group: "permission-mode", zh: "跳过所有权限确认提示", en: "Bypass all permission prompts"},
		{flag: "--permission-mode acceptEdits", group: "permission-mode", zh: "自动接受文件编辑修改", en: "Auto-accept file edits"},
		{flag: "--permission-mode plan", group: "permission-mode", zh: "只读规划模式，不直接修改文件", en: "Read-only planning mode"},
		{flag: "--dangerously-skip-permissions", group: "permission-mode", zh: "跳过所有权限检查（高风险）", en: "Skip all permission checks"},
		{flag: "--continue", zh: "继续当前目录最近一次会话", en: "Continue the most recent conversation"},
	}
	codexArgPresets = []agentArgPreset{
		{flag: "--full-auto", group: "approval", zh: "全自动模式（workspace-write + 失败时审批）", en: "Full auto mode (workspace-write + on-failure)"},
		{flag: "--dangerously-bypass-approvals-and-sandbox", group: "approval", zh: "跳过所有审批与沙箱限制（高风险）", en: "Bypass all approvals and sandbox"},
		{flag: "-s workspace-write", group: "sandbox", zh: "沙箱策略：允许写入当前工作区", en: "Sandbox policy: workspace-write"},
		{flag: "-s read-only", group: "sandbox", zh: "沙箱策略：只读模式", en: "Sandbox policy: read-only"},
		{flag: "--search", zh: "启用实时联网搜索", en: "Enable live web search"},
	}
	geminiArgPresets = []agentArgPreset{
		{flag: "--yolo", group: "approval", zh: "自动批准所有工具调用", en: "Auto-approve all tool calls"},
		{flag: "--approval-mode auto_edit", group: "approval", zh: "自动批准文件编辑操作", en: "Auto-approve edit tools"},
		{flag: "--approval-mode plan", group: "approval", zh: "只读规划模式", en: "Read-only planning mode"},
		{flag: "--sandbox", zh: "在沙箱环境中运行", en: "Run inside a sandbox"},
		{flag: "--resume latest", zh: "继续最近一次会话", en: "Resume the latest session"},
	}
)

func agentArgPresetsFor(ag store.AgentConfig) []agentArgPreset {
	cmd := strings.ToLower(strings.TrimSpace(ag.Command))
	if cmd != "" {
		cmd = filepath.Base(cmd)
		cmd = strings.TrimSuffix(cmd, ".exe")
	}
	switch cmd {
	case "claude":
		return claudeArgPresets
	case "codex":
		return codexArgPresets
	case "gemini":
		return geminiArgPresets
	}
	switch strings.ToLower(strings.TrimSpace(ag.ID)) {
	case "claude":
		return claudeArgPresets
	case "codex":
		return codexArgPresets
	case "gemini":
		return geminiArgPresets
	}
	return nil
}

func splitArgTokens(s string) []string {
	var tokens []string
	i, n := 0, len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		var quote byte
		for i < n {
			ch := s[i]
			if quote != 0 {
				if ch == '\\' && quote == '"' && i+1 < n {
					i += 2
					continue
				}
				if ch == quote {
					quote = 0
				}
				i++
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
				break
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				i++
				continue
			}
			if ch == '\\' && i+1 < n {
				i += 2
				continue
			}
			i++
		}
		tokens = append(tokens, s[start:i])
	}
	return tokens
}

func containsArgTokenSeq(tokens, seq []string) bool {
	if len(seq) == 0 || len(seq) > len(tokens) {
		return false
	}
	for i := 0; i <= len(tokens)-len(seq); i++ {
		if slices.Equal(tokens[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func removeArgTokenSeq(tokens, seq []string) []string {
	if len(seq) == 0 || len(seq) > len(tokens) {
		return tokens
	}
	out := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); {
		if i+len(seq) <= len(tokens) && slices.Equal(tokens[i:i+len(seq)], seq) {
			i += len(seq)
			continue
		}
		out = append(out, tokens[i])
		i++
	}
	return out
}

func hasAgentArgPreset(args, flag string) bool {
	return containsArgTokenSeq(splitArgTokens(args), splitArgTokens(flag))
}

func toggleAgentArgPreset(args string, target agentArgPreset, all []agentArgPreset) string {
	tokens := splitArgTokens(args)
	targetTokens := splitArgTokens(target.flag)
	if len(targetTokens) == 0 {
		return strings.TrimSpace(args)
	}
	if containsArgTokenSeq(tokens, targetTokens) {
		tokens = removeArgTokenSeq(tokens, targetTokens)
		return strings.Join(tokens, " ")
	}
	if target.group != "" {
		for _, p := range all {
			if p.group == target.group {
				tokens = removeArgTokenSeq(tokens, splitArgTokens(p.flag))
			}
		}
	}
	tokens = append(tokens, targetTokens...)
	return strings.Join(tokens, " ")
}

func (a *localTerm) settingsAgents(c *ui.Context) {

	theme := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, a.tr("自定义 AI Agent CLI 启动器、可执行路径、启动参数和环境变量。", "Configure AI Agent CLI launchers, custom paths, launch arguments, and environment variables.")).
			FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted).Grow(1).MinWidth(0)
		ui.Button(c, a.tr("恢复预设", "Reset Presets")).OnClick(func() {
			a.settings.draft.Agents = store.DefaultAgents()
		})
		ui.PrimaryButton(c, a.tr("＋ 添加 Agent", "＋ Add Agent")).OnClick(func() {
			a.settings.draft.Agents = append(a.settings.draft.Agents, store.AgentConfig{
				ID:   rand.Text(),
				Name: a.tr("新 Agent", "New Agent"),
			})
		})
	})
	deleteIdx := -1
	for i := range a.settings.draft.Agents {
		ag := &a.settings.draft.Agents[i]
		key := c.Key(ag.ID + ":" + fmt.Sprint(i))
		title := strings.TrimSpace(ag.Name)
		if title == "" {
			title = strings.TrimSpace(ag.Command)
		}
		if title == "" {
			title = a.tr("未命名 Agent", "Untitled Agent")
		}
		probe := a.draftExecutable("agent:"+ag.ID, ag.Command, ag.CustomPath)
		resolved := probe.resolved
		installed := resolved != ""

		ui.Column(key).FillWidth().Background(theme.Surface).Border(1, theme.Border).Radius(8).Children(func() {
			// Card header: title + detection status pill + delete action
			ui.Row(key).FillWidth().Padding(9, 14).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(key, title).FontSize(interfaceTextSize(key, 13)).Bold().TextColor(theme.Text).SingleLine()
				if probe.ready {
					dotColor := theme.TextMuted
					textColor := theme.TextMuted
					bgColor := theme.Background
					borderColor := theme.Border
					status := a.tr("未找到命令", "Not found")
					tip := ""
					if installed {
						dotColor = theme.Success
						textColor = theme.Success
						bgColor = theme.Surface.Mix(theme.Success, 0.12)
						borderColor = theme.Surface.Mix(theme.Success, 0.30)
						status = a.tr("已检测", "Installed")
						tip = resolved
					}
					badge := ui.Row(key).Padding(2, 8).AlignItems(ui.Center).Gap(5).Radius(10).
						Background(bgColor).Border(1, borderColor)
					if tip != "" {
						badge.Tooltip(tip)
					}
					badge.Children(func() {
						ui.Box(key).Size(6, 6).Shrink(0).Radius(3).Background(dotColor)
						ui.Text(key, status).FontSize(interfaceTextSize(key, 11)).TextColor(textColor).SingleLine()
					})
				}
				ui.Spacer(key)
				delBtn := ui.ButtonBase(key.Key("delete")).Height(26).Padding(0, 8).Radius(5).Center().
					Label(a.tr("删除", "Delete")).Background(ui.Transparent)
				if delBtn.Clicked() {
					deleteIdx = i
				}
				if delBtn.Hovered() {
					delBtn.Background(theme.Surface.Mix(theme.Danger, 0.10))
				}
				delBtn.Children(func() {
					ui.Text(key, a.tr("删除", "Delete")).FontSize(interfaceTextSize(key, 12)).TextColor(theme.Danger)
				})
			})
			settingsDivider(key)

			// Card body
			ui.Column(key).FillWidth().Gap(10).Padding(12, 14).Children(func() {
				// Row 1: Display Name & CLI Command
				ui.Row(key).FillWidth().AlignItems(ui.Start).Gap(10).Children(func() {
					ui.Column(key).Width(176).Shrink(0).Gap(4).Children(func() {
						ui.Text(key, a.tr("显示名称", "Display name")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
						ui.TextInput(key, &ag.Name).Label(a.tr("名称", "Name")).Placeholder(a.tr("显示名称", "Display name")).FillWidth()
					})
					ui.Column(key).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(key, a.tr("CLI 命令", "CLI command")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
						ui.TextInput(key, &ag.Command).Label(a.tr("命令", "Command")).Placeholder(a.tr("CLI 命令（如 codex）", "CLI command (e.g. codex)")).FillWidth()
					})
				})

				// Row 2: Launch Arguments + Preset Chips
				presets := agentArgPresetsFor(*ag)
				ui.Column(key).FillWidth().Gap(5).Children(func() {
					ui.Row(key).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(key, a.tr("启动参数", "Launch arguments")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
						ui.Spacer(key)
						if strings.TrimSpace(ag.Arguments) != "" {
							clearBtn := ui.ButtonBase(key.Key("clear-args")).Height(18).Padding(0, 6).Radius(4).Center().
								Label(ag.Name + " " + a.tr("清空参数", "clear arguments")).Background(ui.Transparent).OnClick(func() {
								ag.Arguments = ""
							})
							if clearBtn.Hovered() {
								clearBtn.Background(theme.SurfaceHover)
							}
							clearBtn.Children(func() {
								ui.Text(key, a.tr("清空", "Clear")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
							})
						}
					})
					placeholder := a.tr("启动参数（可选）", "Launch arguments (optional)")
					if len(presets) > 0 {
						placeholder = a.tr("启动参数（可选，可点击下方预设快速切换）", "Launch arguments (optional, click presets below to toggle)")
					}
					ui.TextInput(key, &ag.Arguments).Label(ag.Name + " " + a.tr("启动参数", "launch arguments")).
						Placeholder(placeholder).FillWidth()
					if len(presets) > 0 {
						ui.Row(key).FillWidth().Wrap().AlignItems(ui.Center).GapX(6).GapY(6).Children(func() {
							ui.Text(key, a.tr("常用预设", "Presets")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
							for _, preset := range presets {
								p := preset
								active := hasAgentArgPreset(ag.Arguments, p.flag)
								chip := ui.ButtonBase(key.Key("preset:"+p.flag)).Height(24).Padding(0, 8).Radius(5).Center().
									Label(ag.Name + " " + p.flag).Selected(active).Background(ui.Transparent).
									Tooltip(a.tr(p.zh, p.en)).OnClick(func() {
									ag.Arguments = toggleAgentArgPreset(ag.Arguments, p, presets)
								})
								textColor := theme.TextMuted
								if active {
									chip.Background(theme.Selection).Border(1, theme.Focus)
									textColor = theme.Text
								} else if chip.Hovered() {
									chip.Background(theme.SurfaceHover).Border(1, theme.Border)
									textColor = theme.Text
								} else {
									chip.Background(theme.Background).Border(1, theme.Border)
								}
								chip.Children(func() {
									ui.Row(key).AlignItems(ui.Center).Gap(4).Children(func() {
										prefix := "+"
										prefixColor := theme.TextMuted
										if active {
											prefix = "✓"
											prefixColor = theme.Focus
										}
										ui.Text(key, prefix).FontSize(interfaceTextSize(key, 11)).Bold().TextColor(prefixColor).SingleLine()
										ui.Text(key, p.flag).FontSize(interfaceTextSize(key, 11)).TextColor(textColor).SingleLine()
									})
								})
							}
						})
					}
				})

				// Row 3: Custom Executable Path & Environment Variables (2-column)
				ui.Row(key).FillWidth().AlignItems(ui.Start).Gap(10).Children(func() {
					ui.Column(key).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
						ui.Text(key, a.tr("自定义可执行路径（可选）", "Custom executable path (optional)")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
						ui.TextInput(key, &ag.CustomPath).Label(ag.Name + " " + a.tr("可执行路径", "executable path")).
							Placeholder(a.tr("留空自动探测", "Auto-detected if blank")).FillWidth()
					})
					ui.Column(key).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
						ui.Text(key, a.tr("环境变量（可选）", "Environment variables (optional)")).FontSize(interfaceTextSize(key, 11)).TextColor(theme.TextMuted)
						ui.TextInput(key, &ag.Env).Label(ag.Name + " " + a.tr("环境变量", "environment variables")).
							Placeholder("KEY=VALUE").FillWidth()
					})
				})
			})
		})
	}
	if deleteIdx >= 0 {
		a.settings.draft.Agents = slices.Delete(a.settings.draft.Agents, deleteIdx, deleteIdx+1)
	}
}
