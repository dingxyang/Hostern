package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/egoist/mygo/ui"
)

func TestRemoteFilePreview(t *testing.T) {
	localDir, remoteDir, files := newTestSFTPSession(t)
	var pngData bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	fixtures := map[string][]byte{
		"example.txt": []byte("Plain text content"),
		"example.log": []byte("INFO Sample log message\n"),
		"example.md":  []byte("# Sample heading\n\n**Formatted content**\n"),
		"example.png": pngData.Bytes(),
		"binary.dat":  {0, 0xff},
	}
	for name, data := range fixtures {
		if err := os.WriteFile(filepath.Join(remoteDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir, items, err := (sftpfs.Location{Client: files.client, Dir: remoteDir}).ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files.remote.Show(dir, items)
	source := &session{name: "SFTP · Example", files: files}
	app := &localTerm{workspace: workspaceState{tabs: []*session{source}, active: source, sidebarHidden: true}}
	view := ui.NewTester(app.view, 920, 560)
	if err := view.RightClick("example.txt"); err != nil {
		t.Fatal(err)
	}
	if err := view.ChooseMenuItem("只读预览"); err != nil {
		t.Fatal(err)
	}
	tab := app.workspace.active
	assertPreview := func(name string) {
		t.Helper()
		if len(app.workspace.tabs) != 2 || app.workspace.active != tab || tab.preview == nil {
			t.Fatalf("preview for %s did not use the shared tab", name)
		}
		if info, found := view.AccessByRole(ui.RoleTab, "预览 · "+name); !found || !info.Selected {
			t.Fatalf("preview tab for %s is not visibly selected", name)
		}
	}
	assertPreview("example.txt")
	if info, ok := view.Access("文件内容"); !ok || !info.ReadOnly || info.Value != string(fixtures["example.txt"]) {
		t.Fatal("plain text did not render in the read-only text area")
	}
	click(t, view, "文件内容")
	view.Type("modified")
	if tab.preview.content.text != string(fixtures["example.txt"]) {
		t.Fatal("typing changed the preview")
	}
	click(t, view, "返回文件列表")
	row, ok := view.Find("example.log")
	if !ok {
		t.Fatal("log file row is missing")
	}
	x, y := row.X+row.W/2, row.Y+row.H/2
	view.ClickAt(x, y)
	view.ClickAt(x, y)
	assertPreview("example.log")
	if info, ok := view.Access("文件内容"); !ok || info.Value != string(fixtures["example.log"]) {
		t.Fatal("log contents did not render")
	}
	openWithEnter := func(name string) {
		t.Helper()
		click(t, view, "返回文件列表")
		click(t, view, name)
		view.Key(0, ui.KeyEnter)
		assertPreview(name)
	}
	openWithEnter("example.md")
	if !view.HasText("Sample heading") || !view.HasText("Formatted content") {
		t.Fatal("Markdown did not render as formatted text")
	}
	openWithEnter("example.png")
	if info, ok := view.AccessByRole(ui.RoleImage, "example.png"); !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatal("PNG did not render")
	}
	openWithEnter("binary.dat")
	if !view.HasText("此文件不是可预览的 UTF-8 文本。") {
		t.Fatal("binary file did not show an unsupported format message")
	}
	click(t, view, "关闭 预览 · binary.dat")
	if app.workspace.active != source || len(app.workspace.tabs) != 1 {
		t.Fatal("closing the preview did not return to the source tab")
	}
	entries, err := os.ReadDir(localDir)
	if err != nil || len(entries) != 0 {
		t.Fatal("preview created a file in the local pane")
	}
}

func TestRemoteFilePreviewBoundsAndStaleResults(t *testing.T) {
	_, dir, files := newTestSFTPSession(t)
	longLog := strings.Repeat("x", previewTextLimit-1) + "界\n"
	for name, contents := range map[string]string{"long.log": longLog, "short.txt": "latest", "broken.png": "not an image"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	content, err := readFilePreview(context.Background(), files.client, filepath.Join(dir, "long.log"))
	if err != nil || !content.truncated || content.text != longLog[:previewTextLimit-1] {
		t.Fatal("large log did not truncate at a UTF-8 boundary")
	}
	if _, err := readFilePreview(context.Background(), files.client, filepath.Join(dir, "broken.png")); !errors.Is(err, errPreviewDecodeImage) {
		t.Fatalf("invalid image error = %v", err)
	}

	source := &session{files: files}
	publish := make(chan func(), 2)
	app := &localTerm{workspace: workspaceState{tabs: []*session{source}}, update: func(apply func()) { publish <- apply }}
	open := func(name string) func() {
		t.Helper()
		item, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		app.openFilePreview(source, item)
		select {
		case done := <-publish:
			return done
		case <-time.After(5 * time.Second):
			t.Fatal("preview did not finish reading")
			return nil
		}
	}
	finishFirst := open("long.log")
	tab := app.workspace.active
	finishSecond := open("short.txt")
	finishSecond()
	finishFirst()
	if app.workspace.active != tab || tab.preview.content.text != "latest" || tab.preview.loading {
		t.Fatal("a stale result replaced the latest preview")
	}
	finishAfterClose := open("long.log")
	app.closeTab(tab)
	finishAfterClose()
	if tab.preview != nil || app.workspace.active != source {
		t.Fatal("a completed read restored a closed preview")
	}
}

func TestWatchLiveEditedFileSafeOnDisconnectAndDirChange(t *testing.T) {
	_, remoteDir, files := newTestSFTPSession(t)
	remotePath := filepath.Join(remoteDir, "live.txt")
	initial := []byte("v1")
	if err := os.WriteFile(remotePath, initial, 0o600); err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(t.TempDir(), "live.txt")
	if err := os.WriteFile(localPath, initial, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(localPath)
	if err != nil {
		t.Fatal(err)
	}
	publishCh := make(chan func(), 4)
	app := &localTerm{
		update: func(fn func()) { publishCh <- fn },
	}
	app.watchLiveEditedFile(files, files.client, localPath, remotePath, "live.txt", 0o600, st.ModTime(), sha256.Sum256(initial))

	// Mutate UI-owned fields concurrently with the watcher goroutine (race detector will flag unsynchronized reads).
	files.client = nil
	files.remote.Dir = filepath.Join(remoteDir, "other")

	// Trigger a local edit so the watcher performs atomic upload + ReadDir using its captured client.
	if err := os.WriteFile(localPath, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case apply := <-publishCh:
		apply()
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live edit watcher sync")
	}
	got, err := os.ReadFile(remotePath)
	if err != nil || string(got) != "v2" {
		t.Fatalf("remote file after live edit = %q, err=%v", got, err)
	}
	files.close()
}
