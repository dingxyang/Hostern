package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var broadcastAccentColor = ui.Hex("#CF873B")

type broadcastCandidate struct {
	session *session
	pane    *paneNode
	label   string
}

type broadcastPickerModal struct {
	open     bool
	selected map[*paneNode]bool
}

func isLiveTerminalPane(node *paneNode) bool {
	if node == nil || node.files != nil || node.term == nil {
		return false
	}
	select {
	case <-node.term.Done():
		return false
	default:
		return true
	}
}

func (a *localTerm) allLiveTerminalPanes() []broadcastCandidate {
	var out []broadcastCandidate
	for _, s := range a.workspace.tabs {
		if s == nil || !s.isTerminal() {
			continue
		}
		leaves := s.ensureRootPane().leaves()
		termIdx := 0
		totalTerms := 0
		for _, leaf := range leaves {
			if isLiveTerminalPane(leaf) {
				totalTerms++
			}
		}
		for _, leaf := range leaves {
			if !isLiveTerminalPane(leaf) {
				continue
			}
			termIdx++
			label := s.name
			if totalTerms > 1 {
				label = fmt.Sprintf(a.tr("%s · 分屏 #%d", "%s · Pane #%d"), s.name, termIdx)
			}
			out = append(out, broadcastCandidate{
				session: s,
				pane:    leaf,
				label:   label,
			})
		}
	}
	return out
}

func (a *localTerm) pruneBroadcastGroup() int {
	if len(a.workspace.broadcastPanes) == 0 {
		return 0
	}
	liveSet := make(map[*paneNode]bool)
	for _, c := range a.allLiveTerminalPanes() {
		liveSet[c.pane] = true
	}
	for node := range a.workspace.broadcastPanes {
		if !liveSet[node] {
			delete(a.workspace.broadcastPanes, node)
		}
	}
	if len(a.workspace.broadcastPanes) < 2 {
		clear(a.workspace.broadcastPanes)
		return 0
	}
	return len(a.workspace.broadcastPanes)
}

func (a *localTerm) activeBroadcastCount() int {
	return a.pruneBroadcastGroup()
}

func (a *localTerm) isPaneBroadcasting(node *paneNode) bool {
	if node == nil || a.pruneBroadcastGroup() < 2 {
		return false
	}
	return a.workspace.broadcastPanes[node]
}

func (a *localTerm) stopBroadcast() {
	clear(a.workspace.broadcastPanes)
	a.focusActiveTerminal()
}

func (a *localTerm) toggleTabBroadcast(s *session) {
	if a.activeBroadcastCount() > 1 {
		a.stopBroadcast()
		return
	}
	if s == nil {
		s = a.workspace.active
	}
	if s != nil && s.isTerminal() {
		var live []*paneNode
		for _, leaf := range s.ensureRootPane().leaves() {
			if isLiveTerminalPane(leaf) {
				live = append(live, leaf)
			}
		}
		if len(live) >= 2 {
			if a.workspace.broadcastPanes == nil {
				a.workspace.broadcastPanes = make(map[*paneNode]bool)
			}
			clear(a.workspace.broadcastPanes)
			for _, leaf := range live {
				a.workspace.broadcastPanes[leaf] = true
			}
			a.focusActiveTerminal()
			return
		}
	}
	a.openBroadcastPicker()
}

func (a *localTerm) openBroadcastPicker() {
	candidates := a.allLiveTerminalPanes()
	sel := make(map[*paneNode]bool, len(candidates))
	if a.activeBroadcastCount() >= 2 {
		for node := range a.workspace.broadcastPanes {
			sel[node] = true
		}
	} else {
		for _, cand := range candidates {
			if cand.session == a.workspace.active {
				sel[cand.pane] = true
			}
		}
	}
	a.modals.broadcastPicker = &broadcastPickerModal{
		open:     true,
		selected: sel,
	}
}

func (a *localTerm) bindPaneBroadcastHook(node *paneNode) {
	if node == nil || node.term == nil {
		return
	}
	node.term.SetUserInputHook(func(data []byte, pasteText string, isPaste bool) {
		a.broadcastToPeers(node, data, pasteText, isPaste)
	})
}

func (a *localTerm) broadcastToPeers(source *paneNode, data []byte, pasteText string, isPaste bool) {
	if source == nil {
		return
	}
	deliver := func() {
		if !a.isPaneBroadcasting(source) {
			return
		}
		for peer := range a.workspace.broadcastPanes {
			if peer == source || !isLiveTerminalPane(peer) {
				continue
			}
			if isPaste {
				peer.term.Paste(pasteText)
			} else if len(data) > 0 {
				peer.term.Send(data)
			}
		}
	}
	if a.update != nil {
		a.update(deliver)
	} else {
		deliver()
	}
}

