package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/sysenv"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"
)

type session struct {
	master          *sshMaster
	releaseMaster   func()
	entryID         string
	name            string
	kind            store.EntryKind
	launchEntry     store.Entry
	files           *fileSession
	preview         *filePreview
	term            *terminal.Terminal
	rootPane        *paneNode
	activePane      *paneNode
	zoomedPane      *paneNode
	pinned          bool
	tabColor        ui.Color
	manualTitle     bool
	hasBell         bool
	hasNotification bool

	searchOpen          bool
	searchQuery         string
	searchRegex         bool
	searchCaseSensitive bool
	searchMatches       []terminal.SearchMatch
	searchCurrent       int
	searchErr           string
	lastSearchQuery     string
	lastSearchRegex     bool
	lastSearchCase      bool
	searchTimer         *time.Timer
	searchTerm          *terminal.Terminal
}

type editor struct {
	fixedKind      bool
	addToProjects  bool
	entry          store.Entry
	keepAliveInput string
	projectBitmap  *ui.Bitmap
	add            bool
	open           bool
	atRoot         bool
	page           connectionPage
	picking        bool
	focusName      bool
	error          string
	testingConn    bool
	testSuccess    bool
	testResult     string
	testSeq        uint64
	tunnelType     string
	tunnelBind     string
	tunnelTarget   string
	tunnelErr      string
}

type treeState struct {
	projectionTree       *store.Tree
	projectionSearch     string
	projectionFilter     store.EntryKind
	children             map[string][]store.Entry
	storePath            string
	storeError           error
	savingEntries        bool
	tree                 *store.Tree
	search               string
	filter               store.EntryKind
	selected             string
	expanded             map[string]*bool
	doublePress          string
	projectIcons         map[string]*ui.Bitmap
	projectIconDataCache map[string]string
}

func (t *treeState) ensure() *store.Tree {
	if t.tree == nil {
		t.tree, _ = store.NewTree(nil)
	}
	return t.tree
}

func (t *treeState) entries() []store.Entry {
	if t.tree == nil {
		return nil
	}
	return t.tree.Entries()
}

func (t *treeState) byID(id string) store.Entry {
	if t.tree == nil {
		return store.Entry{}
	}
	e, _ := t.tree.ByID(id)
	return e
}

func (t *treeState) index(id string) int {
	if t.tree == nil {
		return -1
	}
	return t.tree.Index(id)
}

func (t *treeState) expansion(id string) *bool {
	if t.expanded == nil {
		t.expanded = make(map[string]*bool)
	}
	if t.expanded[id] == nil {
		open := true
		t.expanded[id] = &open
	}
	return t.expanded[id]
}

func (t *treeState) projectBitmap(e store.Entry) *ui.Bitmap {
	if e.ProjectImage == "" {
		if t.projectIcons != nil {
			delete(t.projectIcons, e.ID)
		}
		if t.projectIconDataCache != nil {
			delete(t.projectIconDataCache, e.ID)
		}
		return nil
	}
	if t.projectIconDataCache != nil && t.projectIconDataCache[e.ID] == e.ProjectImage {
		return t.projectIcons[e.ID]
	}
	bmp := storedProjectIcon(e.ProjectImage)
	if t.projectIcons == nil {
		t.projectIcons = make(map[string]*ui.Bitmap)
	}
	if t.projectIconDataCache == nil {
		t.projectIconDataCache = make(map[string]string)
	}
	t.projectIcons[e.ID] = bmp
	t.projectIconDataCache[e.ID] = e.ProjectImage
	return bmp
}

type workspaceState struct {
	tabs                            []*session
	active                          *session
	focusTab                        bool
	wasModalOpen                    bool
	terminalErrors                  []string
	sidebar                         float32
	sidebarHidden                   bool
	projectID                       string
	windowW, windowH                float32
	restorePending, restoreReported bool
	maintenance                     *time.Timer
	openOnStart                     bool
	consoleTheme                    *terminal.Theme
	windowFocused                   bool
	windowClosing                   bool
	sessionsClosed                  bool
	broadcastPanes                  map[*paneNode]bool
}

type settingsState struct {
	path                 string
	statePath            string
	prefs                store.Preferences
	state                store.AppState
	draft                store.Preferences
	draftProbes          map[string]*draftExecutableProbe
	err                  string
	open                 bool
	tab                  int
	recordingShortcut    int
	search               string
	fonts                []string
	uiFonts              []string
	fontsLoaded          bool
	fontsLoading         bool
	ghosttyThemes        []string
	ghosttyThemesLoaded  bool
	ghosttyThemesLoading bool
	confirmDiscard       bool
}

type modalState struct {
	editor           *editor
	confirm          bool
	deleteID         string
	confirmCloseTab  *session
	confirmCloseOpen bool
	confirmQuit      bool
	tabTitle         *tabTitleForm
	tabColorPicker   *tabColorPicker
	quickCommandForm *quickCommandForm
	palette          paletteState
	sshImport        *sshImportForm
	sshPaste         *sshPastePreview
	tunnelManager    *tunnelManagerModal
	quickCommandVars *quickCommandVarsModal
	broadcastPicker  *broadcastPickerModal
}

