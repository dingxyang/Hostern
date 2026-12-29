package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

type tunnelRule struct {
	Flag   string // "-L", "-R", "-D"
	Value  string // normalized value passed after flag
	Bind   string
	Target string
	Raw    string
}

func (r tunnelRule) Spec() string {
	return r.Flag + " " + r.Value
}

func (r tunnelRule) LocalPort() string {
	if r.Flag != "-L" && r.Flag != "-D" {
		return ""
	}
	parts := strings.Split(r.Bind, ":")
	return parts[len(parts)-1]
}

func (r tunnelRule) LocalURL() string {
	port := r.LocalPort()
	if port == "" {
		return ""
	}
	host := "127.0.0.1"
	if idx := strings.LastIndexByte(r.Bind, ':'); idx > 0 {
		h := strings.Trim(r.Bind[:idx], "[]")
		if h != "" && h != "0.0.0.0" && h != "*" && h != "::" {
			host = h
		}
	}
	if r.Flag == "-D" {
		return "socks5://" + net.JoinHostPort(host, port)
	}
	return "http://" + net.JoinHostPort(host, port)
}

func parseTunnelRule(spec string) (tunnelRule, bool) {
	flag, val, ok := sshconfig.ParsePortForward(spec)
	if !ok {
		return tunnelRule{}, false
	}
	rule := tunnelRule{Flag: flag, Value: val, Raw: strings.TrimSpace(spec)}
	if flag == "-D" {
		rule.Bind = val
		return rule, true
	}
	parts := strings.Split(val, ":")
	if len(parts) == 3 {
		rule.Bind = parts[0]
		rule.Target = parts[1] + ":" + parts[2]
	} else if len(parts) >= 4 {
		rule.Bind = strings.Join(parts[:len(parts)-2], ":")
		rule.Target = parts[len(parts)-2] + ":" + parts[len(parts)-1]
	}
	return rule, true
}

func parseTunnelRules(raw string) []tunnelRule {
	specs := sshconfig.SplitPortForwards(raw)
	out := make([]tunnelRule, 0, len(specs))
	for _, s := range specs {
		if r, ok := parseTunnelRule(s); ok {
			out = append(out, r)
		}
	}
	return out
}

func buildTunnelSpec(flag, bind, target string) (tunnelRule, error) {
	flag = strings.TrimSpace(flag)
	if flag != "-L" && flag != "-R" && flag != "-D" {
		flag = "-L"
	}
	bind = strings.TrimSpace(bind)
	target = strings.TrimSpace(target)
	if bind == "" {
		return tunnelRule{}, errors.New("missing bind port")
	}
	var spec string
	if flag == "-D" {
		spec = flag + " " + bind
	} else {
		if target == "" {
			return tunnelRule{}, errors.New("missing target host:port")
		}
		if !strings.Contains(target, ":") {
			target = "127.0.0.1:" + target
		}
		spec = flag + " " + bind + ":" + target
	}
	rule, ok := parseTunnelRule(spec)
	if !ok {
		return tunnelRule{}, errors.New("invalid forward specification")
	}
	return rule, nil
}

func (a *localTerm) tunnelRuleSummary(r tunnelRule) (badge, flow string) {
	switch r.Flag {
	case "-R":
		return a.tr("远程 -R", "Remote -R"), fmt.Sprintf(a.tr("远端 %s → 本机 %s", "Remote %s → Local %s"), r.Bind, r.Target)
	case "-D":
		return "SOCKS5 -D", fmt.Sprintf(a.tr("本机动态代理 %s", "Local SOCKS5 %s"), r.Bind)
	default:
		return a.tr("本地 -L", "Local -L"), fmt.Sprintf(a.tr("本机 %s → 远端 %s", "Local %s → Remote %s"), r.Bind, r.Target)
	}
}

type tunnelDiagramNode struct {
	Tag     string
	Address string
	Tone    ui.Color
}

type tunnelDiagramSpec struct {
	Entry     tunnelDiagramNode
	Relay     tunnelDiagramNode
	Target    tunnelDiagramNode
	Hop1Label string
	Hop2Label string
	Sentence  string
	Accent    ui.Color
}

func tunnelModeAccent(theme *ui.Theme, flag string) ui.Color {
	switch flag {
	case "-R":
		if theme.Dark {
			return ui.Hex("#F0B45B")
		}
		return ui.Hex("#B96B00")
	case "-D":
		if theme.Dark {
			return ui.Hex("#5CD6BF")
		}
		return ui.Hex("#0F7A6A")
	default:
		return theme.Accent
	}
}

