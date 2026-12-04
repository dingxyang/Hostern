package main

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestAppMenuLeavesCloseShortcutToTerminal(t *testing.T) {
	menu := (&localTerm{}).buildAppMenu(&mygo.MenuItem{Label: "Check for Updates"})
	items := menu.Items()
	file := slices.IndexFunc(items, func(item *mygo.MenuItem) bool {
		return item.Role == mygo.RoleFileMenu
	})
	if file < 0 {
		t.Fatal("File menu is missing")
	}
	submenu := items[file].Submenu
	index := slices.IndexFunc(submenu, func(item *mygo.MenuItem) bool {
		return item.Role == mygo.RoleClose
	})
	if index < 0 {
		t.Fatal("Close Window is missing from the File menu")
	}
	if shortcut := submenu[index].Accelerator; shortcut != "" {
		t.Fatalf("Close Window accelerator = %q, want empty", shortcut)
	}
}

func TestViewMenuSelectsWorkspaceMode(t *testing.T) {
	app := &localTerm{}
	app.appMenu = app.buildAppMenu(&mygo.MenuItem{Label: "Check for Updates"})
	items := app.appMenu.Items()
	index := slices.IndexFunc(items, func(item *mygo.MenuItem) bool { return item.Role == mygo.RoleViewMenu })
	if index < 0 {
		t.Fatal("View menu is missing")
	}
	for _, mode := range workspaceViewModes {
		if !slices.ContainsFunc(items[index].Submenu, func(item *mygo.MenuItem) bool { return item.ID == "view-mode-"+mode.id }) {
			t.Fatalf("View menu is missing %s", mode.id)
		}
	}
	for _, mode := range workspaceViewModes {
		item := app.appMenu.ItemByID("view-mode-" + mode.id)
		item.Click(item, nil)
		if app.currentViewMode() != mode.id || !item.IsChecked() {
			t.Fatalf("View menu did not select %s", mode.id)
		}
		for _, other := range workspaceViewModes {
			if other.id != mode.id && app.appMenu.ItemByID("view-mode-"+other.id).IsChecked() {
				t.Fatalf("View menu kept %s checked after selecting %s", other.id, mode.id)
			}
		}
	}
}

func TestFormatVersionLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "dev"},
		{"   ", "dev"},
		{"0.1.0", "v0.1.0"},
		{"v0.2.0", "v0.2.0"},
		{"V1.0.0-beta.1", "V1.0.0-beta.1"},
	}
	for _, tc := range cases {
		if got := formatVersionLabel(tc.in); got != tc.want {
			t.Errorf("formatVersionLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestUpdatesBridgeLifecycleAndUI(t *testing.T) {
	var (
		autoChecks    = true
		autoDownloads = false
		prereleases   = false
		available     = ""
		lastCheck     = time.Date(2026, 12, 2, 10, 30, 0, 0, time.Local)
		checkCalls    = 0
		relaunchCalls = 0
		onChangeFn    func()
		onInstalledFn func()
	)

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json")),
		settings: settingsState{
			path:  settingsPath,
			prefs: store.Preferences{Language: "zh-Hans"}.WithDefaults(defaultInterfaceSizeString()),
		},
		workspace: workspaceState{sidebar: 270},
		updates: updateState{
			bridge: &updaterBridge{
				enabled:               func() bool { return true },
				appVersion:            func() string { return "0.1.0" },
				automaticChecks:       func() bool { return autoChecks },
				setAutomaticChecks:    func(v bool) { autoChecks = v },
				automaticDownloads:    func() bool { return autoDownloads },
				setAutomaticDownloads: func(v bool) { autoDownloads = v },
				setPrereleases:        func(v bool) { prereleases = v },
				lastCheck:             func() time.Time { return lastCheck },
				availableVersion:      func() string { return available },
				checkForUpdates:       func() { checkCalls++ },
				onChange:              func(fn func()) func() { onChangeFn = fn; return func() { onChangeFn = nil } },
				onInstalled:           func(fn func()) func() { onInstalledFn = fn; return func() { onInstalledFn = nil } },
				relaunch:              func() { relaunchCalls++ },
			},
		},
	}
	app.initUpdates()

	if !app.updates.enabled || app.updates.currentVersion != "0.1.0" || !app.updates.automaticChecks {
		t.Fatalf("unexpected initial update state: %+v", app.updates)
	}
	if prereleases {
		t.Fatal("expected prereleases false initially")
	}

	view := ui.NewTester(app.view, 920, 620)
	// Open Settings and navigate to the Updates tab.
	click(t, view, "设置")
	click(t, view, "更新")

	texts := view.Texts()
	if !slices.Contains(texts, "Hostern v0.1.0") {
		t.Fatalf("expected version label in settings updates tab, got %v", texts)
	}

	// Trigger manual check for updates.
	click(t, view, "检查更新")
	if checkCalls != 1 {
		t.Fatalf("checkForUpdates calls = %d, want 1", checkCalls)
	}

	// Toggle automatic check, automatic download, and prereleases.
	click(t, view, "启用自动检查更新")
	if autoChecks {
		t.Fatal("expected autoChecks to be toggled off")
	}
	click(t, view, "启用自动下载并安装更新")
	if !autoDownloads {
		t.Fatal("expected autoDownloads to be toggled on")
	}
	click(t, view, "启用预发布版本通道")
	click(t, view, "保存")

	if !prereleases {
		t.Fatal("expected SetPrereleases(true) after saving settings")
	}
	loaded, err := store.LoadPreferences(settingsPath, defaultInterfaceSizeString())
	if err != nil {
		t.Fatalf("LoadPreferences: %v", err)
	}
	if !loaded.CheckPrereleases {
		t.Fatal("expected CheckPrereleases persisted in settings.json")
	}

	// Simulate background check discovering a new version.
	available = "0.2.0"
	if onChangeFn == nil {
		t.Fatal("expected OnChange callback registered")
	}
	onChangeFn()
	if app.updates.availableVersion != "0.2.0" {
		t.Fatalf("availableVersion = %q, want 0.2.0", app.updates.availableVersion)
	}

	// Sidebar bottom bar should show the update button.
	view.Move(0, 0)
	click(t, view, "更新 v0.2.0")
	if checkCalls != 2 {
		t.Fatalf("clicking sidebar update button should call checkForUpdates; calls = %d", checkCalls)
	}

	// Simulate update downloaded and staged for restart.
	if onInstalledFn == nil {
		t.Fatal("expected OnInstalled callback registered")
	}
	onInstalledFn()
	if !app.updates.installed {
		t.Fatal("expected updates.installed to be true after OnInstalled")
	}
	view.Move(0, 0)
	click(t, view, "重启更新")
	if relaunchCalls != 1 {
		t.Fatalf("clicking sidebar restart button should call relaunch; calls = %d", relaunchCalls)
	}
}

func TestPaletteIncludesUpdateActions(t *testing.T) {
	checkCalls := 0
	relaunchCalls := 0
	app := &localTerm{
		tree: newTestTreeState(t, filepath.Join(t.TempDir(), "connections.json")),
		settings: settingsState{
			prefs: store.Preferences{Language: "zh-Hans"}.WithDefaults(defaultInterfaceSizeString()),
		},
		updates: updateState{
			availableVersion: "0.3.0",
			bridge: &updaterBridge{
				checkForUpdates: func() { checkCalls++ },
				relaunch:        func() { relaunchCalls++ },
			},
		},
	}

	items := app.paletteItems("更新")
	idx := slices.IndexFunc(items, func(it paletteItem) bool { return it.id == "action:check-updates" })
	if idx < 0 {
		t.Fatalf("expected action:check-updates in palette items, got %+v", items)
	}
	if items[idx].subtitle != "发现新版本 v0.3.0" {
		t.Fatalf("unexpected subtitle %q", items[idx].subtitle)
	}
	items[idx].run(nil)
	if checkCalls != 1 {
		t.Fatalf("expected checkForUpdates called once, got %d", checkCalls)
	}

	app.updates.installed = true
	items = app.paletteItems("重启")
	idx = slices.IndexFunc(items, func(it paletteItem) bool { return it.id == "action:relaunch-update" })
	if idx < 0 {
		t.Fatalf("expected action:relaunch-update in palette items, got %+v", items)
	}
	items[idx].run(nil)
	if relaunchCalls != 1 {
		t.Fatalf("expected relaunch called once, got %d", relaunchCalls)
	}
}
