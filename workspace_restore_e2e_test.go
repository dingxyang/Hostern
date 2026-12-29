//go:build e2e

package main

import (
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func TestRestorePartialPaneFailure(t *testing.T) {
	requirePTY(t)
	t.Setenv("SHELL", "/bin/sh")
	app := &localTerm{tree: newTestTreeState(t, t.TempDir()+"/connections.json")}
	t.Cleanup(app.closeSessions)
	app.settings.state.SavedSession = []store.SavedTabSnapshot{{Name: "split", Root: &store.SavedPaneSnapshot{
		Axis: "horizontal", Size: 400,
		// An invalid name passes snapshot resolution but fails terminal creation.
		First:  &store.SavedPaneSnapshot{Kind: store.Local, Name: "bad\nname", Path: t.TempDir()},
		Second: &store.SavedPaneSnapshot{Kind: store.Local, Name: "ok", Path: t.TempDir()},
	}}}
	if !app.restoreGeneralWorkspace() {
		t.Fatal("missing restored tab")
	}
	s := app.workspace.active
	failed, good := s.rootPane.first, s.rootPane.second
	term := good.term
	view := ui.NewTester(app.view, 1100, 600)
	if term == nil || failed.startError == "" || !view.HasText("终端启动失败") || view.HasText("正在启动终端…") {
		t.Fatal("expected one running pane and one inline error")
	}
	failed.startError = "previous failure"
	click(t, view, "重试")
	view.Frame()
	if failed.startError == "" || failed.startError == "previous failure" || good.term != term {
		t.Fatal("retry should preserve the running pane")
	}
	click(t, view, "关闭分屏")
	view.Frame()
	if s.rootPane != good || s.term != term || view.HasText("终端启动失败") {
		t.Fatal("closing failed pane should leave the running terminal active")
	}
	term.Send([]byte("printf '\\033]0;still-running\\007'\n"))
	deadline := time.Now().Add(5 * time.Second)
	for term.Title() != "still-running" {
		if time.Now().After(deadline) {
			t.Fatal("remaining shell did not respond")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