func (a *localTerm) tunnelSSHHostLabel(entry store.Entry) string {
	if h := strings.TrimSpace(entry.Host); h != "" {
		return h
	}
	if n := strings.TrimSpace(entry.Name); n != "" {
		return n
	}
	return a.tr("SSH 主机", "SSH Host")
}

func normalizeBindDisplay(bind string) (addr string, allInterfaces bool) {
	bind = strings.TrimSpace(bind)
	if bind == "" {
		return "127.0.0.1:8080", false
	}
	if !strings.Contains(bind, ":") {
		return "127.0.0.1:" + bind, false
	}
	if strings.HasPrefix(bind, ":") {
		return "127.0.0.1" + bind, false
	}
	idx := strings.LastIndexByte(bind, ':')
	host := strings.Trim(bind[:idx], "[]")
	port := bind[idx+1:]
	if host == "" {
		return "127.0.0.1:" + port, false
	}
	if host == "0.0.0.0" || host == "*" || host == "::" {
		if host == "*" {
			return "0.0.0.0:" + port, true
		}
		return bind, true
	}
	return bind, false
}

func isLoopbackTarget(target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return true
	}
	host := ""
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h
	} else if idx := strings.LastIndexByte(target, ':'); idx > 0 {
		host = strings.Trim(target[:idx], "[]")
	} else {
		return true
	}
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "" || host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func draftTunnelRule(flag, bind, target string) (rule tunnelRule, isExample bool) {
	flag = strings.TrimSpace(flag)
	if flag != "-L" && flag != "-R" && flag != "-D" {
		flag = "-L"
	}
	bind = strings.TrimSpace(bind)
	target = strings.TrimSpace(target)
	if bind == "" {
		isExample = true
		switch flag {
		case "-R":
			bind = "9000"
		case "-D":
			bind = "1080"
		default:
			bind = "8080"
		}
	}
	if flag != "-D" {
		if target == "" {
			isExample = true
			if flag == "-R" {
				target = "127.0.0.1:3000"
			} else {
				target = "127.0.0.1:80"
			}
		} else if !strings.Contains(target, ":") {
			target = "127.0.0.1:" + target
		}
	}
	return tunnelRule{
		Flag:   flag,
		Bind:   bind,
		Target: target,
	}, isExample
}

