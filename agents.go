package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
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
	if a.workspace.projectView {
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
	if a.workspace.minimalView {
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
			target := project
			if target.Kind != store.Local {
				dir, err := os.UserHomeDir()
				if err != nil {
					c.Toast(a.tr("无法获取用户主目录：", "Could not find your home directory: ") + a.formatError(err))
					return
				}
				target = store.Entry{Kind: store.Local, Path: dir}
			}
			target.Name = name
			target.StartupCommand = buildAgentStartupCommand(resolved, agent)
			a.launch(target)
		}
	}
	m.Separator()
	if m.Item(a.tr("配置 Agent 启动器…", "Configure Agent Launchers…")).Chosen() {
		a.openSettings()
		a.settings.tab = settingsAgentsTab
	}
	if a.workspace.minimalView && m.Item(a.tr("设置…", "Settings…")).Chosen() {
		a.openSettings()
	}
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

func (a *localTerm) settingsAgents(c *ui.Context) {
	a.ensureAgentProbes()
	ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, a.tr("自定义 AI Agent CLI 启动器、可执行路径、启动参数和环境变量。", "Configure AI Agent CLI launchers, custom paths, launch arguments, and environment variables.")).
			TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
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
		settingsSection(key, ag.Name, func() {
			ui.Column(key).FillWidth().Gap(8).Padding(12, 14).Children(func() {
				ui.Row(key).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.TextInput(key, &ag.Name).Label(a.tr("名称", "Name")).Placeholder(a.tr("显示名称", "Display name")).Width(150)
					ui.TextInput(key, &ag.Command).Label(a.tr("命令", "Command")).Placeholder(a.tr("CLI 命令（如 codex）", "CLI command (e.g. codex)")).Grow(1).MinWidth(0)
					ui.Button(key, a.tr("删除", "Delete")).TextColor(c.Theme().Danger).OnClick(func() {
						deleteIdx = i
					})
				})
				if a.probes.agentsProbed {
					status := a.tr("未找到命令", "Not found")
					if resolved := a.probes.agentPaths[strings.TrimSpace(ag.Command)]; resolved != "" && (ag.CustomPath == "" || ag.CustomPath == resolved) {
						status = a.tr("已检测", "Installed")
					}
					ui.Text(key, status).FontSize(interfaceTextSize(c, 11)).TextColor(c.Theme().TextMuted)
				}
				ui.TextInput(key, &ag.CustomPath).Label(ag.Name + " " + a.tr("可执行路径", "executable path")).
					Placeholder(a.tr("自定义可执行文件路径（可选，留空自动探测）", "Custom executable path (optional, auto-detected if blank)")).FillWidth()
				ui.TextInput(key, &ag.Arguments).Label(ag.Name + " " + a.tr("启动参数", "launch arguments")).
					Placeholder(a.tr("启动参数（可选）", "Launch arguments (optional)")).FillWidth()
				ui.TextInput(key, &ag.Env).Label(ag.Name + " " + a.tr("环境变量", "environment variables")).
					Placeholder(a.tr("环境变量 KEY=VALUE（可选）", "Environment KEY=VALUE (optional)")).FillWidth()
			})
		})
	}
	if deleteIdx >= 0 {
		a.settings.draft.Agents = slices.Delete(a.settings.draft.Agents, deleteIdx, deleteIdx+1)
	}
}
