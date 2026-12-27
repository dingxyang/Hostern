package main

import (
	"context"
	"fmt"

	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"

	"github.com/egoist/mygo/ui"
)

type herdrState struct {
	statuses      map[string]*herdr.Status
	client        *herdr.Client // optional override for tests
	binaryPath    string
	probed        bool
	binaryChecked time.Time
	connected     bool
	version       string
	terminals     []herdr.TerminalInfo
	lastErr       string
	loading       bool
	refreshing    bool
	modalOpen     bool
	confirmStop   bool
	pollStop      chan struct{}
	pollRunning   bool
	pollInterval  time.Duration
	binaryKey     string
}

func (a *localTerm) herdrClient() *herdr.Client {
	if a.herdr.client != nil {
		return a.herdr.client
	}
	bin := a.herdr.binaryPath
	if bin == "" {
		bin = herdr.FindBinary(a.settings.prefs.HerdrCorePath)
	}
	return &herdr.Client{BinaryPath: bin}
}

func colorHex(c ui.Color) string {
	if c.A == 0 {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func herdrDisplayFor(theme *terminal.Theme) *herdr.Display {
	if theme == nil {
		return nil
	}
	d := &herdr.Display{
		FG:     colorHex(theme.Foreground),
		BG:     colorHex(theme.Background),
		Cursor: colorHex(theme.Cursor),
	}
	if d.FG == "" && d.BG == "" && d.Cursor == "" {
		return nil
	}
	return d
}

func herdrRunEnv(extra []string) map[string]string {
	env := map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
	}
	if runtime.GOOS != "windows" && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		env["LANG"] = "en_US.UTF-8"
	}
	for _, kv := range extra {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.TrimSpace(k) != "" {
			env[strings.TrimSpace(k)] = v
		}
	}
	return env
}

func (a *localTerm) ensureHerdrProbe() {
	key := strings.TrimSpace(a.settings.prefs.HerdrCorePath)
	if !a.herdr.probed || a.herdr.binaryKey != key {
		a.refreshHerdrState()
	}
}

func (a *localTerm) refreshHerdrState() {
	a.refreshHerdrStateWith(false)
}

func (a *localTerm) refreshHerdrStateInteractive() {
	a.herdr.lastErr = ""
	a.refreshHerdrStateWith(true)
}

func (a *localTerm) refreshHerdrStateWith(showLoading bool) {
	if a.herdr.loading || a.herdr.refreshing {
		return
	}
	a.herdr.refreshing = true
	if showLoading {
		a.herdr.loading = true
	}
	customPath := strings.TrimSpace(a.settings.prefs.HerdrCorePath)
	clientOverride := a.herdr.client
	existingBin := a.herdr.binaryPath
	resolveBin := !a.herdr.probed || a.herdr.binaryKey != customPath || existingBin == "" && time.Since(a.herdr.binaryChecked) > time.Minute
	connected := a.herdr.connected
	a.runTask(func() func() {
		client := clientOverride
		bin := existingBin
		if client == nil {
			if resolveBin {
				bin = herdr.FindBinary(customPath)
			}
			client = &herdr.Client{BinaryPath: bin}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var status *herdr.ServerStatus
		var statusErr, listErr error
		var list []herdr.TerminalInfo
		if !connected {
			status, statusErr = client.ServerStatus(ctx)
		}
		if statusErr == nil {
			var res *herdr.ListResult
			res, listErr = client.List(ctx, false)
			if listErr == nil {
				list = res.Terminals
			} else if connected {
				status, statusErr = client.ServerStatus(ctx)
			}
		}
		return func() {
			a.herdr.refreshing = false
			if showLoading {
				a.herdr.loading = false
			}
			if strings.TrimSpace(a.settings.prefs.HerdrCorePath) != customPath {
				a.refreshHerdrState()
				return
			}
			a.herdr.probed = true
			if resolveBin {
				a.herdr.binaryChecked = time.Now()
			}
			a.herdr.binaryPath, a.herdr.binaryKey = bin, customPath
			if statusErr != nil {
				a.herdr.connected = false
				a.herdr.confirmStop = false
				a.herdr.version = ""
				a.herdr.terminals = nil
				a.herdr.statuses = nil
				if a.workspace.restorePending && !a.workspace.restoreReported {
					a.workspace.restoreReported = true
					a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.tr("等待连接 herdr-core 以恢复工作区：", "Waiting for herdr-core to restore the workspace: ")+a.formatError(statusErr))
				}
				if a.herdr.modalOpen && !herdr.IsNotRunning(statusErr) {
					a.herdr.lastErr = statusErr.Error()
				}
				return
			}
			a.herdr.connected = true
			if status != nil {
				a.herdr.version = status.Version
			}
			if listErr != nil {
				a.herdr.lastErr = listErr.Error()
				return
			}
			a.updateHerdrTerminals(list)
			a.restoreHerdrWorkspace(list)
			a.herdr.lastErr = ""
		}
	})
}