func (a *localTerm) buildTunnelDiagram(theme *ui.Theme, r tunnelRule, entry store.Entry) tunnelDiagramSpec {
	sshHost := a.tunnelSSHHostLabel(entry)
	accent := tunnelModeAccent(theme, r.Flag)
	relayTone := theme.Focus

	switch r.Flag {
	case "-R":
		remoteAddr := strings.TrimSpace(r.Bind)
		remoteSentenceAddrZH := remoteAddr + " "
		remoteSentenceAddrEN := remoteAddr
		if !strings.Contains(remoteAddr, ":") {
			remoteSentenceAddrZH = fmt.Sprintf("%s 端口", remoteAddr)
			remoteSentenceAddrEN = fmt.Sprintf("port %s", remoteAddr)
			remoteAddr = sshHost + ":" + remoteAddr
		} else if strings.HasPrefix(remoteAddr, ":") {
			p := strings.TrimPrefix(remoteAddr, ":")
			remoteSentenceAddrZH = fmt.Sprintf("%s 端口", p)
			remoteSentenceAddrEN = fmt.Sprintf("port %s", p)
			remoteAddr = sshHost + ":" + p
		}
		targetTag := a.tr("目标 · 本机内网", "Target · Local LAN")
		targetDesc := a.tr("本机侧目标 ", "local-side target ") + r.Target
		if isLoopbackTarget(r.Target) {
			targetTag = a.tr("目标 · 本机服务", "Target · Local")
			targetDesc = a.tr("本机服务 ", "local service ") + r.Target
		}
		return tunnelDiagramSpec{
			Entry: tunnelDiagramNode{
				Tag:     a.tr("入口 · 远端监听", "Entry · Remote"),
				Address: remoteAddr,
				Tone:    accent,
			},
			Relay: tunnelDiagramNode{
				Tag:     a.tr("中转 · 本机 SSH", "Relay · Local SSH"),
				Address: a.tr("当前设备", "This machine"),
				Tone:    relayTone,
			},
			Target: tunnelDiagramNode{
				Tag:     targetTag,
				Address: r.Target,
				Tone:    theme.Success,
			},
			Hop1Label: a.tr("SSH 反向隧道", "Reverse SSH"),
			Hop2Label: a.tr("本地转发", "Local out"),
			Sentence: a.tr(
				fmt.Sprintf("连接从远端 %s 的 %s进入，经 SSH 反向隧道回传到本机，最终到达%s。", sshHost, remoteSentenceAddrZH, targetDesc),
				fmt.Sprintf("Traffic enters at %s on remote host %s, tunnels back via SSH to this machine, and reaches %s.", remoteSentenceAddrEN, sshHost, targetDesc),
			),
			Accent: accent,
		}

	case "-D":
		bindAddr, allIf := normalizeBindDisplay(r.Bind)
		entryScope := bindAddr
		if allIf {
			entryScope += a.tr("（允许局域网访问）", " (LAN accessible)")
		}
		return tunnelDiagramSpec{
			Entry: tunnelDiagramNode{
				Tag:     a.tr("入口 · 本机 SOCKS5", "Entry · Local SOCKS5"),
				Address: bindAddr,
				Tone:    accent,
			},
			Relay: tunnelDiagramNode{
				Tag:     a.tr("出口 · SSH 主机", "Exit · SSH Host"),
				Address: sshHost,
				Tone:    relayTone,
			},
			Target: tunnelDiagramNode{
				Tag:     a.tr("目标 · 任意地址", "Target · Any Host"),
				Address: a.tr("远端可达服务", "Any remote target"),
				Tone:    theme.TextMuted,
			},
			Hop1Label: a.tr("SSH 动态隧道", "Dynamic SSH"),
			Hop2Label: a.tr("按需路由", "Route"),
			Sentence: fmt.Sprintf(
				a.tr("连接从本机 SOCKS5 代理 %s 进入，经 SSH 主机 %s 加密代理，转发到远端可达的任意目标地址。",
					"Traffic enters at local SOCKS5 proxy %s, tunnels through SSH host %s, and routes dynamically to any remote target."),
				entryScope, sshHost,
			),
			Accent: accent,
		}

	default:
		bindAddr, allIf := normalizeBindDisplay(r.Bind)
		entryScope := bindAddr
		if allIf {
			entryScope += a.tr("（允许局域网访问）", " (LAN accessible)")
		}
		targetTag := a.tr("目标 · 远端内网", "Target · Internal")
		targetDesc := a.tr("远端可达目标 ", "remote target ") + r.Target
		if isLoopbackTarget(r.Target) {
			targetTag = a.tr("目标 · 远端本机", "Target · Remote")
			targetDesc = a.tr("远端主机本机服务 ", "remote host service ") + r.Target
		}
		return tunnelDiagramSpec{
			Entry: tunnelDiagramNode{
				Tag:     a.tr("入口 · 本机监听", "Entry · Local"),
				Address: bindAddr,
				Tone:    accent,
			},
			Relay: tunnelDiagramNode{
				Tag:     a.tr("中转 · SSH 主机", "Relay · SSH Host"),
				Address: sshHost,
				Tone:    relayTone,
			},
			Target: tunnelDiagramNode{
				Tag:     targetTag,
				Address: r.Target,
				Tone:    theme.Success,
			},
			Hop1Label: a.tr("SSH 加密隧道", "SSH tunnel"),
			Hop2Label: a.tr("远端转发", "Forward"),
			Sentence: fmt.Sprintf(
				a.tr("连接从本机 %s 进入，经 SSH 主机 %s 加密转发，最终到达%s。",
					"Traffic enters at local %s, tunnels through SSH host %s, and reaches %s."),
				entryScope, sshHost, targetDesc,
			),
			Accent: accent,
		}
	}
}

func (a *localTerm) tunnelDiagramNodeView(c *ui.Context, node tunnelDiagramNode, muted bool) {
	theme := c.Theme()
	tone := node.Tone
	if muted {
		tone = theme.TextMuted
	}
	bg := theme.Surface.Mix(tone, 0.06)
	border := theme.Border.Mix(tone, 0.35)
	if muted {
		bg = theme.Surface
		border = theme.Border
	}
	ui.Column(c).Grow(1).MinWidth(0).Padding(5, 8).Gap(2).Radius(6).
		Background(bg).Border(1, border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Shrink(0).Background(tone).Role(ui.RoleNone)
			ui.Text(c, node.Tag).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 9.5)).Bold().TextColor(tone)
		})
		addrColor := theme.Text
		if muted {
			addrColor = theme.TextMuted
		}
		ui.Text(c, node.Address).SingleLine().FontSize(interfaceTextSize(c, 11.5)).TextColor(addrColor)
	})
}