type probeCache struct {
	sshIdentities        []string
	sshIdentitiesHome    string
	sshIdentitiesLoaded  bool
	sshIdentitiesLoading bool
	agentPaths           map[string]string
	agentProbeKey        string
	agentsProbed         bool
	agentsProbing        bool
	useExtendedAgentPATH bool
	gitBranches          map[string]*gitBranchProbe
}

type persistenceState struct {
	entriesSaver *store.AsyncSaver
	prefsSaver   *store.AsyncSaver
	stateSaver   *store.AsyncSaver
}

type localTerm struct {
	masters       map[store.Entry]*sshMaster
	masterCleanup sync.WaitGroup
	tree          treeState
	workspace     workspaceState
	settings      settingsState
	modals        modalState
	probes        probeCache
	savers        persistenceState
	updates       updateState
	herdr         herdrState
	appMenu       *mygo.Menu
	win                *mygo.Window
	update             func(func())
	openLocalPath      func(target string, line, col int) error
	openExternalEditor func(localPath string) error
	sshControlForward  func(ctx context.Context, socket, action, flag, value, host string) error
	pickSessionLogPath func(defaultName string) (string, error)
}

func main() {
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.WhenReady(func() {
		app := &localTerm{
			tree:      treeState{expanded: make(map[string]*bool)},
			workspace: workspaceState{sidebar: 270},
			probes:    probeCache{useExtendedAgentPATH: true},
		}
		dir, err := mygo.App.Path(mygo.PathAppData)
		if err == nil {
			// MyGo normally bases the data directory on the bundle name.
			dataName := "LocalTerm"
			if mygo.App.Name() == "Hostern Dev" {
				dataName += " Dev"
			}
			dir = filepath.Join(dir, dataName)
			err = os.MkdirAll(dir, 0o755)
			if err == nil {
				mygo.App.SetPath(mygo.PathUserData, dir)
			}
		}
		if err == nil {
			app.tree.storePath = filepath.Join(dir, "connections.json")
			app.tree.tree, err = store.LoadTree(app.tree.storePath)
			app.settings.path = filepath.Join(dir, "settings.json")
			app.settings.statePath = filepath.Join(dir, "state.json")
			var settingsErr error
			app.settings.prefs, settingsErr = store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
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
		}
		if app.settings.state.SidebarWidth > 0 {
			app.workspace.sidebar = app.settings.state.SidebarWidth
		}
		app.workspace.sidebarHidden = app.settings.state.SidebarHidden

		app.workspace.projectID = app.settings.state.ProjectID

		mygo.App.SetLocale(app.settings.prefs.Language)
		app.tree.storeError = err
		app.restoreConnectionSelection()
		app.restoreViewMode()
		app.installAppMenu()
		mygo.Theme.SetSource(mygo.ThemeSource(store.NormalizeAppearance(app.settings.prefs.Appearance)))
		app.win = mygo.NewWindow(mygo.WindowOptions{
			Title: "Hostern", Width: 1080, Height: 680,
			MinWidth: 720, MinHeight: 530,
			StateKey:      "main",
			TitleBarStyle: mygo.TitleBarHidden,
			Content:       ui.View(app.view),
		})
		app.update = app.win.Update
		app.initUpdates()
		app.workspace.windowFocused = true
		app.workspace.openOnStart = true
		app.win.Invalidate()
		app.win.OnFocus(func() {
			app.update(func() {
				app.workspace.windowFocused = true
				clear(app.probes.gitBranches)
				app.syncHerdrPolling()
				if app.herdr.pollRunning {
					app.refreshHerdrState()
				}
				if s := app.workspace.active; s != nil {
					s.hasBell = false
					s.hasNotification = false
					if !app.hasOpenModal() {
						app.focusActiveTerminal()
					}
				}
			})
		})
		app.win.OnBlur(func() {
			app.update(func() {
				app.workspace.windowFocused = false
				app.syncHerdrPolling()
			})
		})
		app.win.OnClose(func(e *mygo.CloseEvent) {
			if app.workspace.windowClosing {
				return
			}
			if app.settings.prefs.ConfirmCloseActive && app.hasAnyNonPersistentRunningSession() {
				e.PreventDefault()
				app.update(func() {
					app.modals.confirmQuit = true
				})
			}
		})
		go cleanOldSocketDirs()
		app.scheduleMaintenance()
		app.win.OnClosed(app.closeSessions)
		mygo.App.OnQuit(app.closeSessions)
		mygo.App.OnSecondInstance(func([]string, string) { app.win.Focus() })

		// Warm font catalog, CLI probes, and herdr-core status asynchronously off the UI thread.
		app.ensureFontOptions()
		app.ensureAgentProbes()
		app.ensureHerdrProbe()
		app.syncHerdrPolling()
	})
	mygo.Use(native.Plugin)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func defaultInterfaceSizeString() string {
	return strconv.Itoa(int(defaultInterfaceSize))
}

func (a *localTerm) initSavers() {
	if a.tree.storePath != "" && a.savers.entriesSaver == nil {
		a.savers.entriesSaver = store.NewAsyncSaver(a.tree.storePath, 120*time.Millisecond, func(err error) {
			log.Printf("save entries: %v", err)
		})
	}
	if a.settings.path != "" && a.savers.prefsSaver == nil {
		a.savers.prefsSaver = store.NewAsyncSaver(a.settings.path, 50*time.Millisecond, func(err error) {
			log.Printf("save preferences: %v", err)
		})
	}
	if a.settings.statePath != "" && a.savers.stateSaver == nil {
		a.savers.stateSaver = store.NewAsyncSaver(a.settings.statePath, 150*time.Millisecond, func(err error) {
			log.Printf("save app state: %v", err)
		})
	}
}

func (a *localTerm) ensureEntriesSaver() *store.AsyncSaver {
	if a.tree.storePath == "" {
		return nil
	}
	if a.savers.entriesSaver == nil {
		a.savers.entriesSaver = store.NewAsyncSaver(a.tree.storePath, 120*time.Millisecond, func(err error) {
			log.Printf("save entries: %v", err)
		})
	} else {
		a.savers.entriesSaver.SetPath(a.tree.storePath)
	}
	return a.savers.entriesSaver
}

func (a *localTerm) ensurePrefsSaver() *store.AsyncSaver {
	if a.settings.path == "" {
		return nil
	}
	if a.savers.prefsSaver == nil {
		a.savers.prefsSaver = store.NewAsyncSaver(a.settings.path, 50*time.Millisecond, func(err error) {
			log.Printf("save preferences: %v", err)
		})
	} else {
		a.savers.prefsSaver.SetPath(a.settings.path)
	}
	return a.savers.prefsSaver
}

func (a *localTerm) ensureStateSaver() *store.AsyncSaver {
	if a.settings.statePath == "" {
		return nil
	}
	if a.savers.stateSaver == nil {
		a.savers.stateSaver = store.NewAsyncSaver(a.settings.statePath, 150*time.Millisecond, func(err error) {
			log.Printf("save app state: %v", err)
		})
	} else {
		a.savers.stateSaver.SetPath(a.settings.statePath)
	}
	return a.savers.stateSaver
}

func (a *localTerm) flushPersistence() error {
	var firstErr error
	for _, saver := range []*store.AsyncSaver{a.savers.entriesSaver, a.savers.prefsSaver, a.savers.stateSaver} {
		if saver != nil {
			if err := saver.Flush(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (a *localTerm) saveAppStateAsync(c *ui.Context, next store.AppState) {
	a.settings.state = next
	saver := a.ensureStateSaver()
	if saver == nil {
		return
	}
	snapshot := next.Clone()
	if a.win != nil {
		saver.Schedule(snapshot)
		return
	}
	if err := saver.SaveNow(snapshot); err != nil && c != nil {
		c.Toast(a.tr("无法保存应用状态：", "Could not save application state: ") + a.formatError(err))
	}
}

func (a *localTerm) selectedEntry() store.Entry {
	return a.tree.byID(a.tree.selected)
}

func (a *localTerm) restoreConnectionSelection() {
	e := a.tree.byID(a.settings.state.SelectedConnection)
	a.tree.selected = e.ID
	for parent := e.Parent; parent != ""; parent = a.tree.byID(parent).Parent {
		*a.tree.expansion(parent) = true
	}
}

func (a *localTerm) selectConnection(c *ui.Context, id string) {
	a.tree.selected = id
	if a.settings.statePath == "" || a.settings.state.SelectedConnection == id {
		return
	}
	next := a.settings.state.Clone()
	next.SelectedConnection = id
	a.saveAppStateAsync(c, next)
}

func (a *localTerm) entryByID(id string) store.Entry {
	return a.tree.byID(id)
}

func (a *localTerm) editEntry(id string) {
	open := func() {
		if e := a.tree.byID(id); e.ID != "" {
			keepAlive := ""
			if e.ServerAliveInterval > 0 {
				keepAlive = strconv.Itoa(e.ServerAliveInterval)
			}
			a.modals.editor = &editor{
				entry:          e,
				keepAliveInput: keepAlive,
				projectBitmap:  a.tree.projectBitmap(e),
				open:           true,
			}
			if e.Kind == store.Host {
				a.refreshSSHIdentities()
			}
		}
	}
	// Open the modal in a window update after the native menu event.
	if a.update != nil {
		a.update(open)
		return
	}
	open()
}

// runTask does blocking work off the UI thread, then publishes the result
// on the window's thread. Standalone views have no window dispatcher.
func (a *localTerm) runTask(work func() func()) {
	if a.update == nil {
		work()()
		return
	}
	update := a.update
	go func() { update(work()) }()
}

func (a *localTerm) setEntries(entries []store.Entry) error {
	if a.tree.storeError != nil {
		return a.tree.storeError
	}
	nextTree, err := store.NewTree(entries)
	if err != nil {
		return err
	}
	if saver := a.ensureEntriesSaver(); saver != nil {
		if err := saver.SaveNow(nextTree.Entries()); err != nil {
			return err
		}
	}
	a.tree.tree = nextTree
	return nil
}

func (a *localTerm) saveEntriesAsync(nextTree *store.Tree) error {
	if a.tree.storeError != nil {
		return a.tree.storeError
	}
	saver := a.ensureEntriesSaver()
	if saver != nil {
		if a.win != nil {
			saver.Schedule(nextTree.Entries())
		} else if err := saver.SaveNow(nextTree.Entries()); err != nil {
			return err
		}
	}
	a.tree.tree = nextTree
	return nil
}

func (a *localTerm) expansion(id string) *bool {
	return a.tree.expansion(id)
}

func (a *localTerm) addEntry() {
	a.newEntry(store.Category, a.selectedEntry(), false)
}

func (a *localTerm) newEntry(kind store.EntryKind, target store.Entry, fixedKind bool) {
	parent := target.Parent
	for parent != "" && a.tree.byID(parent).Kind == store.Local && (!fixedKind || kind != store.Local) {
		parent = a.tree.byID(parent).Parent
	}
	if target.Kind == store.Category {
		parent = target.ID
	}
	a.modals.editor = &editor{entry: store.Entry{Kind: kind, Parent: parent}, add: true, open: true, fixedKind: fixedKind}
	if kind == store.Host {
		a.refreshSSHIdentities()
	}
}

func (a *localTerm) pickDirectory(form *editor) {
	form.picking = true
	title := a.tr("选择本地工作目录", "Choose a local directory")
	// Let AppKit choose the starting location. MyGo probes DefaultPath
	// on the main thread, which can stall when it points to a slow volume.
	a.runTask(func() func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: title, Directory: true,
		})
		return func() {
			form.picking = false
			if err != nil {
				form.error = a.tr("无法打开目录选择器：", "Could not open the directory picker: ") + a.formatError(err)
			} else if len(paths) > 0 {
				form.entry.Path, form.error = paths[0], ""
				if form.entry.Name == "" {
					form.entry.Name = filepath.Base(paths[0])
				}
			}
		}
	})
}

func (a *localTerm) saveEditor(form *editor) {
	if a.tree.savingEntries {
		return
	}
	if a.tree.storeError != nil {
		form.error = a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(a.tree.storeError)
		return
	}
	a.tree.savingEntries, form.error = true, ""
	next, draft := a.tree.entries(), form.entry
	keepAliveRaw := form.keepAliveInput
	add, atRoot, path := form.add, form.atRoot, a.tree.storePath
	saver := a.ensureEntriesSaver()
	a.runTask(func() func() {
		if draft.Kind == store.Host {
			trimmed := strings.TrimSpace(keepAliveRaw)
			if trimmed == "" {
				draft.ServerAliveInterval = 0
			} else {
				sec, parseErr := strconv.Atoi(trimmed)
				if parseErr != nil || sec < 0 || sec > 86400 {
					return func() {
						a.tree.savingEntries = false
						form.page = connectionGeneral
						form.error = a.formatError(&store.ValidationError{Code: store.ErrSSHKeepAliveInvalid, Field: "serverAliveInterval"})
					}
				}
				draft.ServerAliveInterval = sec
			}
		}
		e, err := draft.Validated()
		if err != nil {
			var ve *store.ValidationError
			hasField := errors.As(err, &ve)
			return func() {
				if hasField {
					form.showField(ve.Field)
				}
				a.tree.savingEntries, form.error = false, a.formatError(err)
			}
		}
		if add {
			e.ID = rand.Text()
			if atRoot {
				e.Parent = ""
			}
		}
		nextTree, treeErr := store.NewTree(next)
		if treeErr == nil {
			treeErr = nextTree.Upsert(e)
		}
		if treeErr != nil {
			return func() {
				a.tree.savingEntries, form.error = false, a.formatError(treeErr)
			}
		}
		var saveErr error
		if saver != nil {
			saveErr = saver.SaveNow(nextTree.Entries())
		} else if path != "" {
			saveErr = store.SaveEntries(path, nextTree.Entries())
		}
		return func() {
			a.tree.savingEntries = false
			if saveErr != nil {
				form.error = a.tr("无法保存连接树：", "Could not save connections: ") + a.formatError(saveErr)
				return
			}
			a.tree.tree = nextTree
			a.tree.projectBitmap(e)
			if e.Parent != "" && add {
				*a.expansion(e.Parent) = true
			}
			a.tree.selected, form.open = e.ID, false
			if form.addToProjects && a.settings.prefs.ViewMode == viewModeProjects {
				a.openProject(e)
			}
		}
	})
}

func (a *localTerm) deleteEntry(id string) error {
	if a.tree.savingEntries {
		return &store.ValidationError{Code: store.ErrSavingEntries}
	}
	if a.tree.storeError != nil {
		return a.tree.storeError
	}
	nextTree, err := store.NewTree(a.tree.entries())
	if err != nil {
		return err
	}
	nextTree.Remove(id)
	if saver := a.ensureEntriesSaver(); saver != nil {
		if err := saver.SaveNow(nextTree.Entries()); err != nil {
			return err
		}
	}
	a.tree.tree = nextTree
	for expID := range a.tree.expanded {
		if a.tree.byID(expID).ID == "" {
			delete(a.tree.expanded, expID)
		}
	}
	a.tree.selected = ""
	a.syncProject()
	return nil
}

// Snapshot UI-owned settings before starting a terminal on a worker.
type terminalLaunch struct {
	prefs  store.Preferences
	font   terminal.Font
	theme  *terminal.Theme
	client *herdr.Client
	binary string
}

func (a *localTerm) terminalLaunch() terminalLaunch {
	p := a.settings.prefs
	theme := a.workspace.consoleTheme
	if theme == nil {
		theme = resolveConsoleTheme(paletteFor(mygo.ThemeSource(p.Appearance), false, p.ThemeStyle), p.TerminalTheme)
	}
	binary := a.herdr.binaryPath
	if strings.TrimSpace(p.HerdrCorePath) != a.herdr.binaryKey {
		binary = ""
	}
	return terminalLaunch{prefs: p, font: terminalFontFor(p), theme: theme, client: a.herdr.client, binary: binary}
}

func (a *localTerm) newTerminalFor(e store.Entry, s *session, node *paneNode, launch terminalLaunch) (*terminal.Terminal, herdr.TerminalInfo, error) {
	e, err := e.Validated()
	if err != nil {
		return nil, herdr.TerminalInfo{}, err
	}
	if e.Kind == store.Local {
		e = resolveProxy(e, launch.prefs, false)
	}
	if e.Kind == store.Local && launch.prefs.HerdrCore {
		client := launch.client
		if client == nil {
			bin := launch.binary
			if bin == "" {
				bin = herdr.FindBinary(launch.prefs.HerdrCorePath)
			}
			client = &herdr.Client{BinaryPath: bin}
		}
		size := herdr.InitialSize{Cols: 80, Rows: 24}
		if node != nil && node.initialSize.Cols > 0 && node.initialSize.Rows > 0 {
			size = node.initialSize
		}
		conn, herr := newHerdrTerminalFor(client, e, launch.theme, size)
		if herr != nil {
			return nil, herdr.TerminalInfo{}, herr
		}
		term, terr := a.newTerminalFromConn(e, s, node, launch, conn)
		if terr != nil {
			_ = conn.Close()
			return nil, herdr.TerminalInfo{}, terr
		}
		if a.update != nil {
			a.update(func() { a.refreshHerdrState() })
		}
		return term, conn.Info(), nil
	}
	term, err := a.newTerminalFromConn(e, s, node, launch, nil)
	return term, herdr.TerminalInfo{}, err
}

func (a *localTerm) newTerminalFromConn(e store.Entry, s *session, node *paneNode, launch terminalLaunch, conn io.ReadWriteCloser) (*terminal.Terminal, error) {
	prefs := launch.prefs
	var termRef *terminal.Terminal
	options := terminal.Options{
		Theme:       launch.theme,
		Dir:         e.Path,
		Font:        launch.font,
		Conn:        conn,
		Cursor:      terminalCursorStyleFor(prefs),
		NoBlink:     prefs.NoCursorBlink,
		Scrollback:  terminalScrollbackBytesFor(prefs),
		OptionAsAlt: prefs.OptionAsAlt,
		OnBell: func() {
			a.notifyTerminalEvent(s, "", "", true)
		},
		OnNotify: func(title, body string) {
			a.notifyTerminalEvent(s, title, body, false)
		},
		OnStatus: func(st *terminal.ProgramStatus) {
			apply := func() {
				var prevState string
				if node != nil {
					if node.oscStatus != nil {
						prevState = node.oscStatus.State
					}
					node.oscStatus = st.Clone()
				}
				if st == nil || st.State == prevState {
					return
				}
				if st.State == "blocked" || st.State == "done" || st.State == "error" {
					hs := oscToHerdrStatus(st)
					label, _ := a.herdrStatusLabel(hs)
					body := st.Msg
					if body == "" {
						body = st.Title
					}
					a.notifyTerminalEvent(s, s.name+" · "+label, body, false)
				}
			}
			if a.update != nil {
				a.update(apply)
			} else {
				apply()
			}
		},
		OpenLink: func(link string) bool {
			cwd := e.Path
			if termRef != nil {
				if pd := termRef.ProcessDir(); pd != "" {
					cwd = pd
				} else if d := termRef.Dir(); d != "" {
					cwd = d
				}
			}
			target, line, col, isLocal := terminal.ResolveLink(link, cwd)
			if !isLocal {
				return false
			}
			return sysenv.OpenLocalPath(target, line, col) == nil
		},
	}
	if conn != nil && node != nil {
		options.InitialCols, options.InitialRows = node.initialSize.Cols, node.initialSize.Rows
	}
	if conn == nil {
		if e.Kind == store.Host {
			if s != nil && s.master != nil {
				options.Command = s.master.command(e)
			} else {
				options.Command = e.SSHCommand()
			}
			options.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
				if mods != 0 || key != ui.KeyEnter {
					return false
				}
				select {
				case <-termRef.Done():
					if a.workspace.active == s && node.term == termRef && !a.hasOpenModal() {
						s.setActivePane(node)
						a.reconnectPane(s, node)
					}
					return true
				default:
					return false
				}
			}
			options.OnPaste = func(text string) bool {
				return a.previewSSHPaste(s, node, termRef, e, text)
			}
		} else {
			options.EnableResume = true
			options.Env = localProxyEnv(e)
			if node != nil && len(node.resumeArgv) > 0 {
				options.Command = append([]string(nil), node.resumeArgv...)
				if node.resumeCWD != "" && store.CheckDirectory(node.resumeCWD) == nil {
					options.Dir = node.resumeCWD
				}
				node.resumeArgv = nil
				node.resumeCWD = ""
			} else {
				options.StartupCommand = e.StartupCommand
			}
		}
	}
	var err error
	termRef, err = terminal.New(options)
	return termRef, err
}

func (a *localTerm) activate(s *session) {
	a.workspace.active = s
	if s != nil {
		s.hasBell = false
		s.hasNotification = false
		a.focusActiveTerminal()
	} else {
		a.workspace.focusTab = false
	}
	if a.settings.prefs.ViewMode == viewModeProjects && s != nil {
		a.workspace.projectID = a.sessionProject(s)
	}
}

func (a *localTerm) closeTab(s *session) {
	i := slices.Index(a.workspace.tabs, s)
	if i < 0 {
		return
	}
	if a.modals.tabTitle != nil && a.modals.tabTitle.session == s {
		a.modals.tabTitle = nil
	}
	if a.modals.tabColorPicker != nil && a.modals.tabColorPicker.session == s {
		a.modals.tabColorPicker = nil
	}
	a.workspace.tabs = slices.Delete(a.workspace.tabs, i, i+1)
	if a.workspace.active == s {
		if s.preview != nil && slices.Contains(a.workspace.tabs, s.preview.source) {
			a.activate(s.preview.source)
		} else if a.settings.prefs.ViewMode == viewModeProjects {
			a.activate(a.projectSession(a.workspace.projectID))
		} else if len(a.workspace.tabs) == 0 {
			a.activate(nil)
		} else {
			a.activate(a.workspace.tabs[min(i, len(a.workspace.tabs)-1)])
		}
	}
	wasHerdr := s.isHerdrBacked()
	s.close()
	if wasHerdr {
		a.saveHerdrWorkspace()
		a.refreshHerdrState()
	}
}

func (a *localTerm) scheduleMaintenance() {
	a.workspace.maintenance = time.AfterFunc(5*time.Second, func() {
		a.update(func() {
			if a.workspace.maintenance == nil {
				return
			}
			for _, s := range a.workspace.tabs {
				if s != a.workspace.active {
					for _, term := range s.allTerminals() {
						term.MaintainBackground()
					}
				}
			}
			a.saveHerdrWorkspace()
			a.scheduleMaintenance()
		})
	})
}
func (a *localTerm) closeSessions() {
	if a.workspace.sessionsClosed {
		return
	}
	a.workspace.sessionsClosed = true
	a.saveGeneralWorkspaceNow()
	if a.workspace.maintenance != nil {
		a.workspace.maintenance.Stop()
		a.workspace.maintenance = nil
	}
	if len(a.workspace.tabs) > 0 {
		a.saveHerdrWorkspace()
	}
	a.stopHerdrPolling()
	if err := a.flushPersistence(); err != nil {
		log.Printf("flush persistence: %v", err)
	}
	for _, tab := range a.workspace.tabs {
		tab.close()
	}
	a.workspace.tabs, a.workspace.active = nil, nil
	a.masterCleanup.Wait()
}

func (s *session) close() {
	if s.searchTimer != nil {
		s.searchTimer.Stop()
	}
	if s.preview != nil {
		s.preview.cancel()
		s.preview = nil
	}
	if s.files != nil {
		s.files.close()
	}
	if s.rootPane != nil {
		for _, leaf := range s.rootPane.leaves() {
			if leaf.dropUpload != nil {
				leaf.dropUpload.cancelUpload()
				leaf.dropUpload = nil
			}
			if leaf.files != nil {
				leaf.files.close()
			}
		}
	}
	closed := make(map[*terminal.Terminal]bool)
	for _, term := range s.allTerminals() {
		if term == nil || closed[term] {
			continue
		}
		closed[term] = true
		if err := term.Close(); err != nil {
			log.Printf("关闭终端 %q：%v", s.name, err)
		}
	}
	s.term = nil
	s.rootPane = nil
	s.activePane = nil
	if s.releaseMaster != nil {
		s.releaseMaster()
		s.releaseMaster = nil
	}
}

func (a *localTerm) launch(e store.Entry) {
	a.launchSession(e, nil)
}

func (a *localTerm) launchSession(e store.Entry, files *fileSession) {
	launch := a.terminalLaunch()
	theme := launch.theme
	name := e.Name
	if files != nil {
		name = "SFTP · " + name
		files.entryID = e.ID
		files.launchEntry = e
	}
	rootLeaf := newLeafPane(e, nil)
	rootLeaf.initialSize = a.estimatedGrid()
	s := &session{
		entryID:     e.ID,
		name:        name,
		kind:        e.Kind,
		launchEntry: e,
		files:       files,
		rootPane:    rootLeaf,
		activePane:  rootLeaf,
	}
	if e.Kind == store.Host && (runtime.GOOS != "windows" || files != nil) {
		var err error
		s.master, s.releaseMaster, err = a.acquireMaster(e)
		if err != nil {
			if files != nil {
				files.cancel()
			}
			a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.formatError(err))
			return
		}
		if files != nil {
			files.socket = s.master.socket
		}
	}
	a.workspace.tabs = append(a.workspace.tabs, s)
	a.activate(s)
	if e.ID != "" {
		a.recordRecentConnection(e.ID)
	}
	a.runTask(func() func() {
		var term *terminal.Terminal
		var info herdr.TerminalInfo
		var err error
		if files == nil {
			term, info, err = a.newTerminalFor(e, s, rootLeaf, launch)
		} else {
			term, err = terminal.New(terminal.Options{Theme: theme, Font: launch.font, Command: e.SFTPMasterCommand(files.socket)})
		}
		return func() {
			rootLeaf.herdrAddress, rootLeaf.createdMS = info.Address, info.CreatedMS
			s.term = term
			rootLeaf.term = term
			if !slices.Contains(a.workspace.tabs, s) {
				s.close()
				return
			}
			if err != nil {
				a.closeTab(s)
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					fmt.Sprintf(a.tr("无法打开 %s：%s", "Could not open %s: %s"), name, a.formatError(err)))
				return
			}
			a.applyTerminalPrefsTo(term, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
			if files != nil {
				a.connectFiles(s, e.Host)
			} else if a.workspace.active == s && !a.hasOpenModal() {
				a.focusActiveTerminal()
			}
		}
	})
}

