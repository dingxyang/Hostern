package main

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) settingsToolbar(c *ui.Context) {
	bar := c.TitleBar()
	theme := c.Theme()
	ui.Row(c).Height(max(bar.Height, 32)).Shrink(0).AlignItems(ui.Center).
		Padding(0, bar.Right+8, 0, bar.Left+10).Background(theme.Background).DragWindow().Children(func() {
		label := a.tr("返回", "Back")
		button := ui.ButtonBase(c).Height(24).Padding(0, 9, 0, 6).Gap(4).
			Background(ui.Transparent).FocusRing(false).Role(ui.RoleButton).Label(label).OnClick(a.requestCloseSettings)
		button.Children(func() {
			ui.Box(c).Size(16, 16).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
				var chevron ui.Path
				chevron.MoveTo(r.X+10, r.Y+4).LineTo(r.X+6, r.Y+8).LineTo(r.X+10, r.Y+12)
				p.StrokePath(&chevron, 1.5, theme.Text)
			})
			text := ui.Text(c, label).SingleLine().FontSize(interfaceTextSize(c, 12)).TextColor(theme.Text)
			if button.FocusVisible() {
				text.Underline()
			}
		})
	})
}

const (
	settingsAppearanceTab = iota
	settingsShortcutsTab
	settingsAgentsTab
	settingsQuickCommandsTab
	settingsThemeTab
	settingsUpdatesTab
	settingsProxyTab
)

var defaultInterfaceSize = ui.LightTheme().FontSize

func (a *localTerm) buildFontOptions(system []string) {
	fonts := append(slices.Clone(system), "Menlo", "Monaco", "SF Mono", "Courier New")
	if f := strings.TrimSpace(a.settings.draft.Font); f != "" {
		fonts = append(fonts, f)
	}
	if u := strings.TrimSpace(a.settings.draft.UIFont); u != "" && u != store.SystemUIFont {
		fonts = append(fonts, u)
	}
	slices.Sort(fonts)
	a.settings.fonts = slices.Compact(fonts)
	a.settings.uiFonts = append([]string{store.SystemUIFont}, a.settings.fonts...)
}

func (a *localTerm) ensureFontOptions() {
	if len(a.settings.fonts) == 0 {
		a.buildFontOptions(nil)
	}
	if a.settings.fontsLoaded || a.settings.fontsLoading {
		return
	}
	a.settings.fontsLoading = true
	a.runTask(func() func() {
		system := sysenv.LoadSystemFontsCached()
		return func() {
			a.settings.fontsLoading = false
			a.settings.fontsLoaded = true
			a.buildFontOptions(system)
		}
	})
}

func terminalFontFor(p store.Preferences) terminal.Font {
	p = p.WithDefaults(defaultInterfaceSizeString())
	size, _ := strconv.Atoi(p.Size)
	lh, err := strconv.ParseFloat(p.LineHeight, 32)
	if err != nil || lh <= 0 {
		lh = 1.0
	}
	features := []string{"-calt", "-liga"}
	if p.Ligatures {
		features = []string{"+calt", "+liga"}
	}
	return terminal.Font{
		Family:     p.Font,
		Size:       float32(size),
		Weight:     fontWeight(p.TerminalBold),
		LineHeight: float32(lh),
		Features:   features,
	}
}

