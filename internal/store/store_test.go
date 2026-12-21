package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func assertTreeIndexConsistent(t *testing.T, tr *Tree) {
	t.Helper()
	entries := tr.Entries()
	if got, want := len(tr.byID), len(entries); got != want {
		t.Fatalf("byID len = %d, want %d", got, want)
	}
	if got, want := len(tr.indexByID), len(entries); got != want {
		t.Fatalf("indexByID len = %d, want %d", got, want)
	}
	for i, e := range entries {
		gotEntry, ok := tr.ByID(e.ID)
		if !ok || gotEntry != e {
			t.Fatalf("ByID(%q) = (%+v, %v), want (%+v, true)", e.ID, gotEntry, ok, e)
		}
		if gotIdx := tr.Index(e.ID); gotIdx != i {
			t.Fatalf("Index(%q) = %d, want %d", e.ID, gotIdx, i)
		}
	}
	if _, ok := tr.ByID("non-existent"); ok {
		t.Fatal("ByID(non-existent) returned true")
	}
	if got := tr.Index("non-existent"); got != -1 {
		t.Fatalf("Index(non-existent) = %d, want -1", got)
	}
}

func TestTreeLookupAndMutations(t *testing.T) {
	tr, err := NewTree([]Entry{
		{ID: "outer", Kind: Category, Name: "Outer"},
		{ID: "inner", Parent: "outer", Kind: Category, Name: "Inner"},
		{ID: "h1", Parent: "inner", Kind: Host, Name: "Host 1", Host: "h1"},
		{ID: "l1", Kind: Local, Name: "Local 1", Path: "/tmp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertTreeIndexConsistent(t, tr)

	// Upsert update existing
	if err := tr.Upsert(Entry{ID: "h1", Parent: "inner", Kind: Host, Name: "Host 1 Updated", Host: "h1"}); err != nil {
		t.Fatal(err)
	}
	assertTreeIndexConsistent(t, tr)
	if got, _ := tr.ByID("h1"); got.Name != "Host 1 Updated" {
		t.Fatalf("Upsert did not update existing entry: %+v", got)
	}

	// Upsert append new
	if err := tr.Upsert(Entry{ID: "h2", Kind: Host, Name: "Host 2", Host: "h2"}); err != nil {
		t.Fatal(err)
	}
	assertTreeIndexConsistent(t, tr)

	// Move cycle rejected
	if _, changed := tr.Move(Drop{Source: "outer", Target: "inner", Position: MoveInside}); changed {
		t.Fatal("Move allowed moving group into its descendant")
	}
	assertTreeIndexConsistent(t, tr)

	// Move h2 inside outer
	parent, changed := tr.Move(Drop{Source: "h2", Target: "outer", Position: MoveInside})
	if !changed || parent != "outer" {
		t.Fatalf("Move inside outer = (%q, %v), want (outer, true)", parent, changed)
	}
	assertTreeIndexConsistent(t, tr)
	if got, _ := tr.ByID("h2"); got.Parent != "outer" {
		t.Fatalf("moved entry parent = %q, want outer", got.Parent)
	}

	// Move l1 before outer
	parent, changed = tr.Move(Drop{Source: "l1", Target: "outer", Position: MoveBefore})
	if !changed || parent != "" || tr.Index("l1") != 0 {
		t.Fatalf("Move before outer = (%q, %v), idx=%d", parent, changed, tr.Index("l1"))
	}
	assertTreeIndexConsistent(t, tr)

	// Remove outer subtree (removes outer, inner, h1, h2; keeps l1)
	removed := tr.Remove("outer")
	if len(removed) != 4 || tr.Index("outer") != -1 || tr.Index("inner") != -1 || tr.Index("h1") != -1 || tr.Index("h2") != -1 {
		t.Fatalf("Remove(outer) removed=%v, remaining=%+v", removed, tr.Entries())
	}
	assertTreeIndexConsistent(t, tr)
	if entries := tr.Entries(); len(entries) != 1 || entries[0].ID != "l1" {
		t.Fatalf("remaining entries = %+v, want [l1]", entries)
	}
}

func TestTreeValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		entries []Entry
		want    ErrorCode
	}{
		{
			name:    "empty id",
			entries: []Entry{{ID: "", Kind: Category, Name: "A"}},
			want:    ErrTreeInvalidEntry,
		},
		{
			name:    "duplicate id",
			entries: []Entry{{ID: "a", Kind: Category, Name: "A"}, {ID: "a", Kind: Category, Name: "B"}},
			want:    ErrTreeInvalidEntry,
		},
		{
			name:    "unknown kind",
			entries: []Entry{{ID: "a", Kind: "other", Name: "A"}},
			want:    ErrTreeInvalidEntry,
		},
		{
			name:    "parent not category",
			entries: []Entry{{ID: "h", Kind: Host, Name: "H", Host: "example"}, {ID: "c", Parent: "h", Kind: Host, Name: "C", Host: "c"}},
			want:    ErrTreeInvalidGroup,
		},
		{
			name:    "parent cycle",
			entries: []Entry{{ID: "a", Parent: "b", Kind: Category, Name: "A"}, {ID: "b", Parent: "a", Kind: Category, Name: "B"}},
			want:    ErrTreeInvalidGroup,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewTree(tc.entries)
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Code != tc.want {
				t.Fatalf("NewTree error = %v, want code %q", err, tc.want)
			}
		})
	}
}

