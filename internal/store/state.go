package store

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type QuickCommand struct {
	Name        string `json:"name"`
	Command     string `json:"command"`
	Group       string `json:"group,omitempty"`
	AutoExecute bool   `json:"autoExecute,omitempty"`
	HostID      string `json:"hostId,omitempty"`
}

type AgentConfig struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Command    string `json:"command"`
	CustomPath string `json:"customPath,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Env        string `json:"env,omitempty"`
}

func DefaultAgents() []AgentConfig {
	return []AgentConfig{
		{ID: "codex", Name: "Codex", Command: "codex"},
		{ID: "claude", Name: "Claude Code", Command: "claude"},
		{ID: "gemini", Name: "Gemini CLI", Command: "gemini"},
	}
}

type SFTPFavorite struct {
	Path string `json:"path"`
	File bool   `json:"file,omitempty"`
}

type ViewMode string

const (
	TitleDirectory = "directory"
	TitleShell     = "shell"
	TitleFixed     = "fixed"
)

type Preferences struct {
	TabTitleMode        string            `json:"tabTitleMode,omitempty"`
	ProxyEnabled        bool              `json:"proxyEnabled,omitempty"`
	ProxyURL            string            `json:"proxyUrl,omitempty"`
	NoProxy             string            `json:"noProxy,omitempty"`
	ViewMode            ViewMode          `json:"viewMode,omitempty"`
	Appearance          string            `json:"appearance"`
	ThemeStyle          string            `json:"themeStyle,omitempty"`
	TerminalTheme       string            `json:"terminalTheme,omitempty"`
	UIFont              string            `json:"interfaceFont,omitempty"`
	UIFontSize          string            `json:"interfaceFontSize,omitempty"`
	UIBold              bool              `json:"interfaceFontBold,omitempty"`
	TerminalBold        bool              `json:"terminalFontBold,omitempty"`
	Language            string            `json:"language"`
	Font                string            `json:"terminalFont"`
	Size                string            `json:"terminalFontSize"`
	LineHeight          string            `json:"terminalLineHeight,omitempty"`
	Ligatures           bool              `json:"terminalLigatures,omitempty"`
	OptionAsAlt         bool              `json:"optionAsAlt,omitempty"`
	CursorStyle         string            `json:"cursorStyle,omitempty"`
	NoCursorBlink       bool              `json:"noCursorBlink,omitempty"`
	Scrollback          string            `json:"scrollbackMB,omitempty"`
	AutoTitle           bool              `json:"autoTitle,omitempty"`
	ConfirmCloseActive  bool              `json:"confirmCloseActive,omitempty"`
	SkipStartupTerminal bool              `json:"skipStartupTerminal,omitempty"`
	RestoreWorkspace    bool              `json:"restoreWorkspace,omitempty"`
	HerdrCore           bool              `json:"herdrCore,omitempty"`
	HerdrNotify         bool              `json:"herdrNotify,omitempty"`
	HerdrCorePath       string            `json:"herdrCorePath,omitempty"`
	Shortcuts           [5]string         `json:"shortcuts"`
	Agents              []AgentConfig     `json:"agents,omitempty"`
	AgentArguments      [2]string         `json:"agentArguments,omitzero"`
	AgentPaths          map[string]string `json:"agentPaths,omitempty"`
	QuickCommands       []QuickCommand    `json:"quickCommands,omitempty"`
}

func (p Preferences) Clone() Preferences {
	p.Agents = slices.Clone(p.Agents)
	p.AgentPaths = maps.Clone(p.AgentPaths)
	p.QuickCommands = slices.Clone(p.QuickCommands)
	return p
}

func (p Preferences) WithDefaults(defaultUIFontSize string) Preferences {
	p = p.Clone()
	if p.TabTitleMode == "" && p.AutoTitle {
		p.TabTitleMode = TitleShell
	}
	p.AutoTitle = false
	if p.TabTitleMode != TitleShell && p.TabTitleMode != TitleFixed {
		p.TabTitleMode = TitleDirectory
	}
	p.Appearance = NormalizeAppearance(p.Appearance)
	p.ThemeStyle = NormalizeThemeStyle(p.ThemeStyle)
	if p.Language != "en" {
		p.Language = "zh-Hans"
	}
	if strings.TrimSpace(p.Font) == "" {
		p.Font = "Menlo"
	}
	if strings.TrimSpace(p.UIFont) == "" {
		p.UIFont = SystemUIFont
	}
	if !containsString(InterfaceSizes, p.UIFontSize) {
		if containsString(InterfaceSizes, defaultUIFontSize) {
			p.UIFontSize = defaultUIFontSize
		} else {
			p.UIFontSize = "13"
		}
	}
	if !containsString(TerminalSizes, p.Size) {
		p.Size = "13"
	}
	if !containsString(LineHeightOptions, p.LineHeight) {
		p.LineHeight = "1.0"
	}
	if !containsString(ScrollbackOptions, p.Scrollback) {
		p.Scrollback = "10"
	}
	p.CursorStyle = NormalizeCursorStyle(p.CursorStyle)
	p.TerminalTheme = strings.TrimSpace(p.TerminalTheme)
	p.HerdrCorePath = strings.TrimSpace(p.HerdrCorePath)
	for i, def := range DefaultShortcutChords {
		if !ValidShortcutChord(p.Shortcuts[i]) {
			if i == len(DefaultShortcutChords)-1 && slices.Contains(p.Shortcuts[:i], def) {
				def = "—"
			}
			p.Shortcuts[i] = def
		}
	}
	if len(p.Agents) == 0 {
		agents := DefaultAgents()
		// Migrate legacy AgentArguments and AgentPaths for Codex & Claude Code.
		if p.AgentArguments[0] != "" {
			agents[0].Arguments = p.AgentArguments[0]
		}
		if p.AgentArguments[1] != "" {
			agents[1].Arguments = p.AgentArguments[1]
		}
		if p.AgentPaths != nil {
			if cp := strings.TrimSpace(p.AgentPaths["codex"]); cp != "" {
				agents[0].CustomPath = cp
			}
			if cp := strings.TrimSpace(p.AgentPaths["claude"]); cp != "" {
				agents[1].CustomPath = cp
			}
		}
		p.Agents = agents
	}
	return p
}

func LoadPreferences(path, defaultUIFontSize string) (Preferences, error) {
	var p Preferences
	if err := loadJSON(path, &p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return p.WithDefaults(defaultUIFontSize), nil
		}
		return Preferences{}.WithDefaults(defaultUIFontSize), err
	}
	return p.WithDefaults(defaultUIFontSize), nil
}

func SavePreferences(path string, prefs Preferences) error {
	return SaveJSON(path, prefs)
}

// WorkspacePane and WorkspaceTab are immutable snapshots of herdr-backed panes.
type WorkspacePane struct {
	Address   string         `json:"address,omitempty"`
	CreatedMS uint64         `json:"createdMs,omitempty"`
	Axis      string         `json:"axis,omitempty"`
	Size      float32        `json:"size,omitempty"`
	First     *WorkspacePane `json:"first,omitempty"`
	Second    *WorkspacePane `json:"second,omitempty"`
}
type WorkspaceTab struct {
	Name        string         `json:"name"`
	Pinned      bool           `json:"pinned,omitempty"`
	ManualTitle bool           `json:"manualTitle,omitempty"`
	Color       [4]byte        `json:"color"`
	Focus       string         `json:"focus,omitempty"`
	Active      bool           `json:"active,omitempty"`
	Root        *WorkspacePane `json:"root"`
}
type SavedPaneSnapshot struct {
	Axis       string             `json:"axis,omitempty"`
	Size       float32            `json:"size,omitempty"`
	EntryID    string             `json:"entryId,omitempty"`
	Kind       EntryKind          `json:"kind,omitempty"`
	Name       string             `json:"name,omitempty"`
	Host       string             `json:"host,omitempty"`
	Path       string             `json:"path,omitempty"`
	ResumeArgv []string           `json:"resumeArgv,omitempty"`
	ResumeCWD  string             `json:"resumeCwd,omitempty"`
	First      *SavedPaneSnapshot `json:"first,omitempty"`
	Second     *SavedPaneSnapshot `json:"second,omitempty"`
}

type SavedTabSnapshot struct {
	Name        string             `json:"name"`
	EntryID     string             `json:"entryId,omitempty"`
	Pinned      bool               `json:"pinned,omitempty"`
	ManualTitle bool               `json:"manualTitle,omitempty"`
	Color       [4]byte            `json:"color,omitempty"`
	Active      bool               `json:"active,omitempty"`
	Root        *SavedPaneSnapshot `json:"root,omitempty"`
}

type AppState struct {
	Workspace          []WorkspaceTab            `json:"workspace,omitempty"`
	SavedSession       []SavedTabSnapshot        `json:"savedSession,omitempty"`
	SelectedConnection string                    `json:"selectedConnection,omitempty"`
	RecentConnections  []string                  `json:"recentConnections,omitempty"`
	SFTPFavorites      map[string][]SFTPFavorite `json:"sftpFavorites,omitempty"`
	SidebarWidth       float32                   `json:"sidebarWidth,omitempty"`
	SidebarHidden      bool                      `json:"sidebarHidden,omitempty"`
	ProjectView        bool                      `json:"projectView,omitempty"`
	ProjectID          string                    `json:"projectId,omitempty"`
}

func (s AppState) Clone() AppState {
	s.Workspace = slices.Clone(s.Workspace)
	s.SavedSession = slices.Clone(s.SavedSession)
	s.RecentConnections = slices.Clone(s.RecentConnections)
	if s.SFTPFavorites != nil {
		cloned := make(map[string][]SFTPFavorite, len(s.SFTPFavorites))
		for k, v := range s.SFTPFavorites {
			cloned[k] = slices.Clone(v)
		}
		s.SFTPFavorites = cloned
	}
	return s
}

func LoadAppState(statePath, legacySettingsPath string) (AppState, bool, error) {
	var state AppState
	if statePath != "" {
		err := loadJSON(statePath, &state)
		if err == nil {
			return state, false, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return AppState{}, false, err
		}
	}
	if legacySettingsPath != "" {
		var legacy struct {
			SelectedConnection string                    `json:"selectedConnection,omitempty"`
			SFTPFavorites      map[string][]SFTPFavorite `json:"sftpFavorites,omitempty"`
		}
		if err := loadJSON(legacySettingsPath, &legacy); err == nil {
			if legacy.SelectedConnection != "" || len(legacy.SFTPFavorites) > 0 {
				migrated := AppState{
					SelectedConnection: legacy.SelectedConnection,
					SFTPFavorites:      legacy.SFTPFavorites,
				}.Clone()
				return migrated, true, nil
			}
		}
	}
	return AppState{}, false, nil
}

func SaveAppState(path string, state AppState) error {
	return SaveJSON(path, state)
}

func loadJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func SaveJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// AsyncSaver serializes and debounces JSON persistence writes for a single file.
type AsyncSaver struct {
	path     string
	debounce time.Duration
	onError  func(error)

	mu      sync.Mutex
	pending any
	hasData bool
	gen     uint64
	timer   *time.Timer

	writeMu sync.Mutex
}

func NewAsyncSaver(path string, debounce time.Duration, onError func(error)) *AsyncSaver {
	return &AsyncSaver{
		path:     path,
		debounce: debounce,
		onError:  onError,
	}
}

func (s *AsyncSaver) SetPath(path string) {
	s.mu.Lock()
	s.path = path
	s.mu.Unlock()
}

func (s *AsyncSaver) Schedule(snapshot any) {
	s.mu.Lock()
	if s.path == "" {
		s.mu.Unlock()
		return
	}
	s.pending = snapshot
	s.hasData = true
	s.gen++
	gen := s.gen
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(s.debounce, func() {
		s.flushGen(gen)
	})
	s.mu.Unlock()
}

func (s *AsyncSaver) flushGen(gen uint64) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if !s.hasData || s.gen != gen || s.path == "" {
		s.mu.Unlock()
		return
	}
	data := s.pending
	s.pending = nil
	s.hasData = false
	s.timer = nil
	path := s.path
	onError := s.onError
	s.mu.Unlock()

	if err := SaveJSON(path, data); err != nil && onError != nil {
		onError(err)
	}
}

func (s *AsyncSaver) SaveNow(snapshot any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.pending = nil
	s.hasData = false
	s.gen++
	path := s.path
	s.mu.Unlock()

	if path == "" {
		return nil
	}
	return SaveJSON(path, snapshot)
}

func (s *AsyncSaver) Flush() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if !s.hasData || s.path == "" {
		s.pending = nil
		s.hasData = false
		s.mu.Unlock()
		return nil
	}
	data := s.pending
	s.pending = nil
	s.hasData = false
	s.gen++
	path := s.path
	s.mu.Unlock()

	return SaveJSON(path, data)
}