func (a *localTerm) tunnelDiagramArrow(c *ui.Context, label string, col ui.Color, dashed bool) {
	theme := c.Theme()
	ui.Column(c).Width(70).Shrink(0).AlignItems(ui.Center).Gap(1).Children(func() {
		ui.Text(c, label).SingleLine().FontSize(interfaceTextSize(c, 9.5)).TextColor(theme.TextMuted)
		ui.Box(c).FillWidth().Height(12).Role(ui.RoleNone).DrawOver(func(p *ui.Painter, r ui.Rect) {
			if r.W < 12 {
				return
			}
			cy := r.Y + r.H/2
			headLen := float32(6)
			headHalf := float32(3.5)
			startX := r.X + 2
			endX := r.X + r.W - 2
			lineEnd := endX - headLen

			if dashed {
				seg := float32(4)
				gap := float32(3)
				for x := startX; x < lineEnd; x += seg + gap {
					w := min(seg, lineEnd-x)
					if w > 0 {
						p.Fill(ui.Rect{X: x, Y: cy - 0.75, W: w, H: 1.5}, col, 0.75)
					}
				}
			} else {
				p.Fill(ui.Rect{X: startX, Y: cy - 0.75, W: max(0, lineEnd-startX), H: 1.5}, col, 0.75)
			}

			var head ui.Path
			head.MoveTo(endX, cy).
				LineTo(lineEnd, cy-headHalf).
				LineTo(lineEnd, cy+headHalf).
				Close()
			p.FillPath(&head, col)
		})
	})
}

func (a *localTerm) tunnelSchematicView(c *ui.Context, spec tunnelDiagramSpec, lineColor ui.Color, dashed bool, muted bool, previewBadge string) {
	theme := c.Theme()
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
			a.tunnelDiagramNodeView(c.Key("n-entry"), spec.Entry, muted)
			a.tunnelDiagramArrow(c.Key("a-1"), spec.Hop1Label, lineColor, dashed)
			a.tunnelDiagramNodeView(c.Key("n-relay"), spec.Relay, muted)
			a.tunnelDiagramArrow(c.Key("a-2"), spec.Hop2Label, lineColor, dashed)
			a.tunnelDiagramNodeView(c.Key("n-target"), spec.Target, muted)
		})
		ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
			if previewBadge != "" {
				ui.Box(c).Padding(1, 5).Margin(1, 0, 0).Radius(3).Shrink(0).
					Background(theme.Surface.Mix(spec.Accent, 0.14)).Children(func() {
					ui.Text(c, previewBadge).SingleLine().FontSize(interfaceTextSize(c, 9.5)).Bold().TextColor(spec.Accent)
				})
			}
			sentenceColor := theme.TextMuted
			if !muted {
				sentenceColor = theme.Text.Mix(theme.TextMuted, 0.35)
			}
			ui.Text(c, spec.Sentence).Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 11.5)).TextColor(sentenceColor)
		})
	})
}

