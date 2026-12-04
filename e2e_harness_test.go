//go:build e2e

package main

import (
	"context"
	"encoding/json"
	"image/color"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

const (
	uiFrameTimeout = 200 * time.Millisecond
	asyncTimeout   = 1500 * time.Millisecond
)

var (
	realEnvOnce      sync.Once
	realUserCacheDir string
	realRepoRoot     string
)

func captureRealEnv() {
	realEnvOnce.Do(func() {
		realUserCacheDir, _ = os.UserCacheDir()
		realRepoRoot, _ = os.Getwd()
	})
}

func init() {
	captureRealEnv()
}

// findGhosttyVT locates libghostty-vt.dylib using the real pre-override user cache
// directory, MYGO_GHOSTTY_VT, or a built Hostern.app bundle under dist/.
func findGhosttyVT() string {
	captureRealEnv()
	if p := strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT")); p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}

	if realUserCacheDir != "" {
		if sha := platformGhosttySHA(); sha != "" {
			candidate := filepath.Join(realUserCacheDir, "mygo", "natives", sha, "libghostty-vt.dylib")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
		if matches, err := filepath.Glob(filepath.Join(realUserCacheDir, "mygo", "natives", "*", "libghostty-vt.dylib")); err == nil {
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil && !info.IsDir() {
					return m
				}
			}
		}
	}

	if realRepoRoot != "" {
		if matches, err := filepath.Glob(filepath.Join(realRepoRoot, "dist", "darwin-*", "Hostern.app", "Contents", "Resources", "libghostty-vt.dylib")); err == nil {
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil && !info.IsDir() {
					return m
				}
			}
		}
	}
	return ""
}

func platformGhosttySHA() string {
	if realRepoRoot != "" {
		data, err := os.ReadFile(filepath.Join(realRepoRoot, "internal", "terminal", "mygo-plugin.json"))
		if err == nil {
			var manifest struct {
				Libraries []struct {
					Name  string `json:"name"`
					Files map[string]struct {
						SHA256 string `json:"sha256"`
					} `json:"files"`
				} `json:"libraries"`
			}
			if json.Unmarshal(data, &manifest) == nil {
				target := runtime.GOOS + "-" + runtime.GOARCH
				for _, lib := range manifest.Libraries {
					if lib.Name == "libghostty-vt" {
						if f, ok := lib.Files[target]; ok && f.SHA256 != "" {
							return f.SHA256
						}
					}
				}
			}
		}
	}
	switch runtime.GOOS + "-" + runtime.GOARCH {
	case "darwin-amd64":
		return "421e98d2683b39555209c59395655b4a217da0382e7669c92f6dff3949832664"
	case "darwin-arm64":
		return "6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41"
	default:
		return ""
	}
}

func requireGhosttyVT(t *testing.T) string {
	t.Helper()
	p := findGhosttyVT()
	if p == "" {
		t.Skip("libghostty-vt.dylib not found in MYGO_GHOSTTY_VT, user cache, or dist/")
	}
	t.Setenv("MYGO_GHOSTTY_VT", p)
	return p
}

func requirePTY(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX PTY")
	}
	requireGhosttyVT(t)
	f, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("PTY unavailable: %v", err)
	}
	_ = f.Close()
}

// --- Opaque-box disk JSON DTOs ---

type e2eEntry struct {
	ID                  string   `json:"id"`
	Parent              string   `json:"parent,omitempty"`
	Kind                string   `json:"kind"`
	Name                string   `json:"name"`
	Host                string   `json:"host,omitempty"`
	User                string   `json:"user,omitempty"`
	Port                string   `json:"port,omitempty"`
	IdentityFile        string   `json:"identityFile,omitempty"`
	Path                string   `json:"path,omitempty"`
	StartupCommand      string   `json:"startupCommand,omitempty"`
	InProjects          bool     `json:"inProjects,omitempty"`
	HiddenInProjects    bool     `json:"hiddenInProjects,omitempty"`
	ProjectTitle        string   `json:"projectTitle,omitempty"`
	ProjectIcon         string   `json:"projectIcon,omitempty"`
	ProjectImage        string   `json:"projectImage,omitempty"`
	ProxyJump           string   `json:"proxyJump,omitempty"`
	ServerAliveInterval int      `json:"serverAliveInterval,omitempty"`
	LocalForwards       []string `json:"localForwards,omitempty"`
	RemoteForwards      []string `json:"remoteForwards,omitempty"`
	DynamicForwards     []string `json:"dynamicForwards,omitempty"`
	ExtraSSHArgs        string   `json:"extraSSHArgs,omitempty"`
}

type e2eQuickCommand struct {
	Name        string `json:"name"`
	Command     string `json:"command"`
	AutoExecute bool   `json:"autoExecute,omitempty"`
	HostID      string `json:"hostId,omitempty"`
}

type e2eSFTPFavorite struct {
	Path string `json:"path"`
	File bool   `json:"file,omitempty"`
}

type e2eAgentConfig struct {
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    string   `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"`
	Enabled bool     `json:"enabled,omitempty"`
	Builtin bool     `json:"builtin,omitempty"`
}