func terminalCursorStyleFor(p store.Preferences) terminal.CursorStyle {
	switch store.NormalizeCursorStyle(p.CursorStyle) {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func terminalScrollbackBytesFor(p store.Preferences) int {
	p = p.WithDefaults(defaultInterfaceSizeString())
	mb, err := strconv.Atoi(p.Scrollback)
	if err != nil || mb <= 0 {
		mb = 10
	}
	return mb << 20
}

func (a *localTerm) applyTerminalPrefsTo(term *terminal.Terminal, p store.Preferences) {
	if term == nil {
		return
	}
	term.SetFont(terminalFontFor(p))
	term.SetCursor(terminalCursorStyleFor(p), !p.NoCursorBlink)
	term.SetScrollback(terminalScrollbackBytesFor(p))
	term.SetOptionAsAlt(p.OptionAsAlt)
}

func (a *localTerm) ensureGhosttyThemes() {
	if a.settings.ghosttyThemesLoaded || a.settings.ghosttyThemesLoading {
		return
	}
	a.settings.ghosttyThemesLoading = true
	a.runTask(func() func() {
		names := terminal.GhosttyThemes()
		return func() {
			a.settings.ghosttyThemesLoading = false
			a.settings.ghosttyThemesLoaded = true
			a.settings.ghosttyThemes = names
		}
	})
}

type draftExecutableProbe struct {
	command, customPath, resolved string
	ready                         bool
}

// Keep draft probe results local to the editor, including while a saved
// launcher for the same command is active elsewhere in the window.
func (a *localTerm) draftExecutable(id, command, customPath string) *draftExecutableProbe {
	command, customPath = strings.TrimSpace(command), strings.TrimSpace(customPath)
	if p := a.settings.draftProbes[id]; p != nil && p.command == command && p.customPath == customPath {
		return p
	}
	if a.settings.draftProbes == nil {
		a.settings.draftProbes = make(map[string]*draftExecutableProbe)
	}
	p := &draftExecutableProbe{command: command, customPath: customPath}
	a.settings.draftProbes[id] = p
	extended := a.probes.useExtendedAgentPATH
	a.runTask(func() func() {
		var resolved string
		if id == "hc" && customPath == "" {
			resolved = herdr.FindBinary("")
		} else if command != "" {
			opts := sysenv.DefaultProbeOptions(map[string]string{command: customPath}, extended)
			resolved = sysenv.ProbeExecutables(context.Background(), []string{command}, opts)[command]
		}
		return func() { p.resolved, p.ready = resolved, true }
	})
	return p
}

func (a *localTerm) openSettings() {
	a.settings.draftProbes = nil
	a.settings.draft = a.settings.prefs.WithDefaults(defaultInterfaceSizeString())
	a.settings.draft.ViewMode = a.currentViewMode()
	a.settings.search = ""
	a.settings.err = ""
	a.settings.confirmDiscard = false
	a.settings.open, a.settings.tab, a.settings.recordingShortcut = true, settingsAppearanceTab, 0
	a.ensureFontOptions()
	a.ensureHerdrProbe()
	a.syncUpdateState()
}

func (a *localTerm) savePreferencesNow(next store.Preferences) error {
	if saver := a.ensurePrefsSaver(); saver != nil {
		return saver.SaveNow(next)
	}
	return store.SavePreferences(a.settings.path, next)
}

func (a *localTerm) saveSettings() {
	if a.settings.path == "" {
		a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrSettingsUnavailable})
		return
	}
	next := a.settings.draft.WithDefaults(defaultInterfaceSizeString())
	next.ProxyURL, next.NoProxy = strings.TrimSpace(next.ProxyURL), strings.TrimSpace(next.NoProxy)
	if err := store.ValidateProxy(next.ProxyURL, next.NoProxy); err != nil || (next.ProxyEnabled && next.ProxyURL == "") {
		a.settings.tab, a.settings.search = settingsProxyTab, ""
		a.settings.err = a.tr("请输入代理地址", "Enter a proxy URL")
		if err != nil {
			a.settings.err = a.formatError(err)
		}
		return
	}
	switch next.ViewMode {
	case viewModeSidebar, viewModeProjects, viewModeMinimal:
	default:
		next.ViewMode = a.currentViewMode()
	}
	for i, chord := range next.Shortcuts {
		if chord != "—" && slices.Contains(next.Shortcuts[:i], chord) {
			a.settings.tab, a.settings.search = settingsShortcutsTab, ""
			a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrDuplicateShortcut, Detail: chord})
			return
		}
	}
	// Validate agents and keep legacy AgentPaths / AgentArguments synced for codex/claude.
	customPaths := maps.Clone(next.AgentPaths)
	var cleanedAgents []store.AgentConfig
	for _, ag := range next.Agents {
		ag.Name = strings.TrimSpace(ag.Name)
		ag.Command = strings.TrimSpace(ag.Command)
		ag.CustomPath = strings.TrimSpace(ag.CustomPath)
		ag.Arguments = strings.TrimSpace(ag.Arguments)
		ag.Env = strings.TrimSpace(ag.Env)
		if ag.Name == "" && ag.Command == "" {
			continue
		}
		if ag.Arguments != "" && !store.ValidSingleLine(ag.Arguments) {
			a.settings.tab, a.settings.search = settingsAgentsTab, ""
			a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrAgentArgsSingleLine, Detail: ag.Name})
			return
		}
		if ag.CustomPath != "" && strings.ContainsFunc(ag.CustomPath, unicode.IsControl) {
			a.settings.tab, a.settings.search = settingsAgentsTab, ""
			a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrAgentArgsSingleLine, Detail: ag.Name})
			return
		}
		if ag.Command == "codex" {
			next.AgentArguments[0] = ag.Arguments
		} else if ag.Command == "claude" {
			next.AgentArguments[1] = ag.Arguments
		}
		if ag.CustomPath != "" && ag.Command != "" {
			if customPaths == nil {
				customPaths = make(map[string]string)
			}
			customPaths[ag.Command] = ag.CustomPath
		} else if customPaths != nil && ag.Command != "" {
			delete(customPaths, ag.Command)
		}
		cleanedAgents = append(cleanedAgents, ag)
	}
	next.Agents = cleanedAgents
	if len(customPaths) == 0 {
		next.AgentPaths = nil
	} else {
		next.AgentPaths = customPaths
	}

	// Validate quick commands edited in Settings.
	var cleanedQC []store.QuickCommand
	for _, qc := range next.QuickCommands {
		qc.Name = strings.TrimSpace(qc.Name)
		qc.Group = store.NormalizeQuickCommandGroup(qc.Group)
		qc.Command = store.NormalizeQuickCommand(qc.Command)
		if qc.Name == "" && strings.TrimSpace(qc.Command) == "" {
			continue
		}
		if !store.ValidSingleLine(qc.Name) {
			a.settings.tab, a.settings.search = settingsQuickCommandsTab, ""
			a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrQuickCommandName})
			return
		}
		if !store.ValidQuickCommand(qc.Command) {
			a.settings.tab, a.settings.search = settingsQuickCommandsTab, ""
			a.settings.err = a.formatError(&store.ValidationError{Code: store.ErrQuickCommandBody})
			return
		}
		cleanedQC = append(cleanedQC, qc)
	}
	next.QuickCommands = cleanedQC

	if err := a.savePreferencesNow(next); err != nil {
		a.settings.err = a.tr("无法保存设置：", "Could not save settings: ") + a.formatError(err)
		return
	}
	prevMode := a.currentViewMode()
	prevLang := a.settings.prefs.Language
	a.settings.prefs = next
	if next.ViewMode != prevMode {
		a.applyViewMode(next.ViewMode)
	}
	a.settings.err = ""
	if prevLang != next.Language {
		a.applyAppLocale(next.Language)
	}
	a.probes.agentsProbed = false
	a.ensureAgentProbes()
	a.herdr.probed = false
	a.ensureHerdrProbe()
	a.syncHerdrPolling()
	a.closeSettings()
	for _, s := range a.workspace.tabs {
		if s.rootPane != nil {
			for _, leaf := range s.rootPane.leaves() {
				a.applyPaneTerminalPrefs(leaf, next)
			}
		} else if s.term != nil {
			a.applyTerminalPrefsTo(s.term, next)
		}
	}
}