func (a *localTerm) connectionTunnelsEditor(c *ui.Context, form *editor) {
	theme := c.Theme()
	if form.tunnelType == "" {
		form.tunnelType = "-L"
	}
	addRule := func() {
		rule, err := buildTunnelSpec(form.tunnelType, form.tunnelBind, form.tunnelTarget)
		if err != nil {
			form.tunnelErr = a.tr("转发格式无效，请检查端口与目标地址（如 8080 与 127.0.0.1:80）。", "Invalid forward rule. Check bind port and target host:port (e.g. 8080 and 127.0.0.1:80).")
			return
		}
		form.tunnelErr = ""
		existing := sshconfig.SplitPortForwards(form.entry.PortForwards)
		spec := rule.Spec()
		if !slices.Contains(existing, spec) {
			existing = append(existing, spec)
			form.entry.PortForwards = strings.Join(existing, "\n")
		}
		form.tunnelBind = ""
		form.tunnelTarget = ""
	}

	formCard(c, a.tr("可视化添加端口转发", "Visual Tunnel Builder"), func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, a.tr("转发类型", "Type")).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			settingsSegmented(c, func() {
				for _, opt := range []struct{ flag, zh, en string }{
					{"-L", "本地 (-L)", "Local (-L)"},
					{"-R", "远程 (-R)", "Remote (-R)"},
					{"-D", "动态 SOCKS (-D)", "Dynamic (-D)"},
				} {
					f := opt.flag
					settingsSegmentButton(c.Key("tt:"+f), a.tr(opt.zh, opt.en), form.tunnelType == f, func() {
						form.tunnelType = f
						form.tunnelErr = ""
					})
				}
			})
		})
		ui.Row(c).FillWidth().AlignItems(ui.End).Gap(8).Children(func() {
			bindLabel := a.tr("本机端口 / 地址", "Local bind port")
			bindPlaceholder := "8080"
			if form.tunnelType == "-R" {
				bindLabel = a.tr("远端监听端口", "Remote listen port")
				bindPlaceholder = "9000"
			} else if form.tunnelType == "-D" {
				bindPlaceholder = "1080"
			}
			ui.Column(c).Width(150).Shrink(0).Gap(4).Children(func() {
				ui.Text(c, bindLabel).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				ui.TextInput(c.Key("t-bind"), &form.tunnelBind).Label(bindLabel).
					Placeholder(bindPlaceholder).FillWidth().OnSubmit(addRule)
			})
			if form.tunnelType != "-D" {
				targetLabel := a.tr("目标主机:端口", "Target host:port")
				targetPlaceholder := "127.0.0.1:80"
				if form.tunnelType == "-R" {
					targetPlaceholder = "127.0.0.1:3000"
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, targetLabel).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
					ui.TextInput(c.Key("t-target"), &form.tunnelTarget).Label(targetLabel).
						Placeholder(targetPlaceholder).FillWidth().OnSubmit(addRule)
				})
			} else {
				ui.Spacer(c)
			}
			ui.Button(c, a.tr("＋ 添加规则", "＋ Add Rule")).OnClick(addRule)
		})
		if form.tunnelErr != "" {
			ui.Text(c, form.tunnelErr).FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.Danger)
		}

		// Real-time schematic preview for the rule currently being edited
		draftRule, isExample := draftTunnelRule(form.tunnelType, form.tunnelBind, form.tunnelTarget)
		draftSpec := a.buildTunnelDiagram(theme, draftRule, form.entry)
		previewTag := a.tr("实时预览", "Live preview")
		if isExample {
			previewTag = a.tr("示例示意", "Example")
		}
		ui.Column(c.Key("draft-preview")).FillWidth().Padding(8, 10).Radius(7).
			Background(theme.Background).Border(1, theme.Border).Children(func() {
			a.tunnelSchematicView(c.Key("draft-diagram"), draftSpec, draftSpec.Accent, isExample, false, previewTag)
		})

		rules := parseTunnelRules(form.entry.PortForwards)
		if len(rules) > 0 {
			removeIdx := -1
			ui.Column(c).FillWidth().Gap(6).Margin(4, 0, 0).Children(func() {
				for i, r := range rules {
					idx := i
					rule := r
					badge, flow := a.tunnelRuleSummary(rule)
					spec := a.buildTunnelDiagram(theme, rule, form.entry)
					rowKey := c.Key(fmt.Sprintf("rule:%d:%s", idx, rule.Spec()))
					ui.Column(rowKey).FillWidth().Padding(8, 10).Gap(7).
						Radius(7).Background(theme.Background).Border(1, theme.Border).Children(func() {
						ui.Row(rowKey).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(rowKey).Padding(2, 6).Radius(4).Background(theme.Surface.Mix(spec.Accent, 0.14)).Children(func() {
								ui.Text(rowKey, badge).FontSize(interfaceTextSize(c, 10.5)).Bold().TextColor(spec.Accent)
							})
							ui.Text(rowKey, flow).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 12)).Bold()
							if url := rule.LocalURL(); url != "" {
								ui.Button(rowKey, a.tr("复制地址", "Copy URL")).OnClick(func() {
									c.Services().WriteClipboard(url)
								})
							}
							if ui.Button(rowKey, a.tr("移除", "Remove")).TextColor(theme.Danger).Clicked() {
								removeIdx = idx
							}
						})
						a.tunnelSchematicView(rowKey.Key("diag"), spec, spec.Accent, false, false, "")
					})
				}
			})
			if removeIdx >= 0 && removeIdx < len(rules) {
				rawLines := sshconfig.SplitPortForwards(form.entry.PortForwards)
				targetSpec := rules[removeIdx].Spec()
				kept := make([]string, 0, len(rawLines))
				removed := false
				for _, line := range rawLines {
					if !removed {
						if parsed, ok := parseTunnelRule(line); ok && parsed.Spec() == targetSpec {
							removed = true
							continue
						}
					}
					kept = append(kept, line)
				}
				form.entry.PortForwards = strings.Join(kept, "\n")
			}
		}
	})

	formCard(c, "", func() {
		label := a.tr("端口转发（每行一条）", "Port forwards (one per line)")
		ui.Text(c, label).FontSize(interfaceTextSize(c, 12)).Bold()
		ui.TextArea(c, &form.entry.PortForwards).Label(label).
			Placeholder("-L 8080:127.0.0.1:80\n-D 1080").Height(120).FillWidth()
	})
}