type e2eSettings struct {
	Appearance          string            `json:"appearance,omitempty"`
	ThemeStyle          string            `json:"themeStyle,omitempty"`
	TerminalTheme       string            `json:"terminalTheme,omitempty"`
	UIFont              string            `json:"interfaceFont,omitempty"`
	UIFontSize          string            `json:"interfaceFontSize,omitempty"`
	UIBold              bool              `json:"interfaceFontBold,omitempty"`
	TerminalBold        bool              `json:"terminalFontBold,omitempty"`
	Language            string            `json:"language,omitempty"`
	Font                string            `json:"terminalFont,omitempty"`
	Size                string            `json:"terminalFontSize,omitempty"`
	LineHeight          float32           `json:"lineHeight,omitempty"`
	Ligatures           bool              `json:"ligatures,omitempty"`
	OptionAsAlt         bool              `json:"optionAsAlt,omitempty"`
	CursorStyle         string            `json:"cursorStyle,omitempty"`
	CursorBlink         bool              `json:"cursorBlink,omitempty"`
	Scrollback          int               `json:"scrollback,omitempty"`
	SkipStartupTerminal bool              `json:"skipStartupTerminal,omitempty"`
	Shortcuts           [4]string         `json:"shortcuts,omitzero"`
	AgentArguments      [2]string         `json:"agentArguments,omitzero"`
	AgentPaths          map[string]string `json:"agentPaths,omitempty"`
	Agents              []e2eAgentConfig  `json:"agents,omitempty"`
	QuickCommands       []e2eQuickCommand `json:"quickCommands,omitempty"`
}

type e2eState struct {
	SelectedConnection string                       `json:"selectedConnection,omitempty"`
	SFTPFavorites      map[string][]e2eSFTPFavorite `json:"sftpFavorites,omitempty"`
	RecentConnections  []string                     `json:"recentConnections,omitempty"`
	SidebarWidth       float32                      `json:"sidebarWidth,omitempty"`
	SidebarHidden      bool                         `json:"sidebarHidden,omitempty"`
	ProjectView        bool                         `json:"projectView,omitempty"`
	ProjectID          string                       `json:"projectId,omitempty"`
}

// --- Options & App Harness ---

type e2eEnvPair struct {
	key, val string
}

type e2eRawFile struct {
	name, content string
}

type e2eConfig struct {
	width               int
	height              int
	hasDark             bool
	dark                bool
	scale               float32
	openOnStart         bool
	skipStartupTerminal bool
	syncTasks           bool
	ghosttyVT           bool
	envs                []e2eEnvPair
	hasConnectionsSeed  bool
	connectionsSeed     []e2eEntry
	hasSettingsSeed     bool
	settingsSeed        e2eSettings
	hasStateSeed        bool
	stateSeed           e2eState
	rawSeeds            []e2eRawFile
}

type e2eOption func(*e2eConfig)

func defaultE2EConfig() e2eConfig {
	return e2eConfig{
		width:  1080,
		height: 680,
	}
}

func withSize(w, h int) e2eOption {
	return func(c *e2eConfig) {
		c.width, c.height = w, h
	}
}

func withDark(dark bool) e2eOption {
	return func(c *e2eConfig) {
		c.hasDark = true
		c.dark = dark
	}
}

func withScale(scale float32) e2eOption {
	return func(c *e2eConfig) {
		c.scale = scale
	}
}

func withOpenOnStart(open bool) e2eOption {
	return func(c *e2eConfig) {
		c.openOnStart = open
	}
}

func withSkipStartupTerminal() e2eOption {
	return func(c *e2eConfig) {
		c.skipStartupTerminal = true
	}
}

func withSyncTasks() e2eOption {
	return func(c *e2eConfig) {
		c.syncTasks = true
	}
}

func withEnv(key, val string) e2eOption {
	return func(c *e2eConfig) {
		c.envs = append(c.envs, e2eEnvPair{key: key, val: val})
	}
}

func withGhosttyVT() e2eOption {
	return func(c *e2eConfig) {
		c.ghosttyVT = true
	}
}

func withConnectionsSeed(entries ...e2eEntry) e2eOption {
	return func(c *e2eConfig) {
		c.hasConnectionsSeed = true
		c.connectionsSeed = slices.Clone(entries)
	}
}

func withSettingsSeed(s e2eSettings) e2eOption {
	return func(c *e2eConfig) {
		c.hasSettingsSeed = true
		c.settingsSeed = s
	}
}

func withStateSeed(st e2eState) e2eOption {
	return func(c *e2eConfig) {
		c.hasStateSeed = true
		c.stateSeed = st
	}
}

func withRawSeedFile(name, content string) e2eOption {
	return func(c *e2eConfig) {
		c.rawSeeds = append(c.rawSeeds, e2eRawFile{name: name, content: content})
	}
}

type e2eApp struct {
	t               *testing.T
	app             *localTerm
	view            *ui.Tester
	rootDir         string
	homeDir         string
	xdgConfigDir    string
	dataDir         string
	tmpDir          string
	connectionsPath string
	settingsPath    string
	statePath       string
	updates         chan func()
	pipeConns       []*e2ePipeConn
	sftpConns       []*e2eSFTP
	closed          bool
}