func (a *localTerm) syncHerdrPolling() {
	shouldPoll := a.win != nil && (a.settings.prefs.HerdrCore || a.herdr.modalOpen)
	if !shouldPoll {
		a.stopHerdrPolling()
		return
	}
	interval := 3 * time.Second
	if !a.workspace.windowFocused && !a.herdr.modalOpen {
		interval = 15 * time.Second
	}
	if a.herdr.pollRunning && a.herdr.pollInterval == interval {
		return
	}
	a.stopHerdrPolling()
	a.herdr.pollInterval = interval
	stop := make(chan struct{})
	a.herdr.pollStop = stop
	a.herdr.pollRunning = true
	update := a.update
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if update != nil {
					update(func() {
						if a.settings.prefs.HerdrCore || a.herdr.modalOpen {
							a.refreshHerdrState()
						}
					})
				}
			}
		}
	}()
}

func (a *localTerm) stopHerdrPolling() {
	if a.herdr.pollRunning && a.herdr.pollStop != nil {
		close(a.herdr.pollStop)
		a.herdr.pollStop = nil
		a.herdr.pollRunning = false
	}
}

func (a *localTerm) openHerdrModal() {
	a.herdr.modalOpen = true
	a.herdr.confirmStop = false
	a.herdr.lastErr = ""
	a.refreshHerdrState()
	a.syncHerdrPolling()
}

func (a *localTerm) closeHerdrModal() {
	a.herdr.modalOpen = false
	a.herdr.confirmStop = false
	a.syncHerdrPolling()
}

func (a *localTerm) startHerdrDaemon() {
	if a.herdr.loading {
		return
	}
	a.herdr.loading = true
	a.herdr.confirmStop = false
	a.herdr.lastErr = ""
	client := a.herdrClient()
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		status, err := client.EnsureRunning(ctx)
		var list []herdr.TerminalInfo
		if err == nil {
			var res *herdr.ListResult
			res, err = client.List(ctx, false)
			if err == nil {
				list = res.Terminals
			}
		}
		return func() {
			a.herdr.loading = false
			if err != nil {
				a.herdr.lastErr = err.Error()
				return
			}
			a.herdr.connected = true
			if status != nil {
				a.herdr.version = status.Version
			}
			a.updateHerdrTerminals(list)
			a.restoreHerdrWorkspace(list)
			a.herdr.lastErr = ""
		}
	})
}

func (a *localTerm) stopHerdrDaemon() {
	if a.herdr.loading {
		return
	}
	a.herdr.loading = true
	a.herdr.confirmStop = false
	a.herdr.lastErr = ""
	client := a.herdrClient()
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		err := client.StopServer(ctx)
		return func() {
			a.herdr.loading = false
			if err != nil {
				a.herdr.lastErr = err.Error()
				return
			}
			a.herdr.connected = false
			a.herdr.version = ""
			a.herdr.terminals = nil
			a.herdr.statuses = nil
			a.herdr.lastErr = ""
			a.modals.palette.cached = false
		}
	})
}

func (a *localTerm) attachedHerdrMap() map[string]*session {
	attached := make(map[string]*session)
	for _, s := range a.workspace.tabs {
		if s == nil || !s.isTerminal() {
			continue
		}
		for _, leaf := range s.ensureRootPane().leaves() {
			if leaf.herdrAddress != "" {
				attached[leaf.herdrAddress] = s
			}
		}
	}
	return attached
}