// --- Live SSH ControlMaster Dynamic Tunnel Manager ---

type tunnelManagerModal struct {
	open       bool
	session    *session
	entry      store.Entry
	master     *sshMaster
	newType    string
	newBind    string
	newTarget  string
	busy       bool
	err        string
	status     string
	portActive map[string]bool
}

func (a *localTerm) canManageSessionTunnels(s *session) bool {
	if s == nil || s.master == nil || s.master.socket == "" {
		return false
	}
	_, ok := a.sessionHostEntry(s, s.activePaneNode())
	return ok
}

func (a *localTerm) openTunnelManager(s *session) {
	if !a.canManageSessionTunnels(s) {
		return
	}
	entry, ok := a.sessionHostEntry(s, s.activePaneNode())
	if !ok {
		return
	}
	m := &tunnelManagerModal{
		open:       true,
		session:    s,
		entry:      entry,
		master:     s.master,
		newType:    "-L",
		portActive: make(map[string]bool),
	}
	a.modals.tunnelManager = m
	a.probeTunnelModalPorts(m)
}

func (a *localTerm) probeTunnelModalPorts(m *tunnelManagerModal) {
	if m == nil || m.master == nil {
		return
	}
	rules := m.allRules()
	var ports []string
	for _, item := range rules {
		if item.active {
			if p := item.rule.LocalPort(); p != "" && !slices.Contains(ports, p) {
				ports = append(ports, p)
			}
		}
	}
	if len(ports) == 0 {
		return
	}
	a.runTask(func() func() {
		found := make(map[string]bool, len(ports))
		for _, port := range ports {
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 150*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				found[port] = true
			}
		}
		return func() {
			if a.modals.tunnelManager == m && m.open {
				m.portActive = found
			}
		}
	})
}

type managedTunnelItem struct {
	rule    tunnelRule
	active  bool
	dynamic bool
}

func (m *tunnelManagerModal) allRules() []managedTunnelItem {
	baseRules := parseTunnelRules(m.entry.PortForwards)
	m.master.mu.Lock()
	canceled := slices.Clone(m.master.canceledForwards)
	dynamic := slices.Clone(m.master.dynamicForwards)
	m.master.mu.Unlock()

	var items []managedTunnelItem
	seen := make(map[string]bool)
	for _, r := range baseRules {
		spec := r.Spec()
		if seen[spec] {
			continue
		}
		seen[spec] = true
		items = append(items, managedTunnelItem{
			rule:   r,
			active: !slices.Contains(canceled, spec),
		})
	}
	for _, spec := range dynamic {
		if seen[spec] {
			continue
		}
		if r, ok := parseTunnelRule(spec); ok {
			seen[spec] = true
			items = append(items, managedTunnelItem{
				rule:    r,
				active:  !slices.Contains(canceled, spec),
				dynamic: true,
			})
		}
	}
	return items
}