func newE2EApp(t *testing.T, opts ...e2eOption) *e2eApp {
	t.Helper()
	captureRealEnv()

	cfg := defaultE2EConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	rootDir := t.TempDir()
	e := &e2eApp{
		t:               t,
		rootDir:         rootDir,
		homeDir:         filepath.Join(rootDir, "home"),
		xdgConfigDir:    filepath.Join(rootDir, "xdg-config"),
		dataDir:         filepath.Join(rootDir, "data"),
		tmpDir:          filepath.Join(rootDir, "tmp"),
		connectionsPath: filepath.Join(rootDir, "data", "connections.json"),
		settingsPath:    filepath.Join(rootDir, "data", "settings.json"),
		statePath:       filepath.Join(rootDir, "data", "state.json"),
	}
	for _, dir := range []string{e.homeDir, e.xdgConfigDir, e.dataDir, e.tmpDir, filepath.Join(rootDir, "Applications")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	return e.boot(cfg)
}

func (e *e2eApp) boot(cfg e2eConfig) *e2eApp {
	e.t.Helper()

	if cfg.ghosttyVT {
		requireGhosttyVT(e.t)
	}

	e.t.Setenv("HOME", e.homeDir)
	e.t.Setenv("XDG_CONFIG_HOME", e.xdgConfigDir)
	e.t.Setenv("TMPDIR", e.tmpDir)
	e.t.Setenv("HOSTERN_INSTALL_DIR", filepath.Join(e.rootDir, "Applications"))
	e.t.Setenv("SHELL", "/bin/sh")
	e.t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	for _, pair := range cfg.envs {
		e.t.Setenv(pair.key, pair.val)
	}

	if cfg.hasConnectionsSeed {
		seedConnectionsJSON(e.t, e.connectionsPath, cfg.connectionsSeed...)
	}
	if cfg.hasSettingsSeed {
		seed := cfg.settingsSeed
		if cfg.skipStartupTerminal {
			seed.SkipStartupTerminal = true
		}
		seedSettingsJSON(e.t, e.settingsPath, seed)
	}
	if cfg.hasStateSeed {
		seedStateJSON(e.t, e.statePath, cfg.stateSeed)
	}
	for _, raw := range cfg.rawSeeds {
		target := filepath.Join(e.dataDir, raw.name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			e.t.Fatalf("mkdir raw seed parent %s: %v", target, err)
		}
		if err := os.WriteFile(target, []byte(raw.content), 0o600); err != nil {
			e.t.Fatalf("write raw seed %s: %v", target, err)
		}
	}

	e.updates = make(chan func(), 256)
	var updateFn func(func())
	if !cfg.syncTasks {
		updates := e.updates
		updateFn = func(fn func()) {
			if fn == nil {
				return
			}
			updates <- fn
		}
	}

	app := constructE2ELocalTerm(e.dataDir, updateFn, cfg.openOnStart)
	if cfg.skipStartupTerminal {
		app.settings.prefs.SkipStartupTerminal = true
	}
	e.app = app
	e.closed = false
	e.view = ui.NewTester(app.view, cfg.width, cfg.height)
	if cfg.hasDark {
		e.view.SetDark(cfg.dark)
	}
	if cfg.scale > 0 {
		e.view.SetScale(cfg.scale)
	}
	if e.drainUpdates() > 0 {
		e.view.Frame()
	}

	e.t.Cleanup(e.cleanup)
	return e
}

// constructE2ELocalTerm is the sole adapter constructing localTerm for the E2E suite.
func constructE2ELocalTerm(dataDir string, updateFn func(func()), openOnStart bool) *localTerm {
	app := &localTerm{
		tree: treeState{
			storePath: filepath.Join(dataDir, "connections.json"),
			expanded:  make(map[string]*bool),
		},
		workspace: workspaceState{
			sidebar:     270,
			openOnStart: openOnStart,
		},
		settings: settingsState{
			path:      filepath.Join(dataDir, "settings.json"),
			statePath: filepath.Join(dataDir, "state.json"),
		},
		probes: probeCache{
			useExtendedAgentPATH: true,
		},
		update: updateFn,
	}

	var err error
	app.tree.tree, err = store.LoadTree(app.tree.storePath)
	app.tree.storeError = err

	prefs, settingsErr := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	app.settings.prefs = prefs
	if settingsErr != nil {
		app.settings.err = settingsErr.Error()
	}

	appState, migrated, stateErr := store.LoadAppState(app.settings.statePath, app.settings.path)
	if stateErr == nil {
		app.settings.state = appState
		if migrated {
			_ = store.SaveAppState(app.settings.statePath, appState)
		}
	}

	app.initSavers()
	if app.settings.state.SidebarWidth > 0 {
		app.workspace.sidebar = app.settings.state.SidebarWidth
	}
	app.workspace.sidebarHidden = app.settings.state.SidebarHidden
	app.workspace.projectView = app.settings.state.ProjectView
	app.workspace.projectID = app.settings.state.ProjectID
	app.restoreConnectionSelection()

	return app
}

func (e *e2eApp) cleanup() {
	if e.closed {
		return
	}
	e.closed = true

	for i := len(e.sftpConns) - 1; i >= 0; i-- {
		e.sftpConns[i].Close()
	}
	e.sftpConns = nil

	for i := len(e.pipeConns) - 1; i >= 0; i-- {
		_ = e.pipeConns[i].Close()
	}
	e.pipeConns = nil

	if e.app != nil {
		e.app.closeSessions()
	}
	e.drainUpdates()
}

func (e *e2eApp) Tester() *ui.Tester   { return e.view }
func (e *e2eApp) DataDir() string      { return e.dataDir }
func (e *e2eApp) HomeDir() string      { return e.homeDir }
func (e *e2eApp) XDGConfigDir() string { return e.xdgConfigDir }
func (e *e2eApp) TmpDir() string       { return e.tmpDir }
func (e *e2eApp) ConnectionsPath() string {
	return e.connectionsPath
}
func (e *e2eApp) SettingsPath() string { return e.settingsPath }
func (e *e2eApp) StatePath() string    { return e.statePath }

func (e *e2eApp) postUpdate(fn func()) {
	if fn == nil || e.updates == nil {
		return
	}
	select {
	case e.updates <- fn:
	default:
		// If channel is full during teardown, ignore silently.
	}
}

func (e *e2eApp) drainUpdates() int {
	n := 0
	for e.updates != nil {
		select {
		case fn := <-e.updates:
			if fn != nil {
				fn()
			}
			n++
		default:
			return n
		}
	}
	return n
}

func (e *e2eApp) Flush() {
	e.t.Helper()
	for range 16 {
		if e.drainUpdates() == 0 {
			break
		}
		if e.view != nil {
			e.view.Frame()
		}
	}
	if e.app != nil {
		if err := e.app.flushPersistence(); err != nil {
			e.t.Fatalf("flush persistence: %v", err)
		}
	}
	if e.view != nil {
		e.view.Frame()
	}
	e.drainUpdates()
}

func (e *e2eApp) Restart(opts ...e2eOption) *e2eApp {
	e.t.Helper()
	e.Flush()
	e.cleanup()

	cfg := defaultE2EConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	next := &e2eApp{
		t:               e.t,
		rootDir:         e.rootDir,
		homeDir:         e.homeDir,
		xdgConfigDir:    e.xdgConfigDir,
		dataDir:         e.dataDir,
		tmpDir:          e.tmpDir,
		connectionsPath: e.connectionsPath,
		settingsPath:    e.settingsPath,
		statePath:       e.statePath,
	}
	return next.boot(cfg)
}

// --- Pipe-Backed Terminal ---

type e2ePipeWrapper struct {
	net.Conn
	owner *e2ePipeConn
}

func (w *e2ePipeWrapper) Resize(cols, rows int) error {
	w.owner.mu.Lock()
	w.owner.cols = cols
	w.owner.rows = rows
	w.owner.mu.Unlock()
	return nil
}

type e2ePipeConn struct {
	termSide   net.Conn
	testSide   net.Conn
	connWrap   *e2ePipeWrapper
	mu         sync.Mutex
	sent       []byte
	cols       int
	rows       int
	closed     bool
	sentNotify chan struct{}
	closeOnce  sync.Once
}

func newE2EPipeConn() *e2ePipeConn {
	termSide, testSide := net.Pipe()
	p := &e2ePipeConn{
		termSide:   termSide,
		testSide:   testSide,
		sentNotify: make(chan struct{}, 1),
	}
	p.connWrap = &e2ePipeWrapper{Conn: termSide, owner: p}
	go p.drainLoop()
	return p
}

func (p *e2ePipeConn) drainLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := p.testSide.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.sent = append(p.sent, buf[:n]...)
			p.mu.Unlock()
			select {
			case p.sentNotify <- struct{}{}:
			default:
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *e2ePipeConn) Feed(data []byte) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed || len(data) == 0 {
		return
	}
	_ = p.testSide.SetWriteDeadline(time.Now().Add(asyncTimeout))
	_, _ = p.testSide.Write(data)
	_ = p.testSide.SetWriteDeadline(time.Time{})
}

