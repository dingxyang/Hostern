package sftpfs

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pkg/sftp"
)

func newTestSFTPPair(t *testing.T) (localDir, remoteDir string, client *sftp.Client) {
	t.Helper()
	localDir, remoteDir = t.TempDir(), t.TempDir()
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	server, err := sftp.NewServer(peer, sftp.WithServerWorkingDirectory(remoteDir))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(func() { _ = server.Close() })
	client, err = sftp.NewClientPipe(conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return localDir, remoteDir, client
}

func TestCopyFileUploadAndDownloadOverwrite(t *testing.T) {
	localDir, remoteDir, client := newTestSFTPPair(t)
	localLoc := Location{Dir: localDir}
	remoteLoc := Location{Client: client, Dir: remoteDir}
	ctx := context.Background()

	// Upload without conflict
	if err := os.WriteFile(filepath.Join(localDir, "up.txt"), []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(ctx, localLoc, remoteLoc, "up.txt", "up.txt", false); err != nil {
		t.Fatalf("initial upload failed: %v", err)
	}
	// Upload conflict overwrite=false
	if err := os.WriteFile(filepath.Join(localDir, "up.txt"), []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(ctx, localLoc, remoteLoc, "up.txt", "up.txt", false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("upload conflict overwrite=false error = %v, want os.ErrExist", err)
	}
	// Upload conflict overwrite=true
	if err := CopyFile(ctx, localLoc, remoteLoc, "up.txt", "up.txt", true); err != nil {
		t.Fatalf("upload overwrite failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(remoteDir, "up.txt"))
	if err != nil || string(got) != "v2" {
		t.Fatalf("remote up.txt = %q, err=%v", got, err)
	}

	// Download conflict overwrite=false (dst.Client == nil)
	if err := os.WriteFile(filepath.Join(remoteDir, "down.txt"), []byte("remote-v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(ctx, remoteLoc, localLoc, "down.txt", "down.txt", false); err != nil {
		t.Fatalf("initial download failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, "down.txt"), []byte("remote-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(ctx, remoteLoc, localLoc, "down.txt", "down.txt", false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("download conflict overwrite=false error = %v, want os.ErrExist", err)
	}
	got, err = os.ReadFile(filepath.Join(localDir, "down.txt"))
	if err != nil || string(got) != "remote-v1" {
		t.Fatalf("local down.txt changed on overwrite=false: %q, %v", got, err)
	}

	// Download conflict overwrite=true (dst.Client == nil must NOT panic, uses os.Rename)
	if err := CopyFile(ctx, remoteLoc, localLoc, "down.txt", "down.txt", true); err != nil {
		t.Fatalf("download overwrite=true failed: %v", err)
	}
	got, err = os.ReadFile(filepath.Join(localDir, "down.txt"))
	if err != nil || string(got) != "remote-v2" {
		t.Fatalf("local down.txt after overwrite = %q, err=%v", got, err)
	}

	// Ensure no leftover staging files in localDir or remoteDir
	for _, dir := range []string{localDir, remoteDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != "up.txt" && e.Name() != "down.txt" {
				t.Fatalf("leftover file in %s: %s", dir, e.Name())
			}
		}
	}

	// Overwrite rejected when destination is a directory
	if err := os.Mkdir(filepath.Join(localDir, "dir-target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CopyFile(ctx, remoteLoc, localLoc, "down.txt", "dir-target", true); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite directory error = %v, want os.ErrExist", err)
	}
}

func TestCopyDirectorySymmetricAndRemoveTree(t *testing.T) {
	localDir, remoteDir, client := newTestSFTPPair(t)
	localLoc := Location{Dir: localDir}
	remoteLoc := Location{Client: client, Dir: remoteDir}
	ctx := context.Background()

	// Create nested local tree and upload symmetrically
	if err := os.MkdirAll(filepath.Join(localDir, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "src", "root.txt"), []byte("root"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "src", "nested", "leaf.txt"), []byte("leaf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CopyDirectory(ctx, localLoc, remoteLoc, "src", "uploaded"); err != nil {
		t.Fatalf("upload CopyDirectory failed: %v", err)
	}

	// Download that remote tree symmetrically into a new local folder
	if err := CopyDirectory(ctx, remoteLoc, localLoc, "uploaded", "downloaded"); err != nil {
		t.Fatalf("download CopyDirectory failed: %v", err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{filepath.Join(localDir, "downloaded", "root.txt"), "root"},
		{filepath.Join(localDir, "downloaded", "nested", "leaf.txt"), "leaf"},
	} {
		data, err := os.ReadFile(tc.path)
		if err != nil || string(data) != tc.want {
			t.Fatalf("%s = %q (%v), want %q", tc.path, data, err, tc.want)
		}
	}

	// CopyDirectory on non-directory returns ErrNotDirectory
	err := CopyDirectory(ctx, localLoc, remoteLoc, filepath.Join("src", "root.txt"), "bad")
	var se *Error
	if !errors.As(err, &se) || se.Code != ErrNotDirectory || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("CopyDirectory on file = %v, want ErrNotDirectory wrapping os.ErrInvalid", err)
	}

	// RemoveTree works on both remote and local
	if err := remoteLoc.RemoveTree(ctx, "uploaded"); err != nil {
		t.Fatalf("remote RemoveTree failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "uploaded")); !os.IsNotExist(err) {
		t.Fatalf("remote uploaded tree still exists: %v", err)
	}
	if err := localLoc.RemoveTree(ctx, "downloaded"); err != nil {
		t.Fatalf("local RemoveTree failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "downloaded")); !os.IsNotExist(err) {
		t.Fatalf("local downloaded tree still exists: %v", err)
	}

	// Cancelled context aborts RemoveTree
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := localLoc.RemoveTree(cctx, "src"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled RemoveTree = %v, want context.Canceled", err)
	}
}

func TestUniqueNameAndTypedErrors(t *testing.T) {
	dir := t.TempDir()
	loc := Location{Dir: dir}
	ctx := context.Background()

	for _, name := range []string{"a.txt", "a (1).txt", ".env", "docs.v1"} {
		if name == "docs.v1" {
			if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	gotFile, err := UniqueName(ctx, loc, "a.txt", false)
	if err != nil || gotFile != "a (2).txt" {
		t.Fatalf("UniqueName(a.txt) = (%q, %v), want a (2).txt", gotFile, err)
	}
	gotDot, err := UniqueName(ctx, loc, ".env", false)
	if err != nil || gotDot != ".env (1)" {
		t.Fatalf("UniqueName(.env) = (%q, %v), want .env (1)", gotDot, err)
	}
	gotDir, err := UniqueName(ctx, loc, "docs.v1", true)
	if err != nil || gotDir != "docs.v1 (1)" {
		t.Fatalf("UniqueName(docs.v1, dir) = (%q, %v), want docs.v1 (1)", gotDir, err)
	}

	// Invalid file names
	for _, bad := range []string{"", ".", "..", "a/b", "bad\nname"} {
		err := CopyFile(ctx, loc, loc, bad, "ok.txt", false)
		var se *Error
		if !errors.As(err, &se) || se.Code != ErrInvalidFileName {
			t.Fatalf("CopyFile(%q) error = %v, want ErrInvalidFileName", bad, err)
		}
	}

	// ReadDir sorts directories before files alphabetically
	if err := os.Mkdir(filepath.Join(dir, "zdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, items, err := loc.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range items {
		names = append(names, item.Name())
	}
	wantOrder := []string{"docs.v1", "zdir", ".env", "a (1).txt", "a.txt"}
	if !slices.Equal(names, wantOrder) {
		t.Fatalf("ReadDir order = %v, want %v", names, wantOrder)
	}
}

func TestChmodSortFilterAndProgress(t *testing.T) {
	srcDir, dstDir := t.TempDir(), t.TempDir()
	srcLoc := Location{Dir: srcDir}
	dstLoc := Location{Dir: dstDir}
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(srcDir, ".hidden"), []byte("h"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "small.txt"), []byte("12"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "large.txt"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := srcLoc.Chmod("small.txt", 0o755); err != nil {
		t.Fatalf("Chmod failed: %v", err)
	}
	info, err := srcLoc.Stat("small.txt")
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("mode after Chmod = %v, err=%v, want 0755", info.Mode().Perm(), err)
	}

	_, items, err := srcLoc.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	visible := FilterEntries(items, FilterOptions{ShowHidden: false})
	if len(visible) != 2 {
		t.Fatalf("expected 2 non-hidden items, got %d", len(visible))
	}
	SortEntries(visible, SortSize, true)
	if visible[0].Name() != "large.txt" {
		t.Fatalf("SortSize desc first = %q, want large.txt", visible[0].Name())
	}
	filtered := FilterEntries(items, FilterOptions{Query: "hid", ShowHidden: true})
	if len(filtered) != 1 || filtered[0].Name() != ".hidden" {
		t.Fatalf("FilterEntries(hid, showHidden) = %v", filtered)
	}

	var lastDone, lastTotal int64
	if err := CopyFileWithProgress(ctx, srcLoc, dstLoc, "large.txt", "large.txt", false, func(done, total int64) {
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatalf("CopyFileWithProgress failed: %v", err)
	}
	if lastDone != 10 || lastTotal != 10 {
		t.Fatalf("progress = (%d, %d), want (10, 10)", lastDone, lastTotal)
	}
}