func (a *localTerm) settingsDirty() bool {
	base := a.settings.prefs.WithDefaults(defaultInterfaceSizeString())
	base.ViewMode = a.currentViewMode()
	draft := a.settings.draft.WithDefaults(defaultInterfaceSizeString())
	if draft.ProxyEnabled != base.ProxyEnabled || draft.ProxyURL != base.ProxyURL || draft.NoProxy != base.NoProxy || draft.ViewMode != base.ViewMode ||
		draft.Appearance != base.Appearance ||
		draft.ThemeStyle != base.ThemeStyle ||
		draft.TerminalTheme != base.TerminalTheme ||
		draft.UIFont != base.UIFont ||
		draft.UIFontSize != base.UIFontSize ||
		draft.UIBold != base.UIBold ||
		draft.TerminalBold != base.TerminalBold ||
		draft.Language != base.Language ||
		draft.Font != base.Font ||
		draft.Size != base.Size ||
		draft.LineHeight != base.LineHeight ||
		draft.Ligatures != base.Ligatures ||
		draft.OptionAsAlt != base.OptionAsAlt ||
		draft.CursorStyle != base.CursorStyle ||
		draft.NoCursorBlink != base.NoCursorBlink ||
		draft.Scrollback != base.Scrollback ||
		draft.TabTitleMode != base.TabTitleMode ||
		draft.ConfirmCloseActive != base.ConfirmCloseActive ||
		draft.SkipStartupTerminal != base.SkipStartupTerminal ||
		draft.RestoreWorkspace != base.RestoreWorkspace ||
		draft.HerdrCore != base.HerdrCore ||
		draft.HerdrNotify != base.HerdrNotify ||
		draft.HerdrCorePath != base.HerdrCorePath ||
		draft.Shortcuts != base.Shortcuts {
		return true
	}
	if !slices.Equal(draft.Agents, base.Agents) || !slices.Equal(draft.QuickCommands, base.QuickCommands) {
		return true
	}
	return false
}

func (a *localTerm) requestCloseSettings() {
	if a.settingsDirty() {
		a.settings.confirmDiscard = true
		return
	}
	a.closeSettings()
}

func (a *localTerm) closeSettings() {
	if a.win != nil && a.settings.draft.Appearance != store.NormalizeAppearance(a.settings.prefs.Appearance) {
		mygo.Theme.SetSource(mygo.ThemeSource(store.NormalizeAppearance(a.settings.prefs.Appearance)))
	}
	a.settings.confirmDiscard = false
	a.settings.open = false
	a.workspace.focusTab = a.workspace.active != nil
}

func settingsIcon(c *ui.Context, page int, color ui.Color) {
	ui.Box(c).Size(18, 18).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X, r.Y
		const stroke = 1.35
		var detail ui.Path
		switch page {
		case settingsAppearanceTab:
			p.Stroke(ui.Rect{X: x + 2, Y: y + 3, W: 14, H: 10}, color, 2, stroke)
			detail.MoveTo(x+9, y+13).LineTo(x+9, y+16).MoveTo(x+6, y+16).LineTo(x+12, y+16)
		case settingsShortcutsTab:
			p.Stroke(ui.Rect{X: x + 1.5, Y: y + 4, W: 15, H: 10}, color, 2, stroke)
			detail.MoveTo(x+5, y+7.5).LineTo(x+5.5, y+7.5).
				MoveTo(x+8.75, y+7.5).LineTo(x+9.25, y+7.5).
				MoveTo(x+12.5, y+7.5).LineTo(x+13, y+7.5).
				MoveTo(x+6, y+10.5).LineTo(x+12, y+10.5)
		case settingsAgentsTab:
			p.Stroke(ui.Rect{X: x + 3, Y: y + 5.5, W: 12, H: 9}, color, 2.5, stroke)
			detail.MoveTo(x+9, y+5.5).LineTo(x+9, y+2.75).
				MoveTo(x+1.5, y+9).LineTo(x+1.5, y+11).
				MoveTo(x+16.5, y+9).LineTo(x+16.5, y+11).
				MoveTo(x+6.75, y+9.5).LineTo(x+6.75, y+10.5).
				MoveTo(x+11.25, y+9.5).LineTo(x+11.25, y+10.5)
		case settingsQuickCommandsTab:
			p.Stroke(ui.Rect{X: x + 1.5, Y: y + 3, W: 15, H: 12}, color, 2, stroke)
			detail.MoveTo(x+5, y+6.5).LineTo(x+7.5, y+9).LineTo(x+5, y+11.5).
				MoveTo(x+9.5, y+11.5).LineTo(x+13, y+11.5)
		case settingsThemeTab:
			detail.MoveTo(x+9.5, y+15.75).
				CubeTo(x+5.25, y+16, x+2, y+13.2, x+2, y+9).
				CubeTo(x+2, y+5.2, x+5.2, y+2.4, x+9.2, y+2.4).
				CubeTo(x+13.4, y+2.4, x+16, y+5.4, x+16, y+8.2).
				CubeTo(x+16, y+10.35, x+14.25, y+11.6, x+12.35, y+11.15).
				CubeTo(x+10.7, y+10.7, x+9.75, y+11.9, x+10.6, y+13.35).
				CubeTo(x+11.25, y+14.5, x+10.75, y+15.65, x+9.5, y+15.75).Close().
				MoveTo(x+5.3, y+9).LineTo(x+5.6, y+9).
				MoveTo(x+7.5, y+5.9).LineTo(x+7.8, y+5.9).
				MoveTo(x+11.5, y+5.9).LineTo(x+11.8, y+5.9)
		case settingsProxyTab:
			detail.MoveTo(x+3, y+5).LineTo(x+15, y+5).LineTo(x+12, y+2).MoveTo(x+15, y+13).LineTo(x+3, y+13).LineTo(x+6, y+16)
		case settingsUpdatesTab:
			detail.MoveTo(x+14.5, y+6.75).
				CubeTo(x+13.5, y+3.5, x+9.5, y+2, x+6.25, y+3.65).
				CubeTo(x+3, y+5.25, x+2.4, y+9.5, x+4.1, y+12.2).
				CubeTo(x+6.5, y+16, x+12.2, y+16.25, x+14.65, y+11.65).
				MoveTo(x+14.75, y+3.25).LineTo(x+14.75, y+7.25).LineTo(x+10.75, y+7.25)
		}
		p.StrokePath(&detail, stroke, color)
	})
}