func (a *localTerm) herdrCounts() (totalLive, detachedLive, blockedCount int) {
	attached := a.attachedHerdrMap()
	for _, t := range a.herdr.terminals {
		if !t.IsLive() {
			continue
		}
		totalLive++
		if _, ok := attached[t.Address]; !ok {
			detachedLive++
		}
		if t.Status != nil && t.Status.State == "blocked" {
			blockedCount++
		}
	}
	return totalLive, detachedLive, blockedCount
}

func newHerdrTerminalFor(client *herdr.Client, e store.Entry, theme *terminal.Theme, size herdr.InitialSize) (*herdr.AttachConn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cwd := strings.TrimSpace(e.Path)
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	labels := map[string]string{
		"hostern.managed": "1",
	}
	if name := strings.TrimSpace(e.Name); name != "" {
		labels["hostern.name"] = name
	}
	if e.ID != "" {
		labels["hostern.entry"] = e.ID
	}
	display := herdrDisplayFor(theme)
	runOpts := herdr.RunOptions{
		Line:     strings.TrimSpace(e.StartupCommand),
		CWD:      cwd,
		Env:      herdrRunEnv(localProxyEnv(e)),
		Labels:   labels,
		Size:     &size,
		Display:  display,
		NoParent: true,
		NoNotify: true,
	}
	created, err := client.Run(ctx, runOpts)
	if err != nil {
		return nil, err
	}
	conn, err := client.Attach(ctx, herdr.AttachOptions{
		Terminal: created.Address,
		Cols:     size.Cols, Rows: size.Rows,
		History: 10000,
		Display: display,
	})
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (a *localTerm) attachHerdrTerminal(info herdr.TerminalInfo) {
	// If already attached to an open tab/pane, focus it directly.
	for _, s := range a.workspace.tabs {
		if s == nil || !s.isTerminal() {
			continue
		}
		for _, leaf := range s.ensureRootPane().leaves() {
			if leaf.herdrAddress == info.Address {
				s.setActivePane(leaf)
				a.activate(s)
				a.closeHerdrModal()
				return
			}
		}
	}

	name := info.DisplayName()
	if name == "" {
		name = info.Address
	}
	entryID := ""
	if info.Labels != nil {
		entryID = info.Labels["hostern.entry"]
	}
	entry := store.Entry{
		ID:   entryID,
		Kind: store.Local,
		Name: name,
		Path: info.CWD,
	}
	rootLeaf := newLeafPane(entry, nil)
	rootLeaf.herdrAddress, rootLeaf.createdMS = info.Address, info.CreatedMS
	s := &session{
		entryID:     entryID,
		name:        name,
		kind:        store.Local,
		launchEntry: entry,
		rootPane:    rootLeaf,
		activePane:  rootLeaf,
	}
	a.workspace.tabs = append(a.workspace.tabs, s)
	a.activate(s)
	a.closeHerdrModal()

	a.attachHerdrPane(s, rootLeaf, info)
}

func (a *localTerm) attachHerdrPane(s *session, rootLeaf *paneNode, info herdr.TerminalInfo) {
	name, entry := s.name, rootLeaf.launchEntry
	launch := a.terminalLaunch()
	theme := launch.theme
	size := a.estimatedGrid()
	if info.Cols > 0 && info.Rows > 0 {
		size = herdr.InitialSize{Cols: info.Cols, Rows: info.Rows}
	}
	rootLeaf.initialSize = size
	client := a.herdrClient()
	display := herdrDisplayFor(theme)
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, err := client.Attach(ctx, herdr.AttachOptions{
			Terminal: info.Address,
			Cols:     size.Cols, Rows: size.Rows,
			History: 10000,
			Resumed: true,
			Display: display,
		})
		var term *terminal.Terminal
		if err == nil && (conn.Info().CreatedMS != info.CreatedMS || conn.Info().Address != info.Address) {
			_ = conn.Close()
			err = fmt.Errorf("terminal %s changed during attach", info.Address)
		}
		if err == nil {
			term, err = a.newTerminalFromConn(entry, s, rootLeaf, launch, conn)
			if err != nil {
				_ = conn.Close()
			}
		}
		return func() {
			if !slices.Contains(a.workspace.tabs, s) || !s.rootPane.contains(rootLeaf) {
				if term != nil {
					_ = term.Close()
				}
				return
			}
			if err != nil {
				if s.paneCount() > 1 {
					a.closePaneNode(s, rootLeaf)
				} else {
					a.closeTab(s)
				}
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					fmt.Sprintf(a.tr("无法附着 %s：%s", "Could not attach %s: %s"), name, a.formatError(err)))
				return
			}
			rootLeaf.term = term
			if s.activePane == rootLeaf {
				s.term = term
			}
			a.applyTerminalPrefsTo(term, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
			if a.workspace.active == s && !a.hasOpenModal() {
				a.focusActiveTerminal()
			}
			a.refreshHerdrState()
		}
	})
}