func TestEntryValidation(t *testing.T) {
	dir := t.TempDir()
	local, err := (Entry{Kind: Local, Name: "OK", Path: dir, StartupCommand: "pwd\r\n  ls"}).Validated()
	if err != nil || local.StartupCommand != "pwd\n  ls" {
		t.Fatalf("local startup command = %q, err = %v", local.StartupCommand, err)
	}

	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		entry Entry
		want  ErrorCode
	}{
		{"blank name", Entry{Kind: Category, Name: "   "}, ErrNameSingleLine},
		{"multiline name", Entry{Kind: Category, Name: "a\nb"}, ErrNameSingleLine},
		{"multiline project title", Entry{Kind: Category, Name: "a", ProjectTitle: "a\nb"}, ErrProjectTitleSingleLine},
		{"long project icon", Entry{Kind: Category, Name: "a", ProjectIcon: "1234567890123"}, ErrProjectIconInvalid},
		{"NUL in startup command", Entry{Kind: Host, Name: "a", Host: "h", StartupCommand: "a\nb\x00"}, ErrStartupCommandInvalid},
		{"relative key", Entry{Kind: Host, Name: "a", Host: "h", IdentityFile: "id_rsa"}, ErrIdentityFilePath},
		{"invalid host", Entry{Kind: Host, Name: "a", Host: "user@h"}, ErrSSHHostInvalid},
		{"invalid user", Entry{Kind: Host, Name: "a", Host: "h", User: "bad user"}, ErrSSHUserInvalid},
		{"invalid port", Entry{Kind: Host, Name: "a", Host: "h", Port: "70000"}, ErrSSHPortInvalid},
		{"relative dir", Entry{Kind: Local, Name: "a", Path: "rel"}, ErrDirNotAbs},
		{"missing dir", Entry{Kind: Local, Name: "a", Path: filepath.Join(dir, "missing")}, ErrDirAccess},
		{"not dir", Entry{Kind: Local, Name: "a", Path: file}, ErrNotDirectory},
		{"unknown kind", Entry{Kind: "bad", Name: "a"}, ErrUnknownEntryKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.entry.Validated()
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Code != tc.want {
				t.Fatalf("Validated() error = %v, want code %q", err, tc.want)
			}
		})
	}
}