func (p *e2ePipeConn) ReadSent(timeout time.Duration) string {
	take := func() (string, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if len(p.sent) == 0 {
			return "", false
		}
		out := string(p.sent)
		p.sent = nil
		return out, true
	}

	if s, ok := take(); ok {
		time.Sleep(10 * time.Millisecond)
		if more, ok := take(); ok {
			s += more
		}
		return s
	}
	if timeout <= 0 {
		return ""
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-p.sentNotify:
			if s, ok := take(); ok {
				time.Sleep(10 * time.Millisecond)
				if more, ok := take(); ok {
					s += more
				}
				return s
			}
		case <-timer.C:
			s, _ := take()
			return s
		}
	}
}

func (p *e2ePipeConn) LastResize() (cols, rows int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows
}

func (p *e2ePipeConn) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		_ = p.testSide.Close()
		_ = p.termSide.Close()
	})
	return nil
}

func (e *e2eApp) OpenPipeTerminal(name, kind, entryID, dir string) *e2ePipeConn {
	e.t.Helper()
	requireGhosttyVT(e.t)

	if name == "" {
		if entryID != "" {
			if found := e.app.tree.byID(entryID); found.Name != "" {
				name = found.Name
			}
		}
		if name == "" {
			name = "Terminal"
		}
	}
	entryKind := store.Local
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case string(store.Host), "host":
		entryKind = store.Host
	}

	pipe := newE2EPipeConn()
	font := terminalFontFor(e.app.settings.prefs)
	theme := e.app.workspace.consoleTheme
	if theme == nil {
		theme = &paletteFor(mygo.ThemeSource(e.app.settings.prefs.Appearance), false, e.app.settings.prefs.ThemeStyle).console
	}
	tab := &session{entryID: entryID, name: name, kind: entryKind}
	options := terminal.Options{
		Conn:  pipe.connWrap,
		Theme: theme,
		Font:  font,
		Dir:   dir,
	}
	var term *terminal.Terminal
	if entry := e.app.tree.byID(entryID); entryKind == store.Host && entry.Kind == store.Host {
		tab.launchEntry = entry
		pane := tab.activePaneNode()
		options.OnPaste = func(text string) bool {
			return e.app.previewSSHPaste(tab, pane, term, entry, text)
		}
	}
	term, err := terminal.New(options)
	if err != nil {
		_ = pipe.Close()
		e.t.Fatalf("OpenPipeTerminal(%q): %v", name, err)
	}

	tab.term = term
	e.app.workspace.tabs = append(e.app.workspace.tabs, tab)
	e.app.activate(tab)
	e.pipeConns = append(e.pipeConns, pipe)
	e.view.Frame()
	if e.drainUpdates() > 0 {
		e.view.Frame()
	}

	// Wait briefly for initial Resize callback from terminal.View.
	deadline := time.Now().Add(uiFrameTimeout)
	for time.Now().Before(deadline) {
		if cols, rows := pipe.LastResize(); cols > 0 && rows > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
		e.view.Frame()
	}
	return pipe
}

// --- In-Memory & Throttled SFTP ---

type throttledNetConn struct {
	net.Conn
	chunkDelay time.Duration

	mu       sync.Mutex
	armed    bool
	paused   bool
	dropped  bool
	resumeCh chan struct{}
}

func newThrottledNetConn(c net.Conn, chunkDelay time.Duration) *throttledNetConn {
	return &throttledNetConn{
		Conn:       c,
		chunkDelay: chunkDelay,
	}
}

func (c *throttledNetConn) arm() {
	c.mu.Lock()
	c.armed = true
	c.mu.Unlock()
}