func (a *localTerm) settingsView(c *ui.Context) {
	if a.settings.recordingShortcut == 0 && !a.settings.confirmDiscard && c.Shortcut(0, ui.KeyEscape) {
		a.requestCloseSettings()
		return
	}
	pages := [...]struct {
		title, subtitle, keywords string
		draw                      func(*ui.Context)
	}{
		settingsAppearanceTab: {
			a.tr("外观", "Appearance"),
			a.tr("自定义界面语言、启动行为、明暗模式与字体排版。", "Customize language, launch behavior, color mode, and typography."),
			"布局 视图 项目 极简 layout view project minimal 语言 启动 深色 浅色 字体 字号 加粗 终端 language launch dark light font size bold terminal 行高 连字 光标 滚动 标题 页签 标题 目录 tab title shell 关闭确认 恢复 会话 line height ligatures cursor blink scrollback option alt title confirm restore session herdr herdr-core hc 后台 持久化 persistent background",
			a.settingsAppearance,
		},
		settingsShortcutsTab: {
			a.tr("快捷键", "Shortcuts"),
			a.tr("自定义或停用全局应用快捷键。", "Customize or disable global application shortcuts."),
			"按键 键盘 录入 切换视图 keyboard keys binding cycle view mode",
			a.settingsShortcuts,
		},
		settingsAgentsTab: {
			a.tr("Agent", "Agents"),
			a.tr("为新建终端菜单中的 AI CLI 配置默认启动参数。", "Configure default launch arguments for AI CLIs in the new terminal menu."),
			"codex claude 启动 参数 预设 launch arguments preset permission-mode 路径 环境变量 gemini path env",
			a.settingsAgents,
		},
		settingsQuickCommandsTab: {a.tr("快捷命令", "Quick Commands"), a.tr("管理命令片段、分组和自动执行选项。", "Manage command snippets, groups, and automatic execution."), "命令 片段 分组 自动执行 主机 quick command snippet group auto execute host", a.settingsQuickCommands},
		settingsThemeTab: {
			a.tr("主题", "Theme"),
			a.tr("选择界面与终端的配色风格，保存前可实时预览。", "Choose a color palette for the interface and terminal with live preview."),
			"配色 海蓝 松林 color palette ocean forest ghostty 终端主题",
			a.settingsTheme,
		},
		settingsProxyTab: {
			a.tr("网络代理", "Network proxy"),
			a.tr("适用于新建的本地终端及其子进程。连接专属配置优先。", "Applies to new local shells and child processes. Connection settings take priority."),
			"全局 网络 代理 proxy http https socks5 no_proxy",
			a.settingsProxy,
		},
		settingsUpdatesTab: {
			a.tr("更新", "Updates"),
			a.tr("通过 GitHub Releases 检查与管理应用自动更新。", "Check for updates and configure automatic updates via GitHub Releases."),
			"更新 版本 github release 检查 自动 重启 update version check automatic",
			a.settingsUpdates,
		},
	}
	theme := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		query := strings.ToLower(strings.TrimSpace(a.settings.search))
		matches := func(title, keywords string) bool {
			return strings.Contains(strings.ToLower(title+" "+keywords), query)
		}
		firstMatch := -1
		ui.Column(c).Width(192).Shrink(0).Padding(14, 12).Gap(3).Background(theme.Background).Children(func() {
			ui.Text(c, a.tr("系统设置", "Settings")).FontSize(interfaceTextSize(c, 15)).Bold().
				TextColor(theme.Text).Margin(0, 8, 7)
			ui.TextInput(c, &a.settings.search).Label(a.tr("搜索设置", "Search settings")).
				Placeholder(a.tr("搜索设置…", "Search settings…")).FontSize(interfaceTextSize(c, 12)).
				Padding(6, 8, 6, 28).Radius(6).MinWidth(0).FillWidth().
				DrawOver(func(p *ui.Painter, r ui.Rect) {
					x, y := r.X+13, r.Y+r.H/2
					var lens ui.Path
					lens.Circle(x, y-1, 3.6).MoveTo(x+2.6, y+1.6).LineTo(x+5, y+4)
					p.StrokePath(&lens, 1.3, theme.TextMuted)
				})
			ui.Box(c).Height(6)
			for i, page := range pages {
				if matches(page.title, page.keywords) {
					firstMatch = i
					break
				}
			}
			if firstMatch >= 0 && !matches(pages[a.settings.tab].title, pages[a.settings.tab].keywords) {
				a.settings.tab, a.settings.recordingShortcut = firstMatch, 0
			}
			for i, page := range pages {
				if !matches(page.title, page.keywords) {
					continue
				}
				selected := a.settings.tab == i
				button := ui.ButtonBase(c.Key(i)).MinHeight(32).FillWidth().Padding(5, 9, 5, 12).
					Justify(ui.Start).AlignItems(ui.Center).Gap(9).Radius(6).
					Role(ui.RoleTab).Label(page.title).Selected(selected).Background(ui.Transparent).FocusRingOffset(0).
					OnClick(func() { a.settings.tab, a.settings.recordingShortcut = i, 0 })
				iconColor := theme.TextMuted
				if selected {
					button.Background(theme.Background.Mix(theme.Focus, 0.10)).
						DrawOver(func(p *ui.Painter, r ui.Rect) {
							p.Fill(ui.Rect{X: r.X + 3, Y: r.Y + (r.H-14)/2, W: 2, H: 14}, theme.Focus, 1)
						})
					iconColor = theme.Focus
				} else if button.Hovered() {
					button.Background(theme.Background.Mix(theme.Text, 0.07))
				}
				button.Children(func() {
					settingsIcon(c, i, iconColor)
					label := ui.Text(c, page.title).MinWidth(0).SingleLine().FontSize(interfaceTextSize(c, 13)).TextColor(theme.Text)
					if selected {
						label.Bold()
					}
				})
			}
		})
		ui.Box(c).Width(1).Shrink(0).Background(theme.Border)
		ui.Column(c).Grow(1).MinWidth(0).Background(theme.Background).Children(func() {
			ui.Row(c).Shrink(0).Padding(16, 24, 14).AlignItems(ui.Center).Gap(12).Background(a.workspace.consoleTheme.Background).Children(func() {
				if firstMatch >= 0 {
					page := pages[a.settings.tab]
					ui.Box(c).Size(32, 32).Shrink(0).Center().Radius(8).
						Background(theme.Selection).Children(func() {
						settingsIcon(c, a.settings.tab, theme.Focus)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, page.title).FontSize(interfaceTextSize(c, 17)).Bold()
						ui.Text(c, page.subtitle).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
					})
				}
			})
			ui.Box(c).Height(1).Shrink(0).FillWidth().Background(theme.Border)
			ui.Scroll(c).Grow(1).MinHeight(0).Background(a.workspace.consoleTheme.Background).Children(func() {
				ui.Column(c.Key(a.settings.tab)).FillWidth().Padding(18, 24, 24).Gap(16).Children(func() {
					if firstMatch < 0 {
						ui.Column(c).FillWidth().Padding(32, 16).Center().Gap(6).Children(func() {
							ui.Text(c, a.tr("没有匹配的设置。", "No matching settings.")).TextColor(theme.TextMuted)
						})
						return
					}
					pages[a.settings.tab].draw(c)
				})
			})
			ui.Box(c).Height(1).Shrink(0).FillWidth().Background(theme.Border)
			ui.Row(c).Height(54).Shrink(0).PaddingX(24).AlignItems(ui.Center).Gap(12).Background(theme.Background).Children(func() {
				if a.settings.err != "" {
					ui.Text(c, a.settings.err).FontSize(interfaceTextSize(c, 12)).TextColor(theme.Danger).Grow(1).MinWidth(0)
				} else if a.settingsDirty() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Grow(1).MinWidth(0).Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(theme.Accent)
						ui.Text(c, a.tr("有未保存的更改", "Unsaved changes")).
							FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
					})
				} else {
					ui.Spacer(c)
				}
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(a.closeSettings)
				ui.PrimaryButton(c, a.tr("保存", "Save")).Disabled(a.settings.recordingShortcut != 0).OnClick(a.saveSettings)
			})
		})
	})
	if a.settings.confirmDiscard {
		ui.Modal(c, &a.settings.confirmDiscard, func() {
			ui.Column(c).Width(360).Gap(12).Children(func() {
				ui.Text(c, a.tr("放弃未保存的更改？", "Discard unsaved changes?")).FontSize(interfaceTextSize(c, 17)).Bold()
				ui.Text(c, a.tr("当前设置尚未保存，直接返回将丢失本次修改。", "Your changes have not been saved. Leaving now will discard them."))
				ui.Row(c).Justify(ui.End).Gap(8).Margin(6, 0, 0).Children(func() {
					ui.Button(c, a.tr("继续编辑", "Keep Editing")).AutoFocus().OnClick(func() {
						a.settings.confirmDiscard = false
					})
					ui.Button(c, a.tr("放弃更改", "Discard")).TextColor(theme.Danger).OnClick(func() {
						a.settings.confirmDiscard = false
						a.closeSettings()
					})
					ui.PrimaryButton(c, a.tr("保存", "Save")).OnClick(func() {
						a.settings.confirmDiscard = false
						a.saveSettings()
					})
				})
			})
		})
	}
}