func (a *localTerm) execSSHControlForward(ctx context.Context, socket, action, flag, value, host string) error {
	if a.sshControlForward != nil {
		return a.sshControlForward(ctx, socket, action, flag, value, host)
	}
	if _, err := os.Stat(socket); err != nil {
		return errors.New(a.tr("SSH 控制通道尚未建立（请等待终端完成登录认证）", "SSH control socket is not ready (complete login authentication first)"))
	}
	cmd := exec.CommandContext(ctx, sshconfig.SSHBinary(),
		"-F", os.DevNull, "-S", socket, "-O", action, flag, value, "--", host)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func (a *localTerm) toggleLiveTunnel(m *tunnelManagerModal, rule tunnelRule, enable bool, isDynamicNew bool) {
	if m == nil || m.busy || m.master == nil {
		return
	}
	action := "cancel"
	if enable {
		action = "forward"
	}
	spec := rule.Spec()
	socket := m.master.socket
	host := m.entry.Host
	m.busy = true
	m.err = ""
	m.status = ""
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := a.execSSHControlForward(ctx, socket, action, rule.Flag, rule.Value, host)
		return func() {
			m.busy = false
			if err != nil {
				m.err = err.Error()
				return
			}
			m.master.mu.Lock()
			if enable {
				m.master.canceledForwards = slices.DeleteFunc(m.master.canceledForwards, func(s string) bool { return s == spec })
				if isDynamicNew && !slices.Contains(m.master.dynamicForwards, spec) {
					m.master.dynamicForwards = append(m.master.dynamicForwards, spec)
				}
			} else {
				if !slices.Contains(m.master.canceledForwards, spec) {
					m.master.canceledForwards = append(m.master.canceledForwards, spec)
				}
			}
			m.master.mu.Unlock()
			if isDynamicNew {
				m.newBind = ""
				m.newTarget = ""
			}
			if enable {
				m.status = a.tr("已开启转发：", "Forward active: ") + spec
			} else {
				m.status = a.tr("已暂停转发：", "Forward stopped: ") + spec
			}
			a.probeTunnelModalPorts(m)
		}
	})
}

