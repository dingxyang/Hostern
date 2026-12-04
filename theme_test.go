package main

import (
	"path/filepath"
	"testing"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func TestThemeStylePreview(t *testing.T) {
	app := &localTerm{
		settings:  settingsState{path: filepath.Join(t.TempDir(), "settings.json")},
		workspace: workspaceState{sidebar: 270},
	}
	view := ui.NewTester(app.view, 800, 530)

	view.Key(ui.Super, ui.KeyComma)
	click(t, view, "主题")
	click(t, view, "海蓝")
	if app.workspace.consoleTheme != &appearanceStyle("ocean").light.console {
		t.Fatal("theme was not previewed")
	}
	click(t, view, "取消")
	if app.workspace.consoleTheme != &lightPalette.console {
		t.Fatal("cancel did not restore the active theme")
	}

	view.Key(ui.Super, ui.KeyComma)
	click(t, view, "主题")
	click(t, view, "松林")
	click(t, view, "保存")
	p, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || p.ThemeStyle != "forest" {
		t.Fatalf("theme was not saved: %+v, %v", p, err)
	}
	view.SetDark(true)
	if app.workspace.consoleTheme != &appearanceStyle("forest").dark.console {
		t.Fatal("saved theme did not follow the system's dark appearance")
	}
}