func settingsSection(c *ui.Context, title string, body func()) {
	theme := c.Theme()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		if title != "" {
			ui.Text(c, title).FontSize(interfaceTextSize(c, 12)).Bold().TextColor(theme.TextMuted).Margin(0, 2)
		}
		ui.Column(c).FillWidth().Background(theme.Surface).Border(1, theme.Border).Radius(8).Children(body)
	})
}

func settingsDivider(c *ui.Context) {
	ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
}

func settingsSegmented(c *ui.Context, body func()) {
	theme := c.Theme()
	ui.Row(c).Padding(2).Gap(2).Radius(7).Background(theme.Background).Border(1, theme.Border).AlignItems(ui.Center).Children(body)
}

func settingsSegmentButton(c *ui.Context, label string, selected bool, onClick func()) {
	theme := c.Theme()
	button := ui.ButtonBase(c).Height(26).PaddingX(10).Radius(5).Center().
		Label(label).Selected(selected).Background(ui.Transparent).OnClick(onClick)
	textColor := theme.TextMuted
	if selected {
		button.Background(theme.Surface).Border(1, theme.Border)
		textColor = theme.Text
	} else if button.Hovered() {
		button.Background(theme.SurfaceHover)
		textColor = theme.Text
	}
	button.Children(func() {
		text := ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).TextColor(textColor)
		if selected {
			text.Bold()
		}
	})
}