const (
	viewModeSidebar  = "sidebar"
	viewModeProjects = "projects"
	viewModeMinimal  = "minimal"
)

var workspaceViewModes = [...]struct {
	id     store.ViewMode
	zh, en string
}{
	{viewModeSidebar, "侧栏视图", "Sidebar View"},
	{viewModeProjects, "项目视图", "Project View"},
	{viewModeMinimal, "极简模式", "Minimal Mode"},
}

func (a *localTerm) currentViewMode() store.ViewMode {
	switch a.settings.prefs.ViewMode {
	case viewModeMinimal, viewModeProjects:
		return a.settings.prefs.ViewMode
	}
	return viewModeSidebar
}

func (a *localTerm) restoreViewMode() {
	if a.settings.prefs.ViewMode == "" && a.settings.state.ProjectView {
		a.settings.prefs.ViewMode = viewModeProjects
	}
	if a.settings.prefs.ViewMode == viewModeProjects {
		a.syncProject()
	}
}

func (a *localTerm) setViewMode(mode store.ViewMode) {
	if a.settings.prefs.ViewMode != mode {
		next := a.settings.prefs
		next.ViewMode = mode
		if a.settings.path != "" {
			if err := a.savePreferencesNow(next); err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.formatError(err))
				return
			}
		}
	}
	a.applyViewMode(mode)
}

