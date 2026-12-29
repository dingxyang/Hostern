package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func TestProxySettingsUI(t *testing.T) {
	dir := t.TempDir()
	app := &localTerm{workspace: workspaceState{sidebar: 270}, tree: newTestTreeState(t, filepath.Join(dir, "connections.json")), settings: settingsState{path: filepath.Join(dir, "settings.json"), statePath: filepath.Join(dir, "state.json")}}
	view := ui.NewTester(app.view, 720, 530)
	click(t, view, "设置")
	click(t, view, "网络代理")
	click(t, view, "默认启用代理")
	if !app.settingsDirty() {
		t.Fatal("toggle not tracked")
	}
	click(t, view, "保存")
	if !app.settings.open || app.settings.err == "" {
		t.Fatal("accepted missing address")
	}
	app.settings.draft.ProxyURL = " http://127.0.0.1:7890 "
	app.settings.draft.NoProxy = "localhost"
	app.saveSettings()
	p, err := store.LoadPreferences(app.settings.path, defaultInterfaceSizeString())
	if err != nil || !p.ProxyEnabled || p.ProxyURL != "http://127.0.0.1:7890" || p.NoProxy != "localhost" {
		t.Fatal("proxy settings not saved")
	}
}

func TestProxyOverrides(t *testing.T) {
	e := store.Entry{Kind: store.Local}
	p := store.Preferences{ProxyEnabled: true, ProxyURL: "http://127.0.0.1:7890", NoProxy: "localhost"}
	env := func() map[string]string { return herdrRunEnv(localProxyEnv(resolveProxy(e, p, false))) }
	if env()["HTTP_PROXY"] != p.ProxyURL || env()["no_proxy"] != p.NoProxy {
		t.Fatal("missing defaults")
	}
	e.ProxyDisabled = true
	if v, ok := env()["https_proxy"]; !ok || v != "" {
		t.Fatal("did not clear inherited proxy")
	}
	p.ProxyEnabled = false
	if !strings.Contains(enableProxyCommand(resolveProxy(e, p, true)), "ALL_PROXY="+p.ProxyURL) {
		t.Fatal("manual enable failed")
	}
	e.ProxyDisabled = false
	e.ProxyURL = "socks5h://127.0.0.1:1080"
	if env()["http_proxy"] != e.ProxyURL {
		t.Fatal("connection override ignored")
	}
	e.ProxyURL = "http://example@localhost"
	if enableProxyCommand(e) != "" {
		t.Fatal("pasted userinfo")
	}
	e.ProxyURL = p.ProxyURL
	e.NoProxy = "localhost\nexit"
	if enableProxyCommand(e) != "" {
		t.Fatal("pasted multiline command")
	}
}