func (a *localTerm) renderBroadcastBanner(c *ui.Context) {
	count := a.activeBroadcastCount()
	if count < 2 {
		return
	}
	theme := c.Theme()
	bg := broadcastAccentColor.Mix(theme.Background, 0.84)
	ui.Row(c).Height(28).PaddingX(10).Gap(8).AlignItems(ui.Center).Shrink(0).
		Background(bg).Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(broadcastAccentColor)
		msg := fmt.Sprintf(
			a.tr("正在向 %d 个终端同步广播输入", "Broadcasting input to %d terminals"),
			count,
		)
		ui.Text(c, msg).SingleLine().FontSize(interfaceTextSize(c, 11.5)).Bold().
			TextColor(theme.Text).Grow(1).MinWidth(0)
		targetBtn := ui.ButtonBase(c.Key("broadcast-targets")).Height(21).PaddingX(8).Radius(4).Center().
			Label(a.tr("选择广播目标", "Broadcast Targets")).Background(theme.Surface).Border(1, theme.Border).
			OnClick(a.openBroadcastPicker)
		if targetBtn.Hovered() {
			targetBtn.Background(theme.SurfaceHover)
		}
		targetBtn.Children(func() {
			ui.Text(c, a.tr("目标…", "Targets…")).FontSize(interfaceTextSize(c, 11)).TextColor(theme.Text)
		})
		stopBtn := ui.ButtonBase(c.Key("stop-broadcast")).Height(21).PaddingX(8).Radius(4).Center().
			Label(a.tr("退出广播", "Stop Broadcast")).Background(theme.Surface).Border(1, broadcastAccentColor).
			OnClick(a.stopBroadcast)
		if stopBtn.Hovered() {
			stopBtn.Background(theme.SurfaceHover)
		}
		stopBtn.Children(func() {
			ui.Text(c, a.tr("退出广播 (⌘⇧I)", "Stop (⌘⇧I)")).FontSize(interfaceTextSize(c, 11)).
				Bold().TextColor(broadcastAccentColor)
		})
	})
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(broadcastAccentColor.Mix(theme.Border, 0.45))
}

func (a *localTerm) broadcastPickerView(c *ui.Context, m *broadcastPickerModal) {
	if m == nil || !m.open {
		return
	}
	theme := c.Theme()
	candidates := a.allLiveTerminalPanes()
	title := a.tr("多终端广播输入", "Broadcast Input to Terminals")

	selectedCount := 0
	for _, cand := range candidates {
		if m.selected[cand.pane] {
			selectedCount++
		}
	}

	ui.Modal(c, &m.open, func() {
		ui.Column(c).Width(420).MaxHeight(460).Gap(10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, title).FontSize(interfaceTextSize(c, 17)).Bold()
				ui.Text(c, a.tr("勾选至少 2 个运行中的终端，键盘输入与快捷命令将同步发送。", "Select at least 2 active terminals to mirror keyboard input and quick commands.")).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			if len(candidates) < 2 {
				ui.Column(c).FillWidth().Padding(16, 12).Radius(8).
					Background(theme.Surface).Border(1, theme.Border).Children(func() {
					ui.Text(c, a.tr("当前运行中的终端不足 2 个，请先打开更多页签或分屏。", "At least 2 running terminals are needed to start broadcast mode.")).
						FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
				})
			} else {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Button(c, a.tr("全选", "Select All")).OnClick(func() {
						for _, cand := range candidates {
							m.selected[cand.pane] = true
						}
					})
					ui.Button(c, a.tr("清空", "Clear")).OnClick(func() {
						clear(m.selected)
					})
				})
				ui.Scroll(c).FillWidth().MaxHeight(240).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, cand := range candidates {
							item := cand
							checked := m.selected[item.pane]
							ui.Checkbox(c.Key(item.pane.id), &checked, item.label)
							if checked {
								m.selected[item.pane] = true
							} else {
								delete(m.selected, item.pane)
							}
						}
					})
				})
			}
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if a.activeBroadcastCount() >= 2 {
					ui.Button(c, a.tr("停止广播", "Stop Broadcast")).TextColor(theme.Danger).OnClick(func() {
						a.stopBroadcast()
						m.open = false
					})
				}
				ui.Spacer(c)
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { m.open = false })
				ui.PrimaryButton(c, a.tr("开启广播", "Start Broadcast")).Disabled(selectedCount < 2).OnClick(func() {
					if a.workspace.broadcastPanes == nil {
						a.workspace.broadcastPanes = make(map[*paneNode]bool)
					}
					clear(a.workspace.broadcastPanes)
					for _, cand := range candidates {
						if m.selected[cand.pane] {
							a.workspace.broadcastPanes[cand.pane] = true
						}
					}
					m.open = false
					a.focusActiveTerminal()
				})
			})
		})
	}).Label(title)
}

// --- Session Output Logging ---

func sanitizeLogFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "terminal"
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r > 127:
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "terminal"
	}
	return out
}

func (a *localTerm) toggleSessionLogging(s *session, node *paneNode) {
	if s == nil {
		return
	}
	if node == nil {
		node = s.activePaneNode()
	}
	if node == nil || node.files != nil || node.term == nil {
		return
	}
	term := node.term
	if current := term.LogPath(); current != "" {
		_ = term.StopLogging()
		a.workspace.terminalErrors = append(a.workspace.terminalErrors,
			a.tr("已停止日志录制：", "Stopped session logging: ")+filepath.Base(current))
		return
	}
	defaultName := fmt.Sprintf("%s-%s.log", sanitizeLogFileName(s.name), time.Now().Format("20060102-150405"))
	title := a.tr("保存终端会话日志", "Save Terminal Session Log")
	a.runTask(func() func() {
		var chosen string
		var err error
		if a.pickSessionLogPath != nil {
			chosen, err = a.pickSessionLogPath(defaultName)
		} else {
			chosen, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      a.win,
				Title:       title,
				DefaultPath: defaultName,
				Filters:     []mygo.FileFilter{{Name: "Log", Extensions: []string{"log", "txt"}}},
			})
		}
		if err != nil || strings.TrimSpace(chosen) == "" {
			return func() {
				if err != nil {
					a.workspace.terminalErrors = append(a.workspace.terminalErrors,
						a.tr("无法创建日志文件：", "Could not open log file: ")+a.formatError(err))
				}
			}
		}
		startErr := term.StartLogging(chosen)
		return func() {
			if startErr != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("无法开始录制日志：", "Could not start session logging: ")+a.formatError(startErr))
				return
			}
			a.workspace.terminalErrors = append(a.workspace.terminalErrors,
				a.tr("正在录制终端输出：", "Recording terminal output: ")+filepath.Base(chosen))
		}
	})
}