func TestQuickCommandAndSingleLineValidation(t *testing.T) {
	if ValidSingleLine("line1\nline2") {
		t.Fatal("ValidSingleLine accepted newline")
	}
	if !ValidSingleLine("--model gpt-5") {
		t.Fatal("ValidSingleLine rejected valid single-line args")
	}
	if !ValidQuickCommand("git status\ngit diff\t--stat") {
		t.Fatal("ValidQuickCommand rejected valid multiline/tab command")
	}
	if got := NormalizeQuickCommand("echo 1\r\necho 2\recho 3"); got != "echo 1\necho 2\necho 3" {
		t.Fatalf("NormalizeQuickCommand = %q", got)
	}
	if got := NormalizeQuickCommandGroup("  GTSC\n\t部署  "); got != "GTSC部署" {
		t.Fatalf("NormalizeQuickCommandGroup = %q", got)
	}
	if ValidQuickCommand("   \n\t ") {
		t.Fatal("ValidQuickCommand accepted whitespace-only command")
	}
	if ValidQuickCommand("echo\x00bad") {
		t.Fatal("ValidQuickCommand accepted NUL control character")
	}
}

func TestAppStateMigrationAndPreferencesIsolation(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	statePath := filepath.Join(dir, "state.json")

	legacyJSON := `{
  "appearance": "dark",
  "language": "en",
  "terminalFont": "Menlo",
  "terminalFontSize": "14",
  "selectedConnection": "prod",
  "sftpFavorites": {
    "": [{"path": "/tmp"}],
    "prod": [{"path": "/var/log/app.log", "file": true}]
  },
  "quickCommands": [{"name": "Status", "command": "git status\npwd"}]
}`
	if err := os.WriteFile(settingsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	state, migrated, err := LoadAppState(statePath, settingsPath)
	if err != nil || !migrated {
		t.Fatalf("LoadAppState = (%+v, %v, %v), want migrated=true", state, migrated, err)
	}
	if state.SelectedConnection != "prod" || len(state.SFTPFavorites["prod"]) != 1 || !state.SFTPFavorites["prod"][0].File {
		t.Fatalf("migrated state mismatch: %+v", state)
	}
	if err := SaveAppState(statePath, state); err != nil {
		t.Fatal(err)
	}

	// Once state.json exists, legacy settings.json is not re-migrated.
	state.SelectedConnection = "staging"
	if err := SaveAppState(statePath, state); err != nil {
		t.Fatal(err)
	}
	reloaded, migrated, err := LoadAppState(statePath, settingsPath)
	if err != nil || migrated || reloaded.SelectedConnection != "staging" {
		t.Fatalf("second LoadAppState = (%+v, %v, %v)", reloaded, migrated, err)
	}

	prefs, err := LoadPreferences(settingsPath, "13")
	if err != nil {
		t.Fatal(err)
	}
	prefs.AgentPaths = map[string]string{"codex": "/opt/homebrew/bin/codex"}
	if err := SavePreferences(settingsPath, prefs); err != nil {
		t.Fatal(err)
	}
	loadedPrefs, err := LoadPreferences(settingsPath, "13")
	if err != nil || loadedPrefs.Language != "en" || loadedPrefs.AgentPaths["codex"] != "/opt/homebrew/bin/codex" ||
		!slices.Equal(loadedPrefs.QuickCommands, []QuickCommand{{Name: "Status", Command: "git status\npwd"}}) {
		t.Fatalf("loadedPrefs = %+v, err = %v", loadedPrefs, err)
	}
}

func TestAsyncSaverCoalesceAndFlush(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	var errs []error
	var mu sync.Mutex
	saver := NewAsyncSaver(path, 30*time.Millisecond, func(err error) {
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	})

	saver.Schedule(AppState{SelectedConnection: "first"})
	saver.Schedule(AppState{SelectedConnection: "second"})
	saver.Schedule(AppState{SelectedConnection: "third"})

	if err := saver.Flush(); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadAppState(path, "")
	if err != nil || loaded.SelectedConnection != "third" {
		t.Fatalf("after Flush, state = %+v, err = %v", loaded, err)
	}

	// Test SaveNow overrides pending debounced write.
	saver.Schedule(AppState{SelectedConnection: "stale"})
	if err := saver.SaveNow(AppState{SelectedConnection: "now"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	loaded, _, err = LoadAppState(path, "")
	if err != nil || loaded.SelectedConnection != "now" {
		t.Fatalf("stale timer overwrote SaveNow: %+v, err = %v", loaded, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(errs) > 0 {
		t.Fatalf("unexpected async save errors: %v", errs)
	}
}