func (a *localTerm) killHerdrTerminal(address string, closeAttachedTab bool) {
	if address == "" {
		return
	}
	client := a.herdrClient()
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := client.Kill(ctx, address)
		return func() {
			if err != nil {
				a.herdr.lastErr = err.Error()
				return
			}
			if closeAttachedTab {
				for _, s := range slices.Clone(a.workspace.tabs) {
					if s == nil || !s.isTerminal() {
						continue
					}
					for _, leaf := range s.ensureRootPane().leaves() {
						if leaf.herdrAddress == address {
							a.closePaneNode(s, leaf)
						}
					}
				}
			}
			a.refreshHerdrState()
		}
	})
}

func (a *localTerm) killSessionHerdrProcesses(s *session) {
	if s == nil {
		return
	}
	addrs := s.herdrAddresses()
	a.closeTab(s)
	if len(addrs) == 0 {
		return
	}
	client := a.herdrClient()
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, addr := range addrs {
			_, _ = client.Kill(ctx, addr)
		}
		return func() {
			a.refreshHerdrState()
		}
	})
}

func (a *localTerm) killDetachedHerdrTerminals() {
	attached := a.attachedHerdrMap()
	var targets []string
	for _, t := range a.herdr.terminals {
		if t.IsLive() {
			if _, ok := attached[t.Address]; !ok {
				targets = append(targets, t.Address)
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	client := a.herdrClient()
	a.runTask(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		for _, addr := range targets {
			_, _ = client.Kill(ctx, addr)
		}
		return func() {
			a.refreshHerdrState()
		}
	})
}

func (a *localTerm) shouldShowHerdrBadge() bool {
	if a.settings.prefs.HerdrCore {
		return true
	}
	total, _, _ := a.herdrCounts()
	return total > 0
}

func (a *localTerm) blockedAgentToolbarPill(c *ui.Context) {
	if !a.herdr.connected {
		return
	}
	var targetSession *session
	var targetLeaf *paneNode
	var detachedInfo *herdr.TerminalInfo
	var displayName string

	// 1. Check open tabs other than the currently visible foreground pane.
	for _, s := range a.workspace.tabs {
		if s == nil || !s.isTerminal() {
			continue
		}
		isVisibleProject := a.settings.prefs.ViewMode != viewModeProjects || a.sessionProject(s) == a.workspace.projectID
		for _, leaf := range s.ensureRootPane().leaves() {
			if leaf.herdrAddress == "" {
				continue
			}
			st := a.herdr.statuses[leaf.herdrAddress]
			if st == nil || st.State != "blocked" {
				continue
			}
			if s == a.workspace.active && isVisibleProject && s.activePaneNode() == leaf {
				continue
			}
			targetSession = s
			targetLeaf = leaf
			displayName = s.name
			break
		}
		if targetSession != nil {
			break
		}
	}

	// 2. Otherwise check detached background herdr-core terminals awaiting confirmation.
	if targetSession == nil {
		attached := a.attachedHerdrMap()
		for i := range a.herdr.terminals {
			info := &a.herdr.terminals[i]
			if !info.IsLive() || attached[info.Address] != nil {
				continue
			}
			if info.Status != nil && info.Status.State == "blocked" {
				detachedInfo = info
				displayName = info.DisplayName()
				break
			}
		}
	}

	if targetSession == nil && detachedInfo == nil {
		return
	}

	amber := ui.Hex("#CF873B")
	theme := c.Theme()
	label := fmt.Sprintf(a.tr("⚠ %s 等待确认 →", "⚠ %s awaiting input →"), displayName)
	tip := a.tr("点击立即跳转到等待确认的 Agent 终端", "Click to jump to the Agent terminal awaiting confirmation")
	btn := ui.ButtonBase(c.Key("blocked-agent-pill")).Height(24).PaddingX(8).Radius(5).Shrink(0).Center().
		TabStop(false).Label(label).Tooltip(tip).
		Background(amber.Mix(theme.Background, 0.84)).Border(1, amber).
		OnClick(func() {
			if targetSession != nil {
				if a.settings.prefs.ViewMode == viewModeProjects {
					a.workspace.projectID = a.sessionProject(targetSession)
				}
				if targetLeaf != nil {
					targetSession.setActivePane(targetLeaf)
					if targetSession.zoomedPane != nil && targetSession.zoomedPane != targetLeaf {
						targetSession.zoomedPane = nil
					}
				}
				a.activate(targetSession)
			} else if detachedInfo != nil {
				a.attachHerdrTerminal(*detachedInfo)
			}
		})
	if btn.Hovered() {
		btn.Background(amber.Mix(theme.SurfaceHover, 0.78))
	}
	btn.Children(func() {
		ui.Text(c, label).SingleLine().MaxWidth(200).FontSize(interfaceTextSize(c, 11)).Bold().TextColor(amber)
	})
}

func (a *localTerm) herdrStatusButton(c *ui.Context, compact bool) {
	if !a.shouldShowHerdrBadge() {
		return
	}
	theme := c.Theme()
	total, detached, blocked := a.herdrCounts()

	dotColor := theme.TextMuted
	if blocked > 0 {
		dotColor = ui.Hex("#CF873B")
	} else if total > 0 {
		dotColor = ui.Hex("#579B68")
	} else if a.herdr.connected {
		dotColor = theme.Accent
	}

	var text string
	switch {
	case !a.herdr.connected && total == 0:
		if compact {
			text = "hc"
		} else {
			text = a.tr("后台 未连接", "BG offline")
		}
	case detached > 0:
		if compact {
			text = fmt.Sprintf("%d/%d", detached, total)
		} else {
			text = fmt.Sprintf(a.tr("后台 %d/%d", "BG %d/%d"), detached, total)
		}
	default:
		if compact {
			text = fmt.Sprintf("%d", total)
		} else {
			text = fmt.Sprintf(a.tr("后台 %d", "BG %d"), total)
		}
	}

	tooltip := fmt.Sprintf(
		a.tr("herdr-core：共 %d 个运行中，%d 个在后台，点击管理", "herdr-core: %d running (%d detached), click to manage"),
		total, detached,
	)
	if !a.herdr.connected {
		tooltip = a.tr("herdr-core 未连接，点击查看状态或启动", "herdr-core offline, click to inspect or start")
	}
	if blocked > 0 {
		tooltip += fmt.Sprintf(a.tr("（%d 个等待确认）", " (%d awaiting input)"), blocked)
	}

	btn := ui.ButtonBase(c.Key("herdr-status")).Height(26).PaddingX(8).Gap(6).Radius(5).Shrink(0).
		AlignItems(ui.Center).Label(tooltip).Tooltip(tooltip).Background(ui.Transparent).
		OnClick(a.openHerdrModal)
	if blocked > 0 || detached > 0 {
		btn.Background(theme.Selection)
	}
	if btn.Hovered() {
		btn.Background(theme.SurfaceHover)
	}
	btn.Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor).Role(ui.RoleNone)
		ui.Text(c, text).SingleLine().FontSize(interfaceTextSize(c, 11)).Bold().TextColor(theme.Text)
	})
}

