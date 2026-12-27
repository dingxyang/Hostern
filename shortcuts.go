package main

import (
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

type shortcutAction struct {
	zh, en, defaultChord string
}

const closeTabShortcut = 1

var shortcutActions = [...]shortcutAction{
	{"新建本地终端", "New local terminal", store.DefaultShortcutChords[0]},
	{"关闭当前页签", "Close current tab", store.DefaultShortcutChords[1]},
	{"切换侧栏", "Toggle sidebar", store.DefaultShortcutChords[2]},
	{"打开系统设置", "Open settings", store.DefaultShortcutChords[3]},
	{"切换视图模式", "Cycle view mode", store.DefaultShortcutChords[4]},
}

// App shortcuts require Command so ordinary terminal input stays available.
func shortcutKey(chord string) (ui.Modifiers, ui.Key) {
	tail, ok := strings.CutPrefix(chord, "⌘")
	if !ok {
		return 0, ui.KeyUnknown
	}
	mods := ui.Super
	for _, modifier := range []struct {
		glyph string
		flag  ui.Modifiers
	}{{"⌥", ui.Alt}, {"⇧", ui.Shift}} {
		if rest, found := strings.CutPrefix(tail, modifier.glyph); found {
			tail, mods = rest, mods|modifier.flag
		}
	}
	if tail == "," {
		return mods, ui.KeyComma
	}
	if len(tail) == 1 && tail[0] >= 'A' && tail[0] <= 'Z' &&
		(mods != ui.Super || !strings.Contains("ACHMQVXZ", tail)) {
		return mods, ui.KeyA + ui.Key(tail[0]-'A')
	}
	return 0, ui.KeyUnknown
}

func validShortcut(chord string) bool {
	return store.ValidShortcutChord(chord)
}

func recordedShortcut(mods ui.Modifiers, key ui.Key) string {
	if mods&ui.Super == 0 || mods & ^(ui.Super|ui.Alt|ui.Shift) != 0 {
		return ""
	}
	chord := "⌘"
	if mods&ui.Alt != 0 {
		chord += "⌥"
	}
	if mods&ui.Shift != 0 {
		chord += "⇧"
	}
	switch {
	case key == ui.KeyComma:
		chord += ","
	case key >= ui.KeyA && key <= ui.KeyZ:
		chord += string(rune('A' + key - ui.KeyA))
	default:
		return ""
	}
	if validShortcut(chord) {
		return chord
	}
	return ""
}

func (a *localTerm) shortcutBinding(index int) (ui.Modifiers, ui.Key) {
	chord := a.settings.prefs.Shortcuts[index]
	if !validShortcut(chord) {
		chord = shortcutActions[index].defaultChord
	}
	return shortcutKey(chord)
}

func (a *localTerm) hasOpenModal() bool {
	if a.settings.open ||
		a.herdr.modalOpen ||
		a.modals.confirm ||
		a.modals.confirmCloseOpen ||
		a.modals.confirmQuit ||
		a.modals.palette.open ||
		a.modals.sshPaste != nil && a.modals.sshPaste.open ||
		a.modals.sshImport != nil && a.modals.sshImport.open ||
		a.modals.editor != nil && a.modals.editor.open ||
		a.modals.tabTitle != nil && a.modals.tabTitle.open ||
		a.modals.tabColorPicker != nil && a.modals.tabColorPicker.open ||
		a.modals.quickCommandForm != nil && a.modals.quickCommandForm.open ||
		a.modals.tunnelManager != nil && a.modals.tunnelManager.open ||
		a.modals.quickCommandVars != nil && a.modals.quickCommandVars.open ||
		a.modals.broadcastPicker != nil && a.modals.broadcastPicker.open {
		return true
	}
	if s := a.workspace.active; s != nil && s.hasOpenFileForm() {
		return true
	}
	return false
}

func (a *localTerm) handleShortcuts(c *ui.Context) {
	if a.hasOpenModal() {
		return
	}
	actions := [...]func(){
		func() { a.openLocal(c) },
		func() {
			if s := a.workspace.active; s != nil {
				if s.isTerminal() && s.paneCount() > 1 {
					a.closePaneNode(s, s.activePaneNode())
					return
				}
				a.requestCloseTab(s)
			}
		},
		a.toggleSidebar,
		a.openSettings,
		a.cycleViewMode,
	}
	for i, run := range actions {
		mods, key := a.shortcutBinding(i)
		if key != ui.KeyUnknown && c.Shortcut(mods, key) {
			run()
			return
		}
	}
	if c.Shortcut(ui.Super, ui.KeyK) {
		a.openCommandPalette()
		return
	}
	if c.Shortcut(ui.Super, ui.KeyF) {
		a.openTerminalSearch()
		return
	}
	if c.Shortcut(ui.Super, ui.KeyD) {
		a.splitActiveTab(splitHorizontal)
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyD) {
		a.splitActiveTab(splitVertical)
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyBracketLeft) {
		a.cycleVisibleTab(-1)
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyBracketRight) {
		a.cycleVisibleTab(1)
		return
	}
	if c.Shortcut(ui.Super, ui.KeyBracketLeft) {
		a.cycleActivePane(-1)
		return
	}
	if c.Shortcut(ui.Super, ui.KeyBracketRight) {
		a.cycleActivePane(1)
		return
	}
	if c.Shortcut(ui.Super|ui.Alt, ui.KeyLeft) {
		a.focusAdjacentPane(-1, 0)
		return
	}
	if c.Shortcut(ui.Super|ui.Alt, ui.KeyRight) {
		a.focusAdjacentPane(1, 0)
		return
	}
	if c.Shortcut(ui.Super|ui.Alt, ui.KeyUp) {
		a.focusAdjacentPane(0, -1)
		return
	}
	if c.Shortcut(ui.Super|ui.Alt, ui.KeyDown) {
		a.focusAdjacentPane(0, 1)
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyEnter) {
		a.toggleZoomActivePane()
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyI) {
		a.toggleTabBroadcast(a.workspace.active)
		return
	}
	if c.Shortcut(ui.Super, ui.KeyEqual) || c.Shortcut(ui.Super|ui.Shift, ui.KeyEqual) {
		a.zoomActiveTerminal(1)
		return
	}
	if c.Shortcut(ui.Super, ui.KeyMinus) {
		a.zoomActiveTerminal(-1)
		return
	}
	if c.Shortcut(ui.Super, ui.Key0) {
		a.zoomActiveTerminal(0)
		return
	}
	for i := range 9 {
		if c.Shortcut(ui.Super, ui.Key1+ui.Key(i)) {
			a.activateVisibleTab(i)
			return
		}
	}
	if c.Shortcut(ui.Super, ui.KeyR) {
		if s := a.workspace.active; s != nil && s.isTerminal() {
			if node := s.activePaneNode(); node != nil && node.files == nil && node.term != nil {
				select {
				case <-node.term.Done():
					a.reconnectPane(s, node)
					return
				default:
				}
			}
		}
	}
}

func (a *localTerm) settingsShortcuts(c *ui.Context) {
	theme := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, a.tr("点击键位录入，Esc 取消，Delete 清除。", "Click a binding to record. Esc cancels, Delete clears.")).
			FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted).MinWidth(0)
		ui.Spacer(c)
		ui.Button(c, a.tr("恢复默认", "Reset defaults")).OnClick(func() {
			for i, action := range shortcutActions {
				a.settings.draft.Shortcuts[i] = action.defaultChord
			}
			a.settings.recordingShortcut, a.settings.err = 0, ""
		})
	})
	settingsSection(c, a.tr("应用快捷键", "Application shortcuts"), func() {
		for i, action := range shortcutActions {
			if i > 0 {
				settingsDivider(c)
			}
			label := a.tr(action.zh, action.en)
			ui.Row(c.Key(i)).MinHeight(46).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Text(c, label)
				ui.Spacer(c)
				recording := a.settings.recordingShortcut == i+1
				title := a.settings.draft.Shortcuts[i]
				if recording {
					title = a.tr("请按组合键…", "Press shortcut…")
				}
				button := ui.Button(c, title).MinWidth(116).OnClick(func() {
					a.settings.recordingShortcut, a.settings.err = i+1, ""
				})
				if recording {
					button.Background(theme.Selection).Border(1.5, theme.Accent).TextColor(theme.Accent)
				} else if title == "—" {
					button.TextColor(theme.TextMuted)
				}
				button.HandleInput(func(ev ui.InputEvent) bool {
					if a.settings.recordingShortcut != i+1 || ev.Kind != ui.InputKeyDown {
						return false
					}
					if ev.Mods == 0 && ev.Key == ui.KeyEscape {
						a.settings.recordingShortcut, a.settings.err = 0, ""
						return true
					}
					chord := recordedShortcut(ev.Mods, ev.Key)
					if ev.Mods == 0 && (ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete) {
						chord = "—"
					}
					if chord == "" {
						a.settings.err = a.tr("请输入带 ⌘ 的字母或逗号组合键。", "Use Command with a letter or comma.")
						return true
					}
					for j, assigned := range a.settings.draft.Shortcuts {
						if j != i && chord != "—" && assigned == chord {
							other := shortcutActions[j]
							a.settings.err = a.tr("快捷键已用于", "Shortcut already used by ") + a.tr(other.zh, other.en)
							return true
						}
					}
					a.settings.draft.Shortcuts[i] = chord
					a.settings.recordingShortcut, a.settings.err = 0, ""
					return true
				})
			})
		}
	})
	builtInShortcuts := [...]struct {
		zh, en, chord string
	}{
		{"快速启动器", "Command Palette", "⌘K"},
		{"在终端中查找", "Find in terminal", "⌘F"},
		{"向右分屏 / 向下分屏", "Split right / Split down", "⌘D / ⌘⇧D"},
		{"切换上 / 下一个分屏", "Focus previous / next pane", "⌘[ / ⌘]"},
		{"按方向切换分屏焦点", "Directional pane focus", "⌘⌥← ↑ ↓ →"},
		{"最大化 / 还原当前分屏", "Maximize / restore active pane", "⌘⇧↩"},
		{"多终端同步广播输入", "Broadcast input to terminals", "⌘⇧I"},
		{"切换上 / 下一个页签", "Previous / next tab", "⌘⇧[ / ⌘⇧]"},
		{"按序号跳转页签", "Switch to tab 1–9", "⌘1 – ⌘9"},
		{"放大 / 缩小 / 重置终端字号", "Zoom in / out / reset terminal font", "⌘+ / ⌘- / ⌘0"},
		{"重连已断开的会话", "Reconnect ended session", "⌘R"},
	}
	settingsSection(c, a.tr("内置工作区与终端快捷键", "Built-in workspace & terminal shortcuts"), func() {
		for i, item := range builtInShortcuts {
			if i > 0 {
				settingsDivider(c)
			}
			ui.Row(c.Key("builtin:"+item.chord)).MinHeight(40).Padding(6, 14).AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Text(c, a.tr(item.zh, item.en))
				ui.Spacer(c)
				ui.Box(c).Padding(3, 8).Radius(5).Background(theme.Background).Border(1, theme.Border).Children(func() {
					ui.Text(c, item.chord).FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.TextMuted)
				})
			})
		}
	})
}