func (c *throttledNetConn) pause() {
	c.mu.Lock()
	if !c.paused && !c.dropped {
		c.paused = true
		c.resumeCh = make(chan struct{})
	}
	c.mu.Unlock()
}

func (c *throttledNetConn) resume() {
	c.mu.Lock()
	if c.paused {
		c.paused = false
		if c.resumeCh != nil {
			close(c.resumeCh)
			c.resumeCh = nil
		}
	}
	c.mu.Unlock()
}

func (c *throttledNetConn) drop() {
	c.mu.Lock()
	c.dropped = true
	c.paused = false
	if c.resumeCh != nil {
		close(c.resumeCh)
		c.resumeCh = nil
	}
	c.mu.Unlock()
	_ = c.Conn.Close()
}

func (c *throttledNetConn) waitGate() error {
	for {
		c.mu.Lock()
		if c.dropped {
			c.mu.Unlock()
			return io.ErrClosedPipe
		}
		armed := c.armed
		paused := c.paused
		ch := c.resumeCh
		delay := c.chunkDelay
		c.mu.Unlock()

		if armed && paused && ch != nil {
			<-ch
			continue
		}
		if armed && delay > 0 {
			time.Sleep(delay)
		}
		return nil
	}
}

func (c *throttledNetConn) Read(p []byte) (int, error) {
	if err := c.waitGate(); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *throttledNetConn) Write(p []byte) (int, error) {
	if err := c.waitGate(); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

type e2eSFTP struct {
	app       *e2eApp
	localDir  string
	remoteDir string
	session   *session
	files     *fileSession
	client    *sftp.Client
	tConn     *throttledNetConn
	peer      net.Conn
	server    *sftp.Server
	closeOnce sync.Once
}

func (s *e2eSFTP) LocalDir() string  { return s.localDir }
func (s *e2eSFTP) RemoteDir() string { return s.remoteDir }

func (s *e2eSFTP) Pause() {
	if s.tConn != nil {
		s.tConn.pause()
	}
}

func (s *e2eSFTP) Resume() {
	if s.tConn != nil {
		s.tConn.resume()
	}
}

func (s *e2eSFTP) Drop() {
	if s.tConn != nil {
		s.tConn.drop()
	}
	if s.peer != nil {
		_ = s.peer.Close()
	}
	if s.server != nil {
		_ = s.server.Close()
	}
	if s.client != nil {
		_ = s.client.Close()
	}
	s.app.postUpdate(func() {
		if s.files != nil && s.files.ctx.Err() == nil {
			s.files.client = nil
			s.files.connectErr = &sftpfs.Error{Code: sftpfs.ErrSFTPDisconnected}
		}
	})
}

func (s *e2eSFTP) Close() {
	s.closeOnce.Do(func() {
		if s.tConn != nil {
			s.tConn.resume()
		}
		if s.files != nil && s.files.cancel != nil {
			s.files.cancel()
		}
		if s.client != nil {
			_ = s.client.Close()
		}
		if s.tConn != nil {
			_ = s.tConn.Conn.Close()
		}
		if s.peer != nil {
			_ = s.peer.Close()
		}
		if s.server != nil {
			_ = s.server.Close()
		}
	})
}

func (e *e2eApp) OpenSFTP(title, entryID, localDir, remoteDir string) *e2eSFTP {
	e.t.Helper()
	return e.OpenThrottledSFTP(title, entryID, localDir, remoteDir, 0)
}

func (e *e2eApp) OpenThrottledSFTP(title, entryID, localDir, remoteDir string, chunkDelay time.Duration) *e2eSFTP {
	e.t.Helper()
	if localDir == "" {
		localDir = e.t.TempDir()
	}
	if remoteDir == "" {
		remoteDir = e.t.TempDir()
	}
	if title == "" {
		title = "SFTP · Test"
	}

	conn, peer := net.Pipe()
	tConn := newThrottledNetConn(conn, chunkDelay)
	server, err := sftp.NewServer(peer, sftp.WithServerWorkingDirectory(remoteDir))
	if err != nil {
		_ = conn.Close()
		_ = peer.Close()
		e.t.Fatalf("sftp.NewServer: %v", err)
	}
	go func() { _ = server.Serve() }()

	client, err := sftp.NewClientPipe(tConn, tConn)
	if err != nil {
		_ = conn.Close()
		_ = peer.Close()
		_ = server.Close()
		e.t.Fatalf("sftp.NewClientPipe: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	f := &fileSession{
		ctx:    ctx,
		cancel: cancel,
		client: client,
	}

	localLoc := sftpfs.Location{Dir: localDir}
	ldir, litems, err := localLoc.ReadDir(".")
	if err != nil {
		cancel()
		_ = client.Close()
		_ = conn.Close()
		_ = peer.Close()
		_ = server.Close()
		e.t.Fatalf("ReadDir local %s: %v", localDir, err)
	}
	f.local.show(ldir, litems)

	remoteLoc := sftpfs.Location{Dir: remoteDir, Client: client}
	rdir, ritems, err := remoteLoc.ReadDir(".")
	if err != nil {
		cancel()
		_ = client.Close()
		_ = conn.Close()
		_ = peer.Close()
		_ = server.Close()
		e.t.Fatalf("ReadDir remote %s: %v", remoteDir, err)
	}
	f.remote.show(rdir, ritems)

	tConn.arm()

	tab := &session{
		entryID: entryID,
		name:    title,
		kind:    store.Host,
		files:   f,
	}
	e.app.workspace.tabs = append(e.app.workspace.tabs, tab)
	e.app.activate(tab)

	handle := &e2eSFTP{
		app:       e,
		localDir:  ldir,
		remoteDir: rdir,
		session:   tab,
		files:     f,
		client:    client,
		tConn:     tConn,
		peer:      peer,
		server:    server,
	}
	e.sftpConns = append(e.sftpConns, handle)

	go func() {
		_ = client.Wait()
		e.postUpdate(func() {
			if f.ctx.Err() == nil {
				f.client = nil
				f.connectErr = &sftpfs.Error{Code: sftpfs.ErrSFTPDisconnected}
			}
		})
	}()

	e.view.Frame()
	if e.drainUpdates() > 0 {
		e.view.Frame()
	}
	return handle
}

// --- Fast-Fail Wait & UI Precondition Helpers ---

func (e *e2eApp) waitFor(timeout time.Duration, desc string, cond func() bool) {
	e.t.Helper()
	e.drainUpdates()
	if cond() {
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			e.t.Fatalf("fast-fail timeout (%s) waiting for %s; visible texts: %v", timeout, desc, e.view.Texts())
		}
		time.Sleep(10 * time.Millisecond)
		e.drainUpdates()
		e.view.Frame()
		e.drainUpdates()
		if cond() {
			return
		}
	}
}

func (e *e2eApp) waitForUI(desc string, cond func() bool) {
	e.t.Helper()
	e.waitFor(uiFrameTimeout, desc, cond)
}

func (e *e2eApp) waitForAsync(desc string, cond func() bool) {
	e.t.Helper()
	e.waitFor(asyncTimeout, desc, cond)
}

func (e *e2eApp) requireFind(label string) ui.Rect {
	e.t.Helper()
	r, ok := e.view.Find(label)
	if !ok {
		e.t.Fatalf("missing element %q; visible texts: %v", label, e.view.Texts())
	}
	return r
}

func (e *e2eApp) requireText(text string) {
	e.t.Helper()
	if !e.view.HasText(text) {
		e.t.Fatalf("expected text %q; visible texts: %v", text, e.view.Texts())
	}
}

func (e *e2eApp) requireNoText(text string) {
	e.t.Helper()
	if e.view.HasText(text) {
		e.t.Fatalf("unexpected text %q; visible texts: %v", text, e.view.Texts())
	}
}

func (e *e2eApp) click(label string) {
	e.t.Helper()
	if err := e.view.Click(label); err != nil {
		e.t.Fatalf("click %q: %v; visible texts: %v", label, err, e.view.Texts())
	}
	if e.drainUpdates() > 0 {
		e.view.Frame()
	}
}

func (e *e2eApp) rightClick(label string) {
	e.t.Helper()
	if err := e.view.RightClick(label); err != nil {
		e.t.Fatalf("right-click %q: %v; visible texts: %v", label, err, e.view.Texts())
	}
}

func (e *e2eApp) chooseMenu(target string, menuPath ...string) {
	e.t.Helper()
	e.rightClick(target)
	if err := e.view.ChooseMenuItem(menuPath...); err != nil {
		e.t.Fatalf("choose menu %v on %q: %v; menu: %v", menuPath, target, err, e.view.Menu())
	}
	if e.drainUpdates() > 0 {
		e.view.Frame()
	}
}

// --- Visual & Localization Helpers ---

func (e *e2eApp) countColor(want ui.Color) int {
	e.t.Helper()
	img := e.view.Image()
	b := img.Bounds()
	return countColorInImageBounds(img, b.Min.X, b.Min.Y, b.Max.X, b.Max.Y, want)
}

func (e *e2eApp) countColorInRect(r ui.Rect, want ui.Color) int {
	e.t.Helper()
	img := e.view.Image()
	b := img.Bounds()
	minX := max(b.Min.X, int(r.X))
	minY := max(b.Min.Y, int(r.Y))
	maxX := min(b.Max.X, int(r.X+r.W+0.999))
	maxY := min(b.Max.Y, int(r.Y+r.H+0.999))
	if minX >= maxX || minY >= maxY {
		return 0
	}
	return countColorInImageBounds(img, minX, minY, maxX, maxY, want)
}

func countColorInImageBounds(img interface{ RGBAAt(x, y int) color.RGBA }, minX, minY, maxX, maxY int, want ui.Color) int {
	target := color.RGBA{R: want.R, G: want.G, B: want.B, A: want.A}
	count := 0
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			if img.RGBAAt(x, y) == target {
				count++
			}
		}
	}
	return count
}