func (a *localTerm) applyViewMode(mode store.ViewMode) {
	a.settings.prefs.ViewMode = mode
	if mode == viewModeSidebar {
		a.workspace.sidebarHidden = false
	}
	if a.settings.prefs.ViewMode == viewModeProjects {
		a.syncProject()
	} else if a.workspace.active == nil && len(a.workspace.tabs) > 0 {
		a.activate(a.workspace.tabs[len(a.workspace.tabs)-1])
	}
	a.workspace.focusTab = a.workspace.active != nil
	a.persistWorkspaceView()
	a.syncViewMenu()
}

func (a *localTerm) cycleViewMode() {
	switch a.currentViewMode() {
	case viewModeSidebar:
		a.setViewMode(viewModeProjects)
	case viewModeProjects:
		a.setViewMode(viewModeMinimal)
	case viewModeMinimal:
		a.setViewMode(viewModeSidebar)
	}
}

func (a *localTerm) openDefaultTerminal(c *ui.Context) {
	if a.settings.prefs.ViewMode == viewModeProjects {
		if project := a.tree.byID(a.workspace.projectID); project.Kind == store.Local || project.Kind == store.Host {
			a.launch(project)
			return
		}
	}
	a.openLocal(c)
}

func (a *localTerm) entryActiveSessionCount(id string) int {
	if id == "" {
		return 0
	}
	count := 0
	for _, s := range a.workspace.tabs {
		if s != nil && s.entryID == id {
			count++
		}
	}
	return count
}