func (a *localTerm) settingsAppearance(c *ui.Context) {
	theme := c.Theme()
	settingsSection(c, a.tr("布局", "Layout"), func() {
		ui.Row(c).MinHeight(46).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, a.tr("工作区视图", "Workspace view"))
			ui.Spacer(c)
			settingsSegmented(c, func() {
				for _, mode := range workspaceViewModes {
					settingsSegmentButton(c.Key(mode.id), a.tr(mode.zh, mode.en), a.settings.draft.ViewMode == mode.id, func() {
						a.settings.draft.ViewMode = mode.id
					})
				}
			})
		})
	})
	settingsSection(c, a.tr("显示与启动", "Display & launch"), func() {
		ui.Row(c).MinHeight(46).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, a.tr("界面语言", "Interface language"))
			ui.Spacer(c)
			settingsSegmented(c, func() {
				for _, language := range []struct{ code, label string }{
					{"zh-Hans", "简体中文"}, {"en", "English"},
				} {
					settingsSegmentButton(c.Key(language.code), language.label, a.settings.draft.Language == language.code, func() {
						a.settings.draft.Language = language.code
					})
				}
			})
		})
		settingsDivider(c)
		ui.Row(c).MinHeight(46).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, a.tr("明暗模式", "Color mode"))
			ui.Spacer(c)
			settingsSegmented(c, func() {
				for _, option := range []struct {
					source mygo.ThemeSource
					label  string
				}{
					{mygo.ThemeSystem, a.tr("跟随系统", "System")},
					{mygo.ThemeLight, a.tr("浅色", "Light")},
					{mygo.ThemeDark, a.tr("深色", "Dark")},
				} {
					settingsSegmentButton(c.Key(option.source), option.label, a.settings.draft.Appearance == string(option.source), func() {
						if a.settings.draft.Appearance != string(option.source) {
							a.settings.draft.Appearance = string(option.source)
							if a.win != nil {
								mygo.Theme.SetSource(option.source)
							}
						}
					})
				}
			})
		})
		settingsDivider(c)
		ui.Row(c).MinHeight(50).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, a.tr("应用启动", "On launch"))
				ui.Text(c, a.tr("启动后可手动新建终端", "You can open a terminal after launch")).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			ui.Checkbox(c, &a.settings.draft.SkipStartupTerminal, a.tr("仅打开主窗口", "Open only the main window"))
		})
	})

	a.ensureFontOptions()
	settingsSection(c, a.tr("字体", "Fonts"), func() {
		ui.Row(c).MinHeight(48).Padding(8, 14).AlignItems(ui.Center).Gap(10).Children(func() {
			label := a.tr("界面字体", "Interface font")
			ui.Text(c, label).Grow(1).MinWidth(0)
			ui.Combobox(c.Key("interface-font"), &a.settings.draft.UIFont, a.settings.uiFonts).Label(label).Width(168)
			ui.Select(c.Key("interface-size"), &a.settings.draft.UIFontSize, store.InterfaceSizes).
				Label(a.tr("界面字号", "Interface font size")).Width(68).MinWidth(0)
			ui.Checkbox(c, &a.settings.draft.UIBold, a.tr("加粗", "Bold")).Label(a.tr("界面加粗", "Bold interface text"))
		})
		settingsDivider(c)
		ui.Row(c).MinHeight(48).Padding(8, 14).AlignItems(ui.Center).Gap(10).Children(func() {
			label := a.tr("终端字体", "Terminal font")
			ui.Text(c, label).Grow(1).MinWidth(0)
			ui.Combobox(c.Key("terminal-font"), &a.settings.draft.Font, a.settings.fonts).Label(label).Width(168)
			ui.Select(c.Key("terminal-size"), &a.settings.draft.Size, store.TerminalSizes).
				Label(a.tr("终端字号", "Terminal font size")).Width(68).MinWidth(0)
			ui.Checkbox(c, &a.settings.draft.TerminalBold, a.tr("加粗", "Bold")).Label(a.tr("终端加粗", "Bold terminal text"))
		})
		settingsDivider(c)
		font := terminalFontFor(a.settings.draft)
		ui.Column(c).FillWidth().Padding(12, 14).Gap(6).Children(func() {
			ui.Text(c, a.tr("终端字体预览", "Terminal font preview")).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(6).
				Background(a.workspace.consoleTheme.Background).Border(1, theme.Border).Children(func() {
				ui.Text(c, a.tr("$ ls -la   终端预览", "$ ls -la   Terminal preview")).
					Font(font.Family).FontSize(font.Size).FontWeight(font.Weight).
					TextColor(a.workspace.consoleTheme.Foreground)
				ui.Row(c).Gap(12).Children(func() {
					ui.Text(c, "drwxr-xr-x").Font(font.Family).FontSize(font.Size).FontWeight(font.Weight).
						TextColor(a.workspace.consoleTheme.Palette[4])
					ui.Text(c, "main.go").Font(font.Family).FontSize(font.Size).FontWeight(font.Weight).
						TextColor(a.workspace.consoleTheme.Palette[2])
					ui.Text(c, "0123456789").Font(font.Family).FontSize(font.Size).FontWeight(font.Weight).
						TextColor(a.workspace.consoleTheme.Palette[3])
				})
			})
		})
	})
	settingsSection(c, a.tr("终端行为", "Terminal behavior"), func() {
		ui.Column(c).FillWidth().Padding(8, 14).Children(func() {
			ui.Row(c).MinHeight(42).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, a.tr("终端行高与连字", "Line height & ligatures")).Grow(1).MinWidth(0)
				ui.Select(c.Key("line-height"), &a.settings.draft.LineHeight, store.LineHeightOptions).
					Label(a.tr("行高", "Line height")).Width(76).MinWidth(0)
				ui.Checkbox(c, &a.settings.draft.Ligatures, a.tr("启用连字", "Ligatures"))
			})
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Row(c).MinHeight(42).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, a.tr("光标样式", "Cursor style"))
				ui.Spacer(c)
				for _, opt := range []struct{ id, zh, en string }{
					{"block", "方块", "Block"},
					{"bar", "竖线", "Bar"},
					{"underline", "下划线", "Underline"},
				} {
					selected := store.NormalizeCursorStyle(a.settings.draft.CursorStyle) == opt.id
					b := ui.Button(c.Key(opt.id), a.tr(opt.zh, opt.en)).Selected(selected).OnClick(func() {
						a.settings.draft.CursorStyle = opt.id
					})
					if selected {
						b.Background(c.Theme().Selection).TextColor(c.Theme().Text)
					}
				}
				blink := !a.settings.draft.NoCursorBlink
				ui.Checkbox(c, &blink, a.tr("闪烁", "Blink"))
				a.settings.draft.NoCursorBlink = !blink
			})
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Row(c).MinHeight(42).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, a.tr("滚动历史上限 (MB)", "Scrollback limit (MB)")).Grow(1).MinWidth(0)
				ui.Select(c.Key("scrollback"), &a.settings.draft.Scrollback, store.ScrollbackOptions).
					Label(a.tr("滚动历史", "Scrollback")).Width(84).MinWidth(0)
			})
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Row(c).MinHeight(38).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Checkbox(c, &a.settings.draft.OptionAsAlt, a.tr("将 Option 键作为 Alt/Meta（macOS）", "Use Option key as Alt/Meta (macOS)"))
			})
			ui.Row(c).MinHeight(38).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, a.tr("本地页签标题", "Local tab title")).Grow(1).MinWidth(0)
				settingsSegmented(c, func() {
					for _, item := range []struct{ mode, label string }{
						{store.TitleDirectory, a.tr("当前目录", "Directory")},
						{store.TitleShell, a.tr("Shell 标题", "Shell")},
						{store.TitleFixed, a.tr("初始标题", "Initial")},
					} {
						settingsSegmentButton(c, item.label, a.settings.draft.TabTitleMode == item.mode, func() { a.settings.draft.TabTitleMode = item.mode })
					}
				})
			})
			ui.Row(c).MinHeight(38).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Checkbox(c, &a.settings.draft.ConfirmCloseActive, a.tr("关闭运行中的会话前二次确认", "Confirm before closing active sessions"))
			})
			ui.Row(c).MinHeight(38).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Checkbox(c, &a.settings.draft.RestoreWorkspace, a.tr("启动时自动恢复上次打开的页签与分屏布局", "Restore previous tabs and split layout on launch"))
			})
			ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
			ui.Column(c).FillWidth().Padding(8, 0, 4).Gap(6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Checkbox(c, &a.settings.draft.HerdrCore, a.tr("使用 herdr-core 保持本地终端后台运行", "Keep local terminals alive with herdr-core"))
					ui.Spacer(c)
					ui.Button(c, a.tr("查看后台终端…", "Background Terminals…")).OnClick(a.openHerdrModal)
				})
				ui.Text(c, a.tr("开启后，本地终端与 Agent CLI（codex / claude / agy）由 herdr-core 托管，关闭页签或重启应用后仍继续运行。", "When enabled, local terminals and Agent CLIs (codex / claude / agy) run inside herdr-core and keep running after closing tabs or restarting.")).
					FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				ui.Checkbox(c, &a.settings.draft.HerdrNotify, a.tr("后台终端等待确认、完成或出错时通知", "Notify when a background terminal needs approval, finishes, or fails"))
				statusText := a.tr("未检测到 hc（需安装 herdr-core）", "hc not detected (install herdr-core first)")
				if strings.TrimSpace(a.settings.draft.HerdrCorePath) != strings.TrimSpace(a.settings.prefs.HerdrCorePath) {
					p := a.draftExecutable("hc", "hc", a.settings.draft.HerdrCorePath)
					if !p.ready {
						statusText = a.tr("正在检测 hc…", "Checking hc…")
					} else if p.resolved != "" {
						statusText = a.tr("已检测到 hc：", "Detected hc: ") + p.resolved
					}
				} else if a.herdr.connected {
					total, detached, _ := a.herdrCounts()
					statusText = a.tr("herdr-core 已连接", "herdr-core connected") + " · v" + a.herdr.version +
						" (" + strconv.Itoa(total) + a.tr(" 运行中 / ", " running / ") + strconv.Itoa(detached) + a.tr(" 后台)", " detached)")
				} else if a.herdr.binaryPath != "" {
					statusText = a.tr("已检测到 hc：", "Detected hc: ") + a.herdr.binaryPath
				}
				ui.Text(c, statusText).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					label := a.tr("hc 路径（可选）", "hc path (optional)")
					ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted).Shrink(0)
					ui.TextInput(c.Key("herdr-path"), &a.settings.draft.HerdrCorePath).
						Label(label).Placeholder(a.tr("自动探测 ~/.local/bin/hc", "Auto-detect hc binary")).
						Grow(1).MinWidth(0)
				})
			})
		})
	})
}