func containsCJK(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.Is(unicode.Han, r)
	})
}

// --- Disk JSON Seed & Read Helpers ---

func writeE2EJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readE2EJSONFile(t *testing.T, path string, dst any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
}

func seedConnectionsJSON(t *testing.T, path string, entries ...e2eEntry) {
	t.Helper()
	if entries == nil {
		entries = []e2eEntry{}
	}
	writeE2EJSONFile(t, path, entries)
}

func readConnectionsJSON(t *testing.T, path string) []e2eEntry {
	t.Helper()
	var entries []e2eEntry
	readE2EJSONFile(t, path, &entries)
	return entries
}

func seedSettingsJSON(t *testing.T, path string, s e2eSettings) {
	t.Helper()
	writeE2EJSONFile(t, path, s)
}

func readSettingsJSON(t *testing.T, path string) e2eSettings {
	t.Helper()
	var s e2eSettings
	readE2EJSONFile(t, path, &s)
	return s
}

func seedStateJSON(t *testing.T, path string, st e2eState) {
	t.Helper()
	writeE2EJSONFile(t, path, st)
}

func readStateJSON(t *testing.T, path string) e2eState {
	t.Helper()
	var st e2eState
	readE2EJSONFile(t, path, &st)
	return st
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	var m map[string]any
	readE2EJSONFile(t, path, &m)
	return m
}

// --- Harness Smoke Test ---