func (a *localTerm) openLocal(c *ui.Context) {
	e := a.selectedEntry()
	if a.settings.prefs.ViewMode != viewModeProjects && a.settings.prefs.ViewMode != viewModeMinimal && e.Kind == store.Local && store.CheckDirectory(e.Path) == nil {
		e.StartupCommand = ""
		a.launch(e)
		return
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		c.Toast(a.tr("无法获取用户主目录：", "Could not find your home directory: ") + a.formatError(err))
		return
	}
	a.launch(store.Entry{Kind: store.Local, Name: a.tr("本地终端", "Local terminal"), Path: dir})
}

func (a *localTerm) toggleSidebar() {
	if a.currentViewMode() != viewModeSidebar {
		a.setViewMode(viewModeSidebar)
		return
	}
	a.workspace.sidebarHidden = !a.workspace.sidebarHidden
	a.workspace.focusTab = a.workspace.active != nil
	a.persistWorkspaceView()
}

func (a *localTerm) ensureSSHIdentities() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	if a.probes.sshIdentitiesLoaded && a.probes.sshIdentitiesHome == home {
		return
	}
	if a.probes.sshIdentitiesLoading && a.probes.sshIdentitiesHome == home {
		return
	}
	a.loadSSHIdentitiesAsync(home)
}

