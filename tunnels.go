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
			if form.tunnelType == "-R" {
				bindLabel = a.tr("远端监听端口", "Remote listen port")
			}
			ui.Column(c).Width(150).Shrink(0).Gap(4).Children(func() {
				ui.Text(c, bindLabel).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				ui.TextInput(c.Key("t-bind"), &form.tunnelBind).Label(bindLabel).
					Placeholder("8080").FillWidth().OnSubmit(addRule)
			})
			if form.tunnelType != "-D" {
				targetLabel := a.tr("目标主机:端口", "Target host:port")
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, targetLabel).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
					ui.TextInput(c.Key("t-target"), &form.tunnelTarget).Label(targetLabel).
						Placeholder("127.0.0.1:80").FillWidth().OnSubmit(addRule)
				})
			} else {
				ui.Spacer(c)
			}
			ui.Button(c, a.tr("＋ 添加规则", "＋ Add Rule")).OnClick(addRule)
		})
		if form.tunnelErr != "" {
			ui.Text(c, form.tunnelErr).FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.Danger)
		}

		rules := parseTunnelRules(form.entry.PortForwards)
		if len(rules) > 0 {
			removeIdx := -1
			ui.Column(c).FillWidth().Gap(5).Margin(4, 0, 0).Children(func() {
				for i, r := range rules {
					idx := i
					rule := r
					badge, flow := a.tunnelRuleSummary(rule)
					rowKey := c.Key(fmt.Sprintf("rule:%d:%s", idx, rule.Spec()))
					ui.Row(rowKey).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).
						Radius(6).Background(theme.Background).Border(1, theme.Border).Children(func() {
						ui.Box(rowKey).Padding(2, 6).Radius(4).Background(theme.Selection).Children(func() {
							ui.Text(rowKey, badge).FontSize(interfaceTextSize(c, 10.5)).Bold().TextColor(theme.Accent)
						})
						ui.Text(rowKey, flow).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 12))
						if url := rule.LocalURL(); url != "" {
							ui.Button(rowKey, a.tr("复制地址", "Copy URL")).OnClick(func() {
								c.Services().WriteClipboard(url)
							})
						}
						if ui.Button(rowKey, a.tr("移除", "Remove")).TextColor(theme.Danger).Clicked() {
							removeIdx = idx
						}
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

	ui.Modal(c, &m.open, func() {
		ui.Column(c).Width(560).MaxHeight(520).Gap(10).Children(func() {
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
				ui.Scroll(c).FillWidth().MaxHeight(240).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, item := range items {
							it := item
							badge, flow := a.tunnelRuleSummary(it.rule)
							rowKey := c.Key("live:" + it.rule.Spec())
							ui.Row(rowKey).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
								Radius(7).Background(theme.Surface).Border(1, theme.Border).Children(func() {
								dotColor := theme.TextMuted
								if it.active {
									dotColor = theme.Accent
									if p := it.rule.LocalPort(); p != "" && m.portActive[p] {
										dotColor = theme.Success
									}
								}
								ui.Box(rowKey).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor)
								ui.Box(rowKey).Padding(2, 6).Radius(4).Background(theme.Selection).Children(func() {
									ui.Text(rowKey, badge).FontSize(interfaceTextSize(c, 10.5)).Bold().TextColor(theme.Accent)
								})
								ui.Column(rowKey).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Text(rowKey, flow).SingleLine().FontSize(interfaceTextSize(c, 12.5))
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