func TestE2E_SSHMultilinePastePreview(t *testing.T) {
	app := newE2EApp(t, withGhosttyVT(), withSettingsSeed(e2eSettings{Language: "en"}), withConnectionsSeed(e2eEntry{
		ID: "paste-fixture", Kind: "ssh", Name: "Fixture SSH", Host: "fixture.invalid", User: "fixture", Port: "2222",
	}))
	pipe := app.OpenPipeTerminal("Fixture SSH", "ssh", "paste-fixture", "")
	view := app.Tester()
	pasteMods := ui.Ctrl | ui.Shift
	if runtime.GOOS == "darwin" {
		pasteMods = ui.Super
	}
	drainCheck := func() {
		t.Helper()
		if got := pipe.ReadSent(30 * time.Millisecond); got != "" {
			t.Fatalf("SSH received unexpected input %q", got)
		}
	}
	const preview = "Preview Multiline Paste"
	const original = "fixture first\nfixture second"
	view.SetClipboard(original)
	app.click("Terminal")
	view.Key(pasteMods, ui.KeyV)
	app.requireText(preview)
	app.requireText("SSH target fixture@fixture.invalid:2222")
	field, ok := view.AccessByRole(ui.RoleTextField, "Text to Paste")
	if !ok || field.Value != original || !field.ReadOnly || !field.Multiline {
		t.Fatal("the preview does not expose the original multiline text as read-only")
	}
	drainCheck()
	app.click("Cancel")
	app.requireNoText(preview)
	drainCheck()
	if app.app.modals.sshPaste != nil {
		t.Fatal("cancel left a pending clipboard preview")
	}

	view.SetClipboard("fixture trailing\r\n")
	app.chooseMenu("Terminal", "Paste")
	app.requireText(preview)
	view.Key(0, ui.KeyEscape)
	app.requireNoText(preview)
	drainCheck()

	pipe.Feed([]byte("\x1b[?2004h"))
	view.SetClipboard(original)
	view.Key(pasteMods, ui.KeyV)
	app.requireText(preview)
	view.SetClipboard("replacement fixture")
	app.click("Paste to SSH")
	if got := pipe.ReadSent(asyncTimeout); got != "\x1b[200~"+original+"\x1b[201~" {
		t.Fatalf("confirmed paste = %q", got)
	}
	app.requireNoText(preview)

	view.SetClipboard("single fixture line")
	view.Key(pasteMods, ui.KeyV)
	app.requireNoText(preview)
	if got := pipe.ReadSent(asyncTimeout); got != "\x1b[200~single fixture line\x1b[201~" {
		t.Fatalf("single-line paste = %q", got)
	}

	view.SetClipboard(original)
	view.Key(pasteMods, ui.KeyV)
	app.requireText(preview)
	other := app.OpenPipeTerminal("Fixture local", "local", "", "")
	app.requireNoText(preview)
	drainCheck()
	view.SetClipboard(original)
	view.Key(pasteMods, ui.KeyV)
	app.requireNoText(preview)
	if got := other.ReadSent(asyncTimeout); got != "fixture first\rfixture second" {
		t.Fatalf("local paste = %q", got)
	}
}

func TestE2E_SSHCurrentDirectoryMenu(t *testing.T) {
	app := newE2EApp(t, withGhosttyVT(), withSettingsSeed(e2eSettings{Language: "en"}))
	pipe := app.OpenPipeTerminal("Fixture SSH", "ssh", "", "")
	tab := app.app.workspace.active
	tab.activePaneNode().launchEntry = store.Entry{Kind: store.Host, Name: "Fixture SSH", Host: "127.0.0.1", Port: "1"}
	const action = "Open Current Directory in SFTP"
	app.rightClick("Terminal")
	if err := app.Tester().ChooseMenuItem(action); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("opening an unreported directory should be disabled, got %v", err)
	}
	app.Tester().CloseMenu()
	pipe.Feed([]byte("\x1b]7;file://fixture.invalid/fixture%20project\a"))
	app.waitForAsync("reported remote directory", func() bool {
		return tab.activeTerm().Dir() == "/fixture project"
	})
	app.chooseMenu("Terminal", action)
	if files := app.app.workspace.active.files; files == nil || files.initialRemote != "/fixture project" {
		t.Fatal("SFTP did not open with the remote directory reported by the active pane")
	}
}