func (a *localTerm) refreshSSHIdentities() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	if a.probes.sshIdentitiesLoading && a.probes.sshIdentitiesHome == home {
		return
	}
	a.loadSSHIdentitiesAsync(home)
}

func (a *localTerm) loadSSHIdentitiesAsync(home string) {
	a.probes.sshIdentitiesLoading = true
	a.probes.sshIdentitiesHome = home
	a.runTask(func() func() {
		names := sysenv.SSHIdentityNamesForHome(home)
		return func() {
			a.probes.sshIdentitiesLoading = false
			a.probes.sshIdentitiesLoaded = true
			a.probes.sshIdentitiesHome = home
			a.probes.sshIdentities = names
		}
	})
}

func (a *localTerm) refreshSSHIdentitiesSync() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return a.probes.sshIdentities
	}
	names := sysenv.SSHIdentityNamesForHome(home)
	a.probes.sshIdentitiesLoading = false
	a.probes.sshIdentitiesLoaded = true
	a.probes.sshIdentitiesHome = home
	a.probes.sshIdentities = names
	return names
}

func (a *localTerm) openDirectory(c *ui.Context, dir string) {
	if !filepath.IsAbs(dir) {
		if c != nil {
			c.Toast(a.tr("无法获取当前工作目录", "Could not get the current working directory"))
		}
		return
	}
	openFn := a.openLocalPath
	if openFn == nil {
		openFn = sysenv.OpenLocalPath
	}
	a.runTask(func() func() {
		err := openFn(dir, 0, 0)
		return func() {
			if err != nil {
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("无法打开本地目录：", "Could not open local directory: ")+a.formatError(err))
			}
		}
	})
}

func (a *localTerm) openSSHDir(form *editor) {
	home, err := os.UserHomeDir()
	if err != nil {
		if form != nil {
			form.error = a.tr("无法定位用户目录：", "Could not locate the home directory: ") + a.formatError(err)
		}
		return
	}
	dir := filepath.Join(home, ".ssh")
	openFn := a.openLocalPath
	if openFn == nil {
		openFn = sysenv.OpenLocalPath
	}
	a.runTask(func() func() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return func() {
				if form != nil {
					form.error = a.tr("无法创建密钥目录：", "Could not create the SSH key directory: ") + a.formatError(err)
				}
			}
		}
		err := openFn(dir, 0, 0)
		return func() {
			if form == nil {
				return
			}
			if err != nil {
				form.error = a.tr("无法打开密钥目录：", "Could not open the SSH key directory: ") + a.formatError(err)
				return
			}
			form.error = ""
		}
	})
}

func (a *localTerm) persistWorkspaceView() {
	if a.settings.statePath != "" {
		next := a.settings.state.Clone()
		next.SidebarWidth = a.workspace.sidebar
		next.SidebarHidden = a.workspace.sidebarHidden

		next.ProjectID = a.workspace.projectID
		a.saveAppStateAsync(nil, next)
	}
}
