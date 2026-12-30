package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
)

func TestTabStatusCombinesOSC7501AndHerdr(t *testing.T) {
	app := &localTerm{}
	leaf1 := newLeafPane(store.Entry{Kind: store.Local, Name: "local"}, nil)
	leaf1.oscStatus = &terminal.ProgramStatus{State: "working", App: "claude", Title: "Running tests"}
	leaf2 := newLeafPane(store.Entry{Kind: store.Host, Name: "prod", Host: "prod.example"}, nil)
	leaf2.oscStatus = &terminal.ProgramStatus{State: "blocked", App: "terraform", Msg: "Approve apply?"}

	tab := &session{
		name:       "work",
		kind:       store.Local,
		rootPane:   &paneNode{id: "root", axis: splitHorizontal, first: leaf1, second: leaf2},
		activePane: leaf1,
	}

	// Works even when herdr-core is not connected.
	st := app.tabStatus(tab)
	if st == nil || st.State != "blocked" || st.Msg != "Approve apply?" {
		t.Fatalf("expected blocked OSC 7501 status, got %+v", st)
	}

	// Clearing blocked leaves working.
	leaf2.oscStatus = nil
	st = app.tabStatus(tab)
	if st == nil || st.State != "working" || st.Title != "Running tests" {
		t.Fatalf("expected working OSC 7501 status, got %+v", st)
	}

	// Error from herdr-core outranks working from OSC 7501.
	app.herdr.connected = true
	leaf1.herdrAddress = "t1"
	app.herdr.statuses = map[string]*herdr.Status{
		"t1": {State: "error", Msg: "build failed"},
	}
	st = app.tabStatus(tab)
	if st == nil || st.State != "error" || st.Msg != "build failed" {
		t.Fatalf("expected herdr error to outrank working, got %+v", st)
	}
}

func TestWorkspaceRestoreCarriesOSC7577Resume(t *testing.T) {
	dir := t.TempDir()
	app := &localTerm{}
	snap := &store.SavedPaneSnapshot{
		Kind:       store.Local,
		Name:       "demo",
		Path:       dir,
		ResumeArgv: []string{"claude", "--resume", "abc123"},
		ResumeCWD:  dir,
	}

	leaf := app.buildRestoredPaneTree(snap)
	if leaf == nil {
		t.Fatal("expected restored leaf pane")
	}
	if len(leaf.resumeArgv) != 3 || leaf.resumeArgv[0] != "claude" || leaf.resumeArgv[2] != "abc123" {
		t.Fatalf("unexpected resumeArgv: %+v", leaf.resumeArgv)
	}
	if leaf.resumeCWD != dir {
		t.Fatalf("unexpected resumeCWD: %q, want %q", leaf.resumeCWD, dir)
	}
}

func TestFormatDroppedPaths(t *testing.T) {
	got := formatDroppedPaths([]string{
		"/tmp/simple.txt",
		"/tmp/my file (1).png",
		"  ",
		"/tmp/it's.log",
	})
	want := "/tmp/simple.txt '/tmp/my file (1).png' '/tmp/it'\\''s.log'"
	if got != want {
		t.Fatalf("formatDroppedPaths = %q, want %q", got, want)
	}
}

func TestUploadPathsToLocationFilesDirsAndDedupe(t *testing.T) {
	srcA := t.TempDir()
	srcB := t.TempDir()
	dstDir := t.TempDir()

	fileA := filepath.Join(srcA, "report.txt")
	if err := os.WriteFile(fileA, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileB := filepath.Join(srcB, "report.txt")
	if err := os.WriteFile(fileB, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(srcA, "bundle")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested.txt"), []byte("nested"), 0o644); err != nil {
		t.Fatal(err)
	}

	target := sftpfs.Location{Dir: dstDir}
	var progressSeen bool
	uploaded, err := uploadPathsToLocation(context.Background(), target, []string{fileA, fileB, subDir}, func(name string, done, total int64) {
		progressSeen = true
	})
	if err != nil {
		t.Fatalf("uploadPathsToLocation failed: %v", err)
	}
	if !progressSeen {
		t.Fatal("expected progress callback to fire")
	}
	if len(uploaded) != 3 {
		t.Fatalf("got %d uploaded paths, want 3: %+v", len(uploaded), uploaded)
	}
	if uploaded[0] == uploaded[1] {
		t.Fatalf("expected colliding basenames to be deduplicated: %+v", uploaded)
	}
	for _, p := range uploaded {
		if !strings.HasPrefix(p, dstDir) {
			t.Fatalf("uploaded path %q outside target dir %q", p, dstDir)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("uploaded target %q missing: %v", p, err)
		}
	}
	nestedBytes, err := os.ReadFile(filepath.Join(dstDir, "bundle", "nested.txt"))
	if err != nil || string(nestedBytes) != "nested" {
		t.Fatalf("expected nested dir file uploaded, got %q, err=%v", string(nestedBytes), err)
	}

	// Verify canceled context aborts cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := uploadPathsToLocation(ctx, target, []string{fileA}, nil); err == nil {
		t.Fatal("expected error for canceled context")
	}
}