func TestE2E_LocalZshCommandMenu(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh unavailable")
	}
	app := newE2EApp(t, withGhosttyVT(), withSettingsSeed(e2eSettings{Language: "en"}))
	t.Setenv("SHELL", zsh)
	t.Setenv("ZDOTDIR", app.HomeDir())
	if err := os.WriteFile(filepath.Join(app.HomeDir(), ".zshrc"), []byte("PS1='fixture> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app.app.launch(store.Entry{Kind: store.Local, Path: app.HomeDir(), Name: "Fixture"})
	app.waitForAsync("fixture prompt", func() bool {
		term := app.app.workspace.active.activeTerm()
		return term != nil && strings.Contains(term.Text(), "fixture>")
	})
	term := app.app.workspace.active.activeTerm()
	term.Send([]byte("echo first output; false\r"))
	app.waitForAsync("first command exit code", func() bool {
		code, ok := term.CommandExitCode()
		return ok && code == 1
	})
	term.Send([]byte("echo second output\r"))
	app.waitForAsync("second command exit code", func() bool {
		code, ok := term.CommandExitCode()
		return ok && code == 0
	})
	app.click("Terminal")
	app.Tester().Key(ui.Super|ui.Shift, ui.KeyUp)
	app.Tester().Key(ui.Super|ui.Shift, ui.KeyUp)
	app.chooseMenu("Terminal", "Command · exit code 1", "Copy Command Output")
	if got := app.Tester().Clipboard(); got != "first output" {
		t.Fatalf("copied output = %q, want first output", got)
	}
	app.chooseMenu("Terminal", "Command · exit code 1", "Next Command")
	app.chooseMenu("Terminal", "Command · exit code 0", "Copy Command Output")
	if got := app.Tester().Clipboard(); got != "second output" {
		t.Fatalf("copied output = %q, want second output", got)
	}
}

func TestE2EHarness_Smoke(t *testing.T) {
	app := newE2EApp(t,
		withGhosttyVT(),
		withSize(960, 600),
		withConnectionsSeed(e2eEntry{
			ID:   "srv-smoke",
			Kind: "ssh",
			Name: "SmokeHost",
			Host: "smoke.example.test",
		}),
		withSettingsSeed(e2eSettings{
			Language: "en",
		}),
		withStateSeed(e2eState{
			SelectedConnection: "srv-smoke",
		}),
	)

	if os.Getenv("HOME") != app.HomeDir() || os.Getenv("XDG_CONFIG_HOME") != app.XDGConfigDir() || os.Getenv("TMPDIR") != app.TmpDir() {
		t.Fatalf("environment not isolated: HOME=%q XDG=%q TMPDIR=%q", os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), os.Getenv("TMPDIR"))
	}
	app.requireText("SmokeHost")
	app.requireText("Search connections")
	app.requireNoText("No matching connections")
	if containsCJK("Search connections") || !containsCJK("搜索连接") {
		t.Fatal("containsCJK sanity check failed")
	}

	// Fast-fail helper immediate satisfaction.
	app.waitForUI("sidebar visible", func() bool {
		return app.Tester().HasText("SmokeHost")
	})

	// Exercise OpenPipeTerminal: VT output, keyboard input over net.Pipe, resize, and clean close.
	pipe := app.OpenPipeTerminal("PipeShell", "local", "", app.TmpDir())
	app.requireFind("Terminal")
	cols, rows := pipe.LastResize()
	if cols <= 0 || rows <= 0 {
		t.Fatalf("expected positive resize after mount, got %dx%d", cols, rows)
	}
	pipe.Feed([]byte("smoke-line-123\r\n"))
	app.waitForAsync("VT output copied via menu", func() bool {
		if err := app.Tester().RightClick("Terminal"); err != nil {
			return false
		}
		if err := app.Tester().ChooseMenuItem("Copy Terminal Output"); err != nil {
			app.Tester().CloseMenu()
			return false
		}
		return strings.Contains(app.Tester().Clipboard(), "smoke-line-123")
	})
	app.click("Terminal")
	app.Tester().Type("echo hi")
	if got := pipe.ReadSent(asyncTimeout); !strings.Contains(got, "echo hi") {
		t.Fatalf("ReadSent = %q, want substring %q", got, "echo hi")
	}
	if err := pipe.Close(); err != nil {
		t.Fatalf("pipe.Close: %v", err)
	}
	app.waitForAsync("session-ended banner after pipe EOF", func() bool {
		return app.Tester().HasText("Session ended · exit code 0")
	})

	// Exercise OpenSFTP and throttled Pause/Resume/Drop.
	sftpSess := app.OpenSFTP("SFTP · Smoke", "srv-smoke", "", "")
	if err := os.WriteFile(filepath.Join(sftpSess.LocalDir(), "smoke.txt"), []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.click("Refresh")
	app.waitForAsync("local file appears after refresh", func() bool {
		_, ok := app.Tester().Find("smoke.txt")
		return ok
	})
	app.chooseMenu("smoke.txt", "Upload")
	app.waitForAsync("uploaded file on remote", func() bool {
		data, err := os.ReadFile(filepath.Join(sftpSess.RemoteDir(), "smoke.txt"))
		return err == nil && string(data) == "payload"
	})

	throttled := app.OpenThrottledSFTP("SFTP · Throttled", "srv-smoke", "", "", 5*time.Millisecond)
	throttled.Pause()
	throttled.Resume()
	throttled.Drop()
	app.waitForAsync("dropped SFTP updates disconnect state", func() bool {
		return app.Tester().HasText("Connection failed:") || app.Tester().HasText("SFTP connection closed")
	})

	// Exercise visual color counting and JSON helpers.
	if app.countColor(lightPalette.chrome.Background) == 0 {
		t.Fatal("expected non-zero chrome background pixel count")
	}
	tabRect := app.requireFind("PipeShell")
	if app.countColorInRect(tabRect, ui.Hex("#00000000")) < 0 {
		t.Fatal("unexpected negative pixel count")
	}
	if entries := readConnectionsJSON(t, app.ConnectionsPath()); len(entries) != 1 || entries[0].ID != "srv-smoke" {
		t.Fatalf("readConnectionsJSON = %+v", entries)
	}
	if st := readStateJSON(t, app.StatePath()); st.SelectedConnection != "srv-smoke" {
		t.Fatalf("readStateJSON = %+v", st)
	}
	if m := readJSONMap(t, app.SettingsPath()); m["language"] != "en" {
		t.Fatalf("readJSONMap(settings) = %+v", m)
	}

	// Exercise Flush + Restart preserving same isolated dirs.
	app.Flush()
	restarted := app.Restart(withSize(960, 600))
	if restarted.DataDir() != app.DataDir() || restarted.HomeDir() != app.HomeDir() || restarted.XDGConfigDir() != app.XDGConfigDir() {
		t.Fatal("Restart did not reuse isolated directories")
	}
	restarted.requireText("SmokeHost")
	restarted.requireText("Search connections")

	// Verify waitForUI succeeds cleanly when condition becomes true within uiFrameTimeout.
	start := time.Now()
	ticks := 0
	restarted.waitForUI("two-frame condition", func() bool {
		ticks++
		return ticks >= 2
	})
	if elapsed := time.Since(start); elapsed >= uiFrameTimeout {
		t.Fatalf("waitForUI took %s, want < %s", elapsed, uiFrameTimeout)
	}
}