func (a *localTerm) settingsTheme(c *ui.Context) {
	theme := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, a.tr("配色风格", "Color palette")).FontSize(interfaceTextSize(c, 12)).Bold().TextColor(theme.TextMuted).Margin(0, 2)
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
			for _, style := range themeStyles {
				selected := a.settings.draft.ThemeStyle == style.id
				label := a.tr(style.chinese, style.english)
				preview := paletteFor(mygo.ThemeSource(a.settings.draft.Appearance), theme.Dark, style.id)
				card := ui.ButtonBase(c.Key(style.id)).Grow(1).Basis(0).MinWidth(0).Padding(10).Gap(10).Radius(8).
					Label(label).Selected(selected).Background(theme.Surface).Border(1, theme.Border).
					OnClick(func() { a.settings.draft.ThemeStyle = style.id })
				if selected {
					card.Background(theme.Selection).Border(1.5, theme.Accent)
				} else if card.Hovered() {
					card.Background(theme.SurfaceHover)
				}
				card.Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						ui.Box(c).FillWidth().Height(72).Radius(6).Border(1, preview.chrome.Border).Draw(func(p *ui.Painter, r ui.Rect) {
							sidebarW := r.W * 0.30
							p.Fill(ui.Rect{X: r.X, Y: r.Y, W: sidebarW, H: r.H}, preview.chrome.Background, 0)
							p.Fill(ui.Rect{X: r.X + sidebarW, Y: r.Y, W: r.W - sidebarW, H: r.H}, preview.console.Background, 0)
							p.Line(r.X+sidebarW, r.Y, r.X+sidebarW, r.Y+r.H, 1, preview.chrome.Border)
							// Sidebar hint lines
							p.Fill(ui.Rect{X: r.X + 7, Y: r.Y + 12, W: sidebarW - 14, H: 5}, preview.chrome.Selection, 2)
							p.Fill(ui.Rect{X: r.X + 7, Y: r.Y + 23, W: (sidebarW - 14) * 0.75, H: 4}, preview.chrome.Border, 2)
							p.Fill(ui.Rect{X: r.X + 7, Y: r.Y + 33, W: (sidebarW - 14) * 0.6, H: 4}, preview.chrome.Border, 2)
							// Terminal header accent tab underline + prompt lines
							termX := r.X + sidebarW + 8
							p.Fill(ui.Rect{X: termX, Y: r.Y + 11, W: 22, H: 2.5}, preview.chrome.Focus, 1)
							p.Fill(ui.Rect{X: termX, Y: r.Y + 24, W: 14, H: 4}, preview.console.Palette[2], 2)
							p.Fill(ui.Rect{X: termX + 18, Y: r.Y + 24, W: 36, H: 4}, preview.console.Foreground, 2)
							p.Fill(ui.Rect{X: termX, Y: r.Y + 36, W: 28, H: 4}, preview.console.Palette[4], 2)
							p.Fill(ui.Rect{X: termX + 32, Y: r.Y + 36, W: 18, H: 4}, preview.console.Palette[3], 2)
							p.Fill(ui.Rect{X: termX, Y: r.Y + 49, W: 6, H: 10}, preview.console.Cursor, 1)
						})
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							name := ui.Text(c, label).FontSize(interfaceTextSize(c, 13))
							if selected {
								name.Bold().TextColor(theme.Text)
							}
							ui.Spacer(c)
							if selected {
								ui.Text(c, "✓").FontSize(interfaceTextSize(c, 13)).Bold().TextColor(theme.Accent)
							}
						})
					})
				})
			}
		})
	})
	a.ensureGhosttyThemes()
	followLabel := a.tr("跟随界面主题", "Follow interface theme")
	options := append([]string{followLabel}, a.settings.ghosttyThemes...)
	selectedGhostty := a.settings.draft.TerminalTheme
	if selectedGhostty == "" {
		selectedGhostty = followLabel
	}
	ui.Row(c).MinHeight(46).AlignItems(ui.Center).Gap(10).Children(func() {
		label := a.tr("终端配色主题（Ghostty）", "Terminal color theme (Ghostty)")
		ui.Text(c, label).Grow(1).MinWidth(0)
		ui.Combobox(c.Key("ghostty-theme"), &selectedGhostty, options).Label(label).Width(220)
		if selectedGhostty == followLabel {
			a.settings.draft.TerminalTheme = ""
		} else {
			a.settings.draft.TerminalTheme = selectedGhostty
		}
		if a.settings.draft.TerminalTheme != "" {
			ui.Button(c, a.tr("重置", "Reset")).OnClick(func() {
				a.settings.draft.TerminalTheme = ""
			})
		}
	})
	if console := a.workspace.consoleTheme; console != nil {
		font := terminalFontFor(a.settings.draft)
		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(6).Background(console.Background).Border(1, c.Theme().Border).Children(func() {
			ui.Text(c, "$ git status  # "+a.tr("实时终端配色预览", "Live terminal theme preview")).
				Font(font.Family).FontSize(font.Size).TextColor(console.Foreground)
			ui.Row(c).Gap(4).Children(func() {
				for i := range 16 {
					ui.Box(c.Key(i)).Size(14, 14).Radius(2).Background(console.Palette[i])
				}
			})
		})
	}
}

func (a *localTerm) tr(chinese, english string) string {
	lang := a.settings.prefs.Language
	if a.settings.open {
		lang = a.settings.draft.Language
	}
	if lang == "en" {
		return english
	}
	return chinese
}

func (a *localTerm) settingsProxy(c *ui.Context) {
	p := &a.settings.draft
	formCard(c, a.tr("全局代理", "Global proxy"), func() {
		ui.Checkbox(c, &p.ProxyEnabled, a.tr("默认启用代理", "Enable proxy by default"))
		formInput(c, a.tr("代理地址", "Proxy URL"), &p.ProxyURL, "http://127.0.0.1:7890")
		formInput(c, a.tr("绕过代理", "Proxy bypass"), &p.NoProxy, "localhost,127.0.0.1")
		ui.Text(c, a.tr("支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H。绕过列表用逗号分隔。", "Supports HTTP, HTTPS, SOCKS5 and SOCKS5H. Separate bypass entries with commas.")).TextColor(c.Theme().TextMuted)
		ui.Text(c, a.tr("已有终端可在 Shell 提示符处右键选择「网络代理」，按回车生效。", "At an existing shell prompt, right-click Network proxy and press Enter to apply.")).TextColor(c.Theme().TextMuted)
	})
}