func (a *localTerm) herdrStatusLabel(st *herdr.Status) (string, ui.Color) {
	if st == nil {
		return "", ui.Transparent
	}
	switch st.State {
	case "blocked":
		return a.tr("等待确认", "Blocked"), ui.Hex("#CF873B")
	case "working":
		return a.tr("运行中", "Working"), ui.Hex("#588BD4")
	case "done":
		return a.tr("已完成", "Done"), ui.Hex("#579B68")
	case "error":
		return a.tr("出错", "Error"), ui.Hex("#D35C69")
	case "idle":
		return a.tr("空闲", "Idle"), ui.Hex("#888888")
	default:
		return st.State, ui.Hex("#888888")
	}
}

func (a *localTerm) herdrModalView(c *ui.Context) {
	if !a.herdr.modalOpen {
		return
	}
	theme := c.Theme()
	total, detached, _ := a.herdrCounts()
	if a.herdr.confirmStop && (!a.herdr.connected || total == 0) {
		a.herdr.confirmStop = false
	}
	attachedMap := a.attachedHerdrMap()
	title := a.tr("后台终端 (herdr-core)", "Background Terminals (herdr-core)")

	ui.Modal(c, &a.herdr.modalOpen, func() {
		ui.Column(c).Width(560).MaxHeight(520).Gap(12).Children(func() {
			// Header
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(interfaceTextSize(c, 16)).Bold()
					sub := a.tr("herdr-core 未运行", "herdr-core is not running")
					if a.herdr.connected {
						sub = fmt.Sprintf(
							a.tr("v%s · 共 %d 个运行中，%d 个在后台", "v%s · %d running, %d detached"),
							a.herdr.version, total, detached,
						)
					}
					ui.Text(c, sub).SingleLine().FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
				})
				if detached > 0 {
					ui.Button(c, a.tr("结束全部后台", "Kill Detached")).TextColor(theme.Danger).OnClick(a.killDetachedHerdrTerminals)
				}
				ui.Button(c, a.tr("刷新", "Refresh")).Disabled(a.herdr.loading).OnClick(a.refreshHerdrStateInteractive)
			})

			if a.herdr.lastErr != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(6).Background(theme.Surface).Border(1, theme.Danger).Children(func() {
					ui.Text(c, a.herdr.lastErr).FontSize(interfaceTextSize(c, 12)).TextColor(theme.Danger)
				})
			}

			// Body
			if !a.herdr.connected {
				ui.Column(c).FillWidth().Padding(14).Gap(8).Radius(8).Background(theme.Surface).Border(1, theme.Border).Children(func() {
					if a.herdr.binaryPath != "" {
						ui.Text(c, a.tr("已检测到 hc，但 herdr-core 守护进程未运行。", "Found hc binary, but the herdr-core daemon is not running.")).
							FontSize(interfaceTextSize(c, 13))
						ui.Text(c, a.herdr.binaryPath).FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
						ui.Row(c).Gap(8).Margin(4, 0, 0).Children(func() {
							ui.PrimaryButton(c, a.tr("启动 herdr-core", "Start herdr-core")).Disabled(a.herdr.loading).OnClick(a.startHerdrDaemon)
						})
					} else {
						ui.Text(c, a.tr("未检测到 herdr-core（hc）。安装后即可在关闭页签后继续在后台运行终端与 Agent CLI。", "herdr-core (hc) was not found. Install it to keep terminals and Agent CLIs running in the background after closing tabs.")).
							FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
						ui.Box(c).FillWidth().Padding(8, 10).Radius(6).Background(theme.Background).Border(1, theme.Border).Children(func() {
							ui.Text(c, "curl -fsSL https://releases.herdr.dev/core/install.sh | sh").FontSize(interfaceTextSize(c, 11))
						})
					}
				})
			} else if total == 0 {
				ui.Column(c).FillWidth().Padding(24, 16).Center().Gap(4).Radius(8).Background(theme.Surface).Border(1, theme.Border).Children(func() {
					ui.Text(c, a.tr("当前没有运行中的 herdr-core 终端", "No running herdr-core terminals")).TextColor(theme.TextMuted)
					if !a.settings.prefs.HerdrCore {
						ui.Text(c, a.tr("可在「设置 → 外观 → 终端行为」中开启 herdr-core 持久化终端。", "Enable persistent terminals in Settings → Appearance → Terminal behavior.")).
							FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
					}
				})
			} else {
				ui.Scroll(c).FillWidth().MaxHeight(340).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, info := range a.herdr.terminals {
							if !info.IsLive() {
								continue
							}
							item := info
							attachedSess := attachedMap[item.Address]
							isAttached := attachedSess != nil
							rowKey := c.Key(item.Address)

							ui.Row(rowKey).FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center).
								Radius(7).Background(theme.Surface).Border(1, theme.Border).Children(func() {
								ui.Column(rowKey).Grow(1).MinWidth(0).Gap(3).Children(func() {
									ui.Row(rowKey).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
										ui.Text(rowKey, item.DisplayName()).SingleLine().Bold().FontSize(interfaceTextSize(c, 13))
										ui.Text(rowKey, item.Address).SingleLine().FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
										if isAttached {
											ui.Box(rowKey).Padding(1, 6).Radius(4).Background(theme.Selection).Children(func() {
												ui.Text(rowKey, a.tr("已附着", "Attached")).FontSize(interfaceTextSize(c, 10)).TextColor(theme.Accent)
											})
										} else {
											ui.Box(rowKey).Padding(1, 6).Radius(4).Background(theme.Background).Border(1, theme.Border).Children(func() {
												ui.Text(rowKey, a.tr("后台运行", "Detached")).FontSize(interfaceTextSize(c, 10)).TextColor(theme.TextMuted)
											})
										}
										if stLabel, stColor := a.herdrStatusLabel(item.Status); stLabel != "" {
											ui.Box(rowKey).Padding(1, 6).Radius(4).Background(stColor.Mix(theme.Background, 0.82)).Children(func() {
												ui.Text(rowKey, stLabel).FontSize(interfaceTextSize(c, 10)).Bold().TextColor(stColor)
											})
										}
									})
									detail := shortHerdrPath(item.CWD)
									if item.Foreground != nil && item.Foreground.Name != "" {
										detail = item.Foreground.Name + " · " + detail
									}
									if item.Status != nil && strings.TrimSpace(item.Status.Msg) != "" {
										detail = strings.TrimSpace(item.Status.Msg) + " · " + detail
									}
									ui.Text(rowKey, detail).SingleLine().FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
								})
								if isAttached {
									ui.Button(rowKey, a.tr("切换", "Focus")).OnClick(func() { a.attachHerdrTerminal(item) })
								} else {
									ui.PrimaryButton(rowKey, a.tr("附着", "Attach")).OnClick(func() { a.attachHerdrTerminal(item) })
								}
								ui.Button(rowKey, a.tr("结束", "Kill")).TextColor(theme.Danger).OnClick(func() {
									a.killHerdrTerminal(item.Address, true)
								})
							})
						}
					})
				})
			}

			// Footer
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				if a.herdr.connected {
					if a.herdr.confirmStop {
						ui.Text(c, fmt.Sprintf(a.tr("将终止全部 %d 个运行中的终端？", "Terminate all %d running terminals?"), total)).
							FontSize(interfaceTextSize(c, 12)).TextColor(theme.Danger).Grow(1).MinWidth(0)
						ui.Button(c, a.tr("取消", "Cancel")).Disabled(a.herdr.loading).OnClick(func() {
							a.herdr.confirmStop = false
						})
						ui.Button(c, a.tr("确认停止", "Confirm Stop")).TextColor(theme.Danger).Disabled(a.herdr.loading).OnClick(a.stopHerdrDaemon)
					} else {
						ui.Button(c, a.tr("停止 herdr-core", "Stop herdr-core")).TextColor(theme.Danger).Disabled(a.herdr.loading).OnClick(func() {
							if total > 0 {
								a.herdr.confirmStop = true
							} else {
								a.stopHerdrDaemon()
							}
						})
						ui.Spacer(c)
						ui.Button(c, a.tr("关闭", "Close")).OnClick(a.closeHerdrModal)
					}
				} else {
					ui.Spacer(c)
					ui.Button(c, a.tr("关闭", "Close")).OnClick(a.closeHerdrModal)
				}
			})
		})
	}).Label(title)
}

func shortHerdrPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}