func (a *localTerm) tunnelManagerView(c *ui.Context, m *tunnelManagerModal) {
	if m == nil || !m.open {
		return
	}
	theme := c.Theme()
	title := a.tr("管理 SSH 动态隧道", "Manage SSH Tunnels")
	addDynamic := func() {
		if m.busy {
			return
		}
		rule, err := buildTunnelSpec(m.newType, m.newBind, m.newTarget)
		if err != nil {
			m.err = a.tr("请输入有效的端口转发规则（例如端口 8080，目标 127.0.0.1:80）。", "Enter a valid forward rule (e.g. bind 8080, target 127.0.0.1:80).")
			return
		}
		a.toggleLiveTunnel(m, rule, true, true)
	}

	windowWidth, windowHeight := c.Size()
	modalWidth := min(float32(660), max(float32(560), windowWidth-60))
	modalMaxHeight := min(float32(640), max(float32(420), windowHeight-60))

	ui.Modal(c, &m.open, func() {
		ui.Column(c).Width(modalWidth).MaxHeight(modalMaxHeight).Gap(10).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(interfaceTextSize(c, 17)).Bold()
					ui.Text(c, m.entry.Name+" · "+m.entry.Host+a.tr("（免重连实时生效）", " (live via ControlMaster)")).
						SingleLine().FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
				})
				ui.Button(c, a.tr("检测端口", "Refresh")).Disabled(m.busy).OnClick(func() {
					a.probeTunnelModalPorts(m)
				})
			})

			// Quick live tunnel form
			ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(8).
				Background(theme.Surface).Border(1, theme.Border).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					settingsSegmented(c, func() {
						for _, opt := range []struct{ flag, zh, en string }{
							{"-L", "本地 -L", "Local -L"},
							{"-R", "远程 -R", "Remote -R"},
							{"-D", "SOCKS -D", "SOCKS -D"},
						} {
							f := opt.flag
							settingsSegmentButton(c.Key("dyn:"+f), a.tr(opt.zh, opt.en), m.newType == f, func() {
								m.newType = f
								m.err = ""
							})
						}
					})
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					bindHint := a.tr("本地端口 (如 8080)", "Bind port (e.g. 8080)")
					if m.newType == "-R" {
						bindHint = a.tr("远程端口 (如 9000)", "Remote port (e.g. 9000)")
					}
					ui.TextInput(c.Key("dyn-bind"), &m.newBind).Label(bindHint).Placeholder(bindHint).
						Width(156).Shrink(0).Disabled(m.busy).OnSubmit(addDynamic)
					if m.newType != "-D" {
						targetHint := a.tr("目标主机:端口 (如 127.0.0.1:80)", "Target host:port (e.g. 127.0.0.1:80)")
						ui.TextInput(c.Key("dyn-target"), &m.newTarget).Label(targetHint).Placeholder(targetHint).
							Grow(1).MinWidth(0).Disabled(m.busy).OnSubmit(addDynamic)
					} else {
						ui.Spacer(c)
					}
					ui.PrimaryButton(c, a.tr("立即开启", "Start Tunnel")).Disabled(m.busy).OnClick(addDynamic)
				})

				// Real-time preview schematic for live tunnel input
				draftRule, isExample := draftTunnelRule(m.newType, m.newBind, m.newTarget)
				draftSpec := a.buildTunnelDiagram(theme, draftRule, m.entry)
				previewTag := a.tr("实时预览", "Live preview")
				if isExample {
					previewTag = a.tr("示例示意", "Example")
				}
				ui.Column(c.Key("dyn-draft-preview")).FillWidth().Padding(8, 10).Radius(7).
					Background(theme.Background).Border(1, theme.Border).Children(func() {
					a.tunnelSchematicView(c.Key("dyn-draft-diag"), draftSpec, draftSpec.Accent, isExample, false, previewTag)
				})
			})

			if m.err != "" {
				ui.Text(c, m.err).FontSize(interfaceTextSize(c, 12)).TextColor(theme.Danger)
			} else if m.status != "" {
				ui.Text(c, m.status).FontSize(interfaceTextSize(c, 12)).TextColor(theme.Success)
			}

			items := m.allRules()
			if len(items) == 0 {
				ui.Column(c).FillWidth().Padding(20, 14).Center().Radius(8).
					Background(theme.Surface).Border(1, theme.Border).Children(func() {
					ui.Text(c, a.tr("当前会话暂无端口转发规则，可在上方直接开启。", "No port forwards configured. Start a live tunnel above.")).
						FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
				})
			} else {
				ui.Scroll(c).FillWidth().MaxHeight(300).Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						for _, item := range items {
							it := item
							badge, flow := a.tunnelRuleSummary(it.rule)
							spec := a.buildTunnelDiagram(theme, it.rule, m.entry)
							rowKey := c.Key("live:" + it.rule.Spec())
							ui.Column(rowKey).FillWidth().Padding(8, 12).Gap(7).
								Radius(7).Background(theme.Surface).Border(1, theme.Border).Children(func() {
								dotColor := theme.TextMuted
								lineColor := theme.TextMuted
								if it.active {
									dotColor = spec.Accent
									lineColor = spec.Accent
									if p := it.rule.LocalPort(); p != "" && m.portActive[p] {
										dotColor = theme.Success
										lineColor = theme.Success
									}
								}
								ui.Row(rowKey).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Box(rowKey).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor)
									badgeColor := spec.Accent
									badgeBg := theme.Background.Mix(spec.Accent, 0.14)
									if !it.active {
										badgeColor = theme.TextMuted
										badgeBg = theme.Background
									}
									ui.Box(rowKey).Padding(2, 6).Radius(4).Background(badgeBg).Children(func() {
										ui.Text(rowKey, badge).FontSize(interfaceTextSize(c, 10.5)).Bold().TextColor(badgeColor)
									})
									ui.Column(rowKey).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Text(rowKey, flow).SingleLine().FontSize(interfaceTextSize(c, 12.5)).Bold()
										stateLabel := a.tr("已暂停", "Paused")
										if it.active {
											stateLabel = a.tr("生效中", "Active")
											if p := it.rule.LocalPort(); p != "" && m.portActive[p] {
												stateLabel = a.tr("本地监听中", "Listening locally")
											}
										}
										if it.dynamic {
											stateLabel += a.tr(" · 临时动态规则", " · Dynamic")
										}
										ui.Text(rowKey, stateLabel).SingleLine().FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
									})
									if it.active {
										if url := it.rule.LocalURL(); url != "" {
											ui.Button(rowKey, a.tr("复制地址", "Copy URL")).OnClick(func() {
												c.Services().WriteClipboard(url)
											})
										}
										ui.Button(rowKey, a.tr("停止", "Stop")).TextColor(theme.Danger).Disabled(m.busy).OnClick(func() {
											a.toggleLiveTunnel(m, it.rule, false, false)
										})
									} else {
										ui.Button(rowKey, a.tr("恢复开启", "Enable")).Disabled(m.busy).OnClick(func() {
											a.toggleLiveTunnel(m, it.rule, true, false)
										})
									}
								})
								a.tunnelSchematicView(rowKey.Key("diag"), spec, lineColor, !it.active, !it.active, "")
							})
						}
					})
				})
			}

			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				ui.Button(c, a.tr("关闭", "Close")).OnClick(func() { m.open = false })
			})
		})
	}).Label(title)
}
