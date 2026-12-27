package main

import (
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

const (
	githubRepo        = "dingxyang/Hostern"
	githubReleasesURL = "https://github.com/dingxyang/Hostern/releases"
)

type updaterBridge struct {
	enabled               func() bool
	appVersion            func() string
	automaticChecks       func() bool
	setAutomaticChecks    func(bool)
	automaticDownloads    func() bool
	setAutomaticDownloads func(bool)
	lastCheck             func() time.Time
	availableVersion      func() string
	checkForUpdates       func()
	onChange              func(func()) func()
	onInstalled           func(func()) func()
	relaunch              func()
	openExternal          func(string) error
}

func defaultUpdaterBridge() *updaterBridge {
	return &updaterBridge{
		enabled:               mygo.Updater.Enabled,
		appVersion:            mygo.App.Version,
		automaticChecks:       updater.AutomaticChecks,
		setAutomaticChecks:    updater.SetAutomaticChecks,
		automaticDownloads:    updater.AutomaticDownloads,
		setAutomaticDownloads: updater.SetAutomaticDownloads,
		lastCheck:             updater.LastCheck,
		availableVersion:      updater.AvailableVersion,
		checkForUpdates:       updater.CheckForUpdates,
		onChange:              updater.OnChange,
		onInstalled:           updater.OnInstalled,
		relaunch:              func() { mygo.App.Relaunch() },
		openExternal:          mygo.Shell.OpenExternal,
	}
}

type updateState struct {
	bridge             *updaterBridge
	enabled            bool
	currentVersion     string
	automaticChecks    bool
	automaticDownloads bool
	lastCheck          time.Time
	availableVersion   string
	installed          bool
	unsubChange        func()
	unsubInstalled     func()
}

func (a *localTerm) initUpdates() {
	if a.updates.bridge == nil {
		a.updates.bridge = defaultUpdaterBridge()
	}
	b := a.updates.bridge
	a.syncUpdateState()
	if b.onChange != nil {
		if a.updates.unsubChange != nil {
			a.updates.unsubChange()
		}
		a.updates.unsubChange = b.onChange(func() {
			apply := func() {
				a.syncUpdateState()
			}
			if a.update != nil {
				a.update(apply)
			} else {
				apply()
			}
		})
	}
	if b.onInstalled != nil {
		if a.updates.unsubInstalled != nil {
			a.updates.unsubInstalled()
		}
		a.updates.unsubInstalled = b.onInstalled(func() {
			apply := func() {
				a.updates.installed = true
				a.syncUpdateState()
				a.workspace.terminalErrors = append(a.workspace.terminalErrors,
					a.tr("新版本已下载完成，重启 Hostern 后生效", "Update downloaded; restart Hostern to apply"))
			}
			if a.update != nil {
				a.update(apply)
			} else {
				apply()
			}
		})
	}
}

func (a *localTerm) syncUpdateState() {
	b := a.updates.bridge
	if b == nil {
		return
	}
	if b.enabled != nil {
		a.updates.enabled = b.enabled()
	}
	if b.appVersion != nil {
		a.updates.currentVersion = strings.TrimSpace(b.appVersion())
	}
	if b.automaticChecks != nil {
		a.updates.automaticChecks = b.automaticChecks()
	}
	if b.automaticDownloads != nil {
		a.updates.automaticDownloads = b.automaticDownloads()
	}
	if b.lastCheck != nil {
		a.updates.lastCheck = b.lastCheck()
	}
	if b.availableVersion != nil {
		a.updates.availableVersion = strings.TrimSpace(b.availableVersion())
	}
}

func (a *localTerm) setAutomaticChecks(on bool) {
	a.updates.automaticChecks = on
	if b := a.updates.bridge; b != nil && b.setAutomaticChecks != nil {
		b.setAutomaticChecks(on)
	}
}

func (a *localTerm) setAutomaticDownloads(on bool) {
	a.updates.automaticDownloads = on
	if b := a.updates.bridge; b != nil && b.setAutomaticDownloads != nil {
		b.setAutomaticDownloads(on)
	}
}

func (a *localTerm) checkForUpdates() {
	if b := a.updates.bridge; b != nil && b.checkForUpdates != nil {
		b.checkForUpdates()
	}
}

func (a *localTerm) relaunchForUpdate() {
	_ = a.flushPersistence()
	if b := a.updates.bridge; b != nil && b.relaunch != nil {
		b.relaunch()
	}
}

func (a *localTerm) openGitHubReleases() {
	if b := a.updates.bridge; b != nil && b.openExternal != nil {
		go func() {
			_ = b.openExternal(githubReleasesURL)
		}()
	}
}

func (a *localTerm) applyAppLocale(lang string) {
	if a.win == nil {
		return
	}
	if lang != "en" {
		lang = "zh-Hans"
	}
	mygo.App.SetLocale(lang)
	a.installAppMenu()
}

func (a *localTerm) installAppMenu() {
	if runtime.GOOS != "darwin" {
		return
	}
	a.appMenu = a.buildAppMenu(updater.MenuItem())
	mygo.App.SetMenu(a.appMenu)
}

func (a *localTerm) buildAppMenu(updateItem *mygo.MenuItem) *mygo.Menu {
	runUI := func(fn func()) {
		if a.update != nil {
			a.update(func() {
				if !a.hasOpenModal() {
					fn()
				}
			})
			return
		}
		if !a.hasOpenModal() {
			fn()
		}
	}

	closeWindow := &mygo.MenuItem{Role: mygo.RoleClose}
	fileItems := []*mygo.MenuItem{
		{
			Label: a.tr("新建本地终端", "New Local Terminal"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.openDefaultTerminal(nil) }) },
		},
		{
			Label: a.tr("本地文件管理", "Local File Manager"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.launchLocalFiles("", "") }) },
		},
		mygo.Separator(),
		{
			Label: a.tr("向右分屏", "Split Right"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.splitActiveTab(splitHorizontal) }) },
		},
		{
			Label: a.tr("向下分屏", "Split Down"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.splitActiveTab(splitVertical) }) },
		},
		mygo.Separator(),
		{
			Label: a.tr("从 ~/.ssh/config 导入…", "Import from ~/.ssh/config…"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(a.openSSHConfigImport) },
		},
		mygo.Separator(),
		closeWindow,
	}

	viewItems := make([]*mygo.MenuItem, 0, len(workspaceViewModes)+12)
	for _, mode := range workspaceViewModes {
		targetMode := mode.id
		viewItems = append(viewItems, &mygo.MenuItem{
			ID: "view-mode-" + string(targetMode), Label: a.tr(mode.zh, mode.en), Type: mygo.MenuItemRadio,
			Checked: a.currentViewMode() == targetMode,
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				change := func() {
					if a.hasOpenModal() {
						a.syncViewMenu()
						return
					}
					a.setViewMode(targetMode)
				}
				if a.update != nil {
					a.update(change)
				} else {
					change()
				}
			},
		})
	}
	viewItems = append(viewItems,
		mygo.Separator(),
		&mygo.MenuItem{
			Label: a.tr("快速启动器…", "Command Palette…"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(a.openCommandPalette) },
		},
		&mygo.MenuItem{
			Label: a.tr("在终端中查找…", "Find in Terminal…"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(a.openTerminalSearch) },
		},
		&mygo.MenuItem{
			Label: a.tr("后台终端 (herdr-core)…", "Background Terminals (herdr-core)…"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(a.openHerdrModal) },
		},
		mygo.Separator(),
		&mygo.MenuItem{
			Label: a.tr("放大终端字号", "Zoom In Terminal"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.zoomActiveTerminal(1) }) },
		},
		&mygo.MenuItem{
			Label: a.tr("缩小终端字号", "Zoom Out Terminal"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.zoomActiveTerminal(-1) }) },
		},
		&mygo.MenuItem{
			Label: a.tr("实际终端字号", "Actual Terminal Size"),
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(func() { a.zoomActiveTerminal(0) }) },
		},
		mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleToggleFullScreen},
	)
	if mygo.App.Name() == "Hostern Dev" {
		viewItems = append(viewItems,
			mygo.Separator(),
			&mygo.MenuItem{Role: mygo.RoleToggleDevTools},
		)
	}
	prefsItem := &mygo.MenuItem{
		Label: a.tr("设置…", "Settings…"),
		Click: func(_ *mygo.MenuItem, _ *mygo.Window) { runUI(a.openSettings) },
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Hostern", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updateItem,
			mygo.Separator(),
			prefsItem,
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu, Submenu: fileItems},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu, Submenu: viewItems},
		{Role: mygo.RoleWindowMenu},
	})
	// MyGo fills in the Close role's default accelerator when building the
	// menu. Clear it so the native menu leaves Cmd+W to the tab/pane shortcut.
	closeWindow.SetAccelerator("")
	return menu
}

