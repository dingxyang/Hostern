package main

import (
	"net"
	"strings"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

type sshPastePreview struct {
	session *session
	pane    *paneNode
	term    *terminal.Terminal
	target  string
	text    string
	open    bool
}

func (p *sshPastePreview) available(active *session) bool {
	if p.session == nil || p.session != active || p.term == nil ||
		!p.session.rootPane.contains(p.pane) || p.pane.term != p.term {
		return false
	}
	select {
	case <-p.term.Done():
		return false
	default:
		return true
	}
}

func (a *localTerm) previewSSHPaste(s *session, pane *paneNode, term *terminal.Terminal, entry store.Entry, text string) bool {
	if !strings.ContainsAny(text, "\r\n") {
		return false
	}
	if a.hasOpenModal() {
		return true
	}
	p := &sshPastePreview{session: s, pane: pane, term: term, text: text, open: true}
	if !p.available(a.workspace.active) {
		return true
	}
	p.target = entry.Host
	if entry.Port != "" {
		p.target = net.JoinHostPort(strings.Trim(entry.Host, "[]"), entry.Port)
	}
	if entry.User != "" {
		p.target = entry.User + "@" + p.target
	}
	a.modals.sshPaste = p
	return true
}

func (a *localTerm) sshPasteView(c *ui.Context) {
	p := a.modals.sshPaste
	if !p.open || !p.available(a.workspace.active) {
		a.modals.sshPaste = nil
		return
	}
	c = c.Key("ssh-paste")
	preview := strings.ReplaceAll(strings.ReplaceAll(p.text, "\r\n", "\n"), "\r", "\n")
	ui.Modal(c, &p.open, func() {
		ui.Column(c).Width(460).Gap(10).Children(func() {
			ui.Text(c, a.tr("预览多行粘贴", "Preview Multiline Paste")).FontSize(interfaceTextSize(c, 17)).Bold()
			ui.Text(c, a.tr("SSH 目标 ", "SSH target ")+p.target).FillWidth()
			ui.TextArea(c, &preview).Label(a.tr("待粘贴内容", "Text to Paste")).ReadOnly(true).Height(176).FillWidth()
			ui.Text(c, a.tr("远端程序可能将换行作为回车处理。", "The remote program may treat line breaks as Enter.")).TextColor(c.Theme().TextMuted).FillWidth()
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).AutoFocus().OnClick(func() { p.open = false })
				ui.PrimaryButton(c, a.tr("确认粘贴", "Paste to SSH")).OnClick(func() {
					p.open = false
					if p.available(a.workspace.active) {
						p.term.Paste(p.text)
					}
				})
			})
		})
	})
	if !p.open {
		a.modals.sshPaste = nil
	}
}
