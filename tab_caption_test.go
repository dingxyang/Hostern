package main

import (
	"testing"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
)

func TestTabCaption(t *testing.T) {
	t.Setenv("HOME", "/home/example")
	leaf := func(path string) *paneNode {
		return newLeafPane(store.Entry{Kind: store.Local, Path: path}, &terminal.Terminal{})
	}
	left, right := leaf("/home/example"), leaf("/home/example/src")
	s := &session{kind: store.Local, name: "initial", rootPane: &paneNode{axis: splitHorizontal, first: left, second: right}, activePane: left}
	app := &localTerm{}
	check := func(title, tooltip string) {
		t.Helper()
		got, hint := app.tabCaption(s)
		if got != title || hint != tooltip {
			t.Fatal("unexpected tab title or tooltip")
		}
	}
	check("~", "/home/example")
	s.setActivePane(right)
	check("src", "/home/example/src")
	app.settings.prefs.TabTitleMode = store.TitleFixed
	check("initial", "/home/example/src")
	app.settings.prefs = store.Preferences{}
	s.manualTitle = true
	s.name = "custom"
	check("custom", "/home/example/src")
	s.kind = store.Host
	s.manualTitle = false
	check("custom", "custom")
	if (store.Preferences{AutoTitle: true}).WithDefaults("13").TabTitleMode != store.TitleShell {
		t.Fatal("legacy shell mode lost")
	}
}