func (a *localTerm) syncViewMenu() {
	if a.appMenu == nil {
		return
	}
	item := a.appMenu.ItemByID("view-mode-" + string(a.currentViewMode()))
	if !item.IsChecked() {
		item.SetChecked(true)
	}
}

func formatVersionLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "dev"
	}
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		return v
	}
	return "v" + v
}

func (a *localTerm) formatLastCheck(t time.Time) string {
	if t.IsZero() {
		return a.tr("尚未检查", "Never checked")
	}
	return t.Local().Format("2006-01-02 15:04")
}

func (a *localTerm) hasPendingUpdate() bool {
	return a.updates.installed || a.updates.availableVersion != ""
}

func (a *localTerm) settingsUpdates(c *ui.Context) {
	theme := c.Theme()
	currentVer := formatVersionLabel(a.updates.currentVersion)

	settingsSection(c, a.tr("版本与状态", "Version & status"), func() {
		ui.Row(c).MinHeight(56).Padding(10, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "Hostern "+currentVer).FontSize(interfaceTextSize(c, 14)).Bold()
					if a.updates.installed {
						ui.Text(c, a.tr("已就绪，重启后生效", "Ready to restart")).
							FontSize(interfaceTextSize(c, 12)).Bold().TextColor(theme.Accent)
					} else if a.updates.availableVersion != "" {
						ui.Text(c, a.tr("发现新版本 ", "New version ")+formatVersionLabel(a.updates.availableVersion)).
							FontSize(interfaceTextSize(c, 12)).Bold().TextColor(theme.Accent)
					}
				})
				statusText := a.tr("上次检查：", "Last checked: ") + a.formatLastCheck(a.updates.lastCheck)
				if !a.updates.enabled {
					statusText = a.tr(
						"当前为开发或本地签名构建，无法自动更新；请从 GitHub Releases 下载正式版。",
						"Auto-updates are unavailable in development or local builds; download a release from GitHub Releases.",
					)
				}
				ui.Text(c, statusText).FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			if a.updates.installed {
				ui.PrimaryButton(c, a.tr("立即重启", "Restart Now")).OnClick(a.relaunchForUpdate)
			} else if a.updates.availableVersion != "" {
				ui.PrimaryButton(c, a.tr("查看更新…", "View Update…")).OnClick(a.checkForUpdates)
			} else {
				ui.Button(c, a.tr("检查更新", "Check for Updates")).OnClick(a.checkForUpdates)
			}
		})
		settingsDivider(c)
		ui.Row(c).MinHeight(46).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, a.tr("更新来源", "Update source"))
				ui.Text(c, "GitHub Releases · "+githubRepo).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			ui.Button(c, a.tr("打开发布页", "Open Releases")).OnClick(a.openGitHubReleases)
		})
	})

	settingsSection(c, a.tr("自动更新", "Automatic updates"), func() {
		ui.Row(c).MinHeight(50).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, a.tr("自动检查更新", "Automatically check for updates"))
				ui.Text(c, a.tr("启动后及每日在后台检查 GitHub 新版本", "Check GitHub for new releases after launch and daily in the background")).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			autoCheck := a.updates.automaticChecks
			ui.Checkbox(c.Key("auto-check"), &autoCheck, a.tr("启用", "Enable")).Label(a.tr("启用自动检查更新", "Enable automatic update checks"))
			if autoCheck != a.updates.automaticChecks {
				a.setAutomaticChecks(autoCheck)
			}
		})
		settingsDivider(c)
		ui.Row(c).MinHeight(50).Padding(8, 14).AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, a.tr("自动下载并安装更新", "Automatically download and install updates"))
				ui.Text(c, a.tr("后台发现新版本时静默下载，下次启动生效", "Download updates silently in the background and apply on next launch")).
					FontSize(interfaceTextSize(c, 12)).TextColor(theme.TextMuted)
			})
			autoDownload := a.updates.automaticDownloads
			ui.Checkbox(c.Key("auto-download"), &autoDownload, a.tr("启用", "Enable")).Label(a.tr("启用自动下载并安装更新", "Enable automatic update downloads"))
			if autoDownload != a.updates.automaticDownloads {
				a.setAutomaticDownloads(autoDownload)
			}
		})
	})
}
