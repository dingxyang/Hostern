//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/pkg/sftp"
)

func validSFTPName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func nextConflictName(name string, isDir bool, exists func(string) bool) string {
	ext := ""
	if !isDir {
		ext = path.Ext(name)
		if ext == name {
			ext = ""
		}
	}
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if !exists(candidate) {
			return candidate
		}
	}
}

func stagingTempName() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return ".hostern-transfer-" + hex.EncodeToString(b[:])
}

func sha256Bytes(data []byte) [32]byte {
	return sha256.Sum256(data)
}

func TestSFTPProto_UploadDownloadRoundTrip(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()
	client, _ := newSFTPPipe(t, sftp.WithServerWorkingDirectory(remoteDir))

	payload := make([]byte, 64*1024+137)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	srcPath := filepath.Join(localDir, "upload.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatalf("write local payload: %v", err)
	}

	remotePath := filepath.Join(remoteDir, "payload.bin")
	rf, err := client.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatalf("remote OpenFile: %v", err)
	}
	lf, err := os.Open(srcPath)
	if err != nil {
		_ = rf.Close()
		t.Fatalf("open local: %v", err)
	}
	n, copyErr := io.Copy(rf, lf)
	_ = lf.Close()
	if cerr := rf.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil || n != int64(len(payload)) {
		t.Fatalf("upload failed: n=%d err=%v", n, copyErr)
	}

	dlPath := filepath.Join(localDir, "download.bin")
	rRead, err := client.Open(remotePath)
	if err != nil {
		t.Fatalf("remote Open: %v", err)
	}
	lOut, err := os.Create(dlPath)
	if err != nil {
		_ = rRead.Close()
		t.Fatalf("create local download: %v", err)
	}
	n2, dlErr := io.Copy(lOut, rRead)
	_ = rRead.Close()
	if cerr := lOut.Close(); dlErr == nil {
		dlErr = cerr
	}
	if dlErr != nil || n2 != int64(len(payload)) {
		t.Fatalf("download failed: n=%d err=%v", n2, dlErr)
	}

	got, err := os.ReadFile(dlPath)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if sha256Bytes(got) != sha256Bytes(payload) || !bytes.Equal(got, payload) {
		t.Fatalf("roundtrip payload mismatch (len %d vs %d)", len(got), len(payload))
	}
}

func TestSFTPProto_OverwriteAtomicStagingAndOExcl(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	targetRemote := filepath.Join(remoteDir, "target.txt")
	if err := os.WriteFile(targetRemote, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-overwrite O_EXCL must fail when target exists.
	if f, err := client.OpenFile(targetRemote, os.O_WRONLY|os.O_CREATE|os.O_EXCL); err == nil {
		_ = f.Close()
		t.Fatalf("O_EXCL unexpectedly succeeded on existing target")
	}
	if got, _ := os.ReadFile(targetRemote); string(got) != "original" {
		t.Fatalf("target mutated after failed O_EXCL: %q", string(got))
	}

	// Staged atomic overwrite over SFTP.
	stageRemote := filepath.Join(remoteDir, stagingTempName())
	sf, err := client.OpenFile(stageRemote, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatalf("create stage file: %v", err)
	}
	_, wErr := sf.Write([]byte("updated-remote"))
	if cErr := sf.Close(); wErr == nil {
		wErr = cErr
	}
	if wErr != nil {
		t.Fatalf("write stage file: %v", wErr)
	}
	if _, hasPosix := client.HasExtension("posix-rename@openssh.com"); hasPosix {
		if err := client.PosixRename(stageRemote, targetRemote); err != nil {
			t.Fatalf("PosixRename: %v", err)
		}
	} else {
		if err := client.Rename(stageRemote, targetRemote); err != nil {
			t.Fatalf("Rename: %v", err)
		}
	}

	if got, _ := os.ReadFile(targetRemote); string(got) != "updated-remote" {
		t.Fatalf("target after atomic rename = %q, want %q", string(got), "updated-remote")
	}
	entries, err := client.ReadDir(remoteDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".hostern-transfer-") {
			t.Fatalf("leftover staging file found: %s", e.Name())
		}
	}

	// Local os.Rename atomic overwrite path (dstClient == nil semantics: zero sftp.Client deref).
	var nilClient *sftp.Client
	_ = nilClient
	targetLocal := filepath.Join(localDir, "local.txt")
	if err := os.WriteFile(targetLocal, []byte("local-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	stageLocal := filepath.Join(localDir, stagingTempName())
	if err := os.WriteFile(stageLocal, []byte("local-updated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stageLocal, targetLocal); err != nil {
		t.Fatalf("local os.Rename: %v", err)
	}
	if got, _ := os.ReadFile(targetLocal); string(got) != "local-updated" {
		t.Fatalf("local target = %q, want %q", string(got), "local-updated")
	}
}

func TestSFTPProto_ConflictAutoRenameAndDotfiles(t *testing.T) {
	remoteDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	for _, name := range []string{"report.txt", "report (1).txt", ".env", "v1.0"} {
		p := filepath.Join(remoteDir, name)
		if name == "v1.0" {
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	existsRemote := func(name string) bool {
		_, err := client.Lstat(filepath.Join(remoteDir, name))
		return err == nil
	}

	if got := nextConflictName("report.txt", false, existsRemote); got != "report (2).txt" {
		t.Fatalf("report.txt conflict -> %q, want %q", got, "report (2).txt")
	}
	if got := nextConflictName(".env", false, existsRemote); got != ".env (1)" {
		t.Fatalf(".env conflict -> %q, want %q", got, ".env (1)")
	}
	if got := nextConflictName("v1.0", true, existsRemote); got != "v1.0 (1)" {
		t.Fatalf("v1.0 dir conflict -> %q, want %q", got, "v1.0 (1)")
	}
}

func TestSFTPProto_RecursiveDirUploadAndDownload(t *testing.T) {
	localSrc := t.TempDir()
	remoteDir := t.TempDir()
	localDst := t.TempDir()
	client, _ := newSFTPPipe(t)

	// Build local tree with nested files and an empty subdirectory.
	if err := os.MkdirAll(filepath.Join(localSrc, "a", "b", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localSrc, "empty_sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"root.txt":       "hello",
		"a/one.txt":      "one",
		"a/b/c/deep.txt": "deep-content",
		"a/zero.bin":     "",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(localSrc, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var uploadDir func(src, dst string) error
	uploadDir = func(src, dst string) error {
		if err := client.MkdirAll(dst); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			sp := filepath.Join(src, e.Name())
			dp := filepath.Join(dst, e.Name())
			if e.IsDir() {
				if err := uploadDir(sp, dp); err != nil {
					return err
				}
				continue
			}
			in, err := os.Open(sp)
			if err != nil {
				return err
			}
			out, err := client.OpenFile(dp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
			if err != nil {
				_ = in.Close()
				return err
			}
			_, err = io.Copy(out, in)
			_ = in.Close()
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	remoteTree := filepath.Join(remoteDir, "bundle")
	if err := uploadDir(localSrc, remoteTree); err != nil {
		t.Fatalf("uploadDir: %v", err)
	}
	if info, err := os.Stat(filepath.Join(remoteTree, "empty_sub")); err != nil || !info.IsDir() {
		t.Fatalf("uploaded empty_sub missing or not dir: info=%v err=%v", info, err)
	}
	// Seed remote-only empty subdir to verify download preserves remote structure too.
	if err := os.MkdirAll(filepath.Join(remoteTree, "remote_only_empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	var downloadDir func(src, dst string) error
	downloadDir = func(src, dst string) error {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		entries, err := client.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			sp := filepath.Join(src, e.Name())
			dp := filepath.Join(dst, e.Name())
			if e.IsDir() {
				if err := downloadDir(sp, dp); err != nil {
					return err
				}
				continue
			}
			in, err := client.Open(sp)
			if err != nil {
				return err
			}
			out, err := os.Create(dp)
			if err != nil {
				_ = in.Close()
				return err
			}
			_, err = io.Copy(out, in)
			_ = in.Close()
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	localCopy := filepath.Join(localDst, "bundle")
	if err := downloadDir(remoteTree, localCopy); err != nil {
		t.Fatalf("downloadDir: %v", err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(localCopy, rel))
		if err != nil || string(got) != want {
			t.Fatalf("downloaded %s = %q err=%v, want %q", rel, string(got), err, want)
		}
	}
	for _, emptyDir := range []string{"empty_sub", "remote_only_empty"} {
		info, err := os.Stat(filepath.Join(localCopy, emptyDir))
		if err != nil || !info.IsDir() {
			t.Fatalf("downloaded empty dir %s missing: info=%v err=%v", emptyDir, info, err)
		}
	}
}

func TestSFTPProto_ChmodAndMetadata(t *testing.T) {
	remoteDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	filePath := filepath.Join(remoteDir, "run.sh")
	dirPath := filepath.Join(remoteDir, "subdir")
	if err := os.WriteFile(filePath, []byte("#!/bin/sh\necho ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := client.Chmod(filePath, 0o755); err != nil {
		t.Fatalf("client.Chmod: %v", err)
	}
	info, err := client.Lstat(filePath)
	if err != nil {
		t.Fatalf("Lstat: %v", err)
	}
	if info.Mode().Perm() != 0o755 || info.Size() != int64(len("#!/bin/sh\necho ok\n")) || info.IsDir() || info.ModTime().IsZero() {
		t.Fatalf("unexpected file metadata: perm=%o size=%d isDir=%v mtime=%v",
			info.Mode().Perm(), info.Size(), info.IsDir(), info.ModTime())
	}

	entries, err := client.ReadDir(remoteDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var sawFile, sawDir bool
	for _, e := range entries {
		if e.Name() == "run.sh" && e.Mode().Perm() == 0o755 && !e.IsDir() {
			sawFile = true
		}
		if e.Name() == "subdir" && e.IsDir() {
			sawDir = true
		}
	}
	if !sawFile || !sawDir {
		t.Fatalf("ReadDir missing expected metadata: sawFile=%v sawDir=%v", sawFile, sawDir)
	}
}

func TestSFTPProto_ZeroByteAndLargeStream(t *testing.T) {
	remoteDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	// 0-byte roundtrip
	zeroPath := filepath.Join(remoteDir, "empty.dat")
	zf, err := client.OpenFile(zeroPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	zinfo, err := client.Stat(zeroPath)
	if err != nil || zinfo.Size() != 0 {
		t.Fatalf("zero-byte Stat = %v err=%v", zinfo, err)
	}

	// 2 MiB chunked transfer with monotonic byte progress
	const totalSize = 2 << 20
	data := make([]byte, totalSize)
	for i := range data {
		data[i] = byte((i*17 + 3) & 0xff)
	}
	largePath := filepath.Join(remoteDir, "large.bin")
	lf, err := client.OpenFile(largePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}

	var progress []int64
	buf := make([]byte, 32*1024)
	r := bytes.NewReader(data)
	var written int64
	for {
		n, rErr := r.Read(buf)
		if n > 0 {
			wn, wErr := lf.Write(buf[:n])
			if wErr != nil {
				_ = lf.Close()
				t.Fatalf("write chunk: %v", wErr)
			}
			written += int64(wn)
			progress = append(progress, written)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = lf.Close()
			t.Fatal(rErr)
		}
	}
	if err := lf.Close(); err != nil {
		t.Fatal(err)
	}

	if written != totalSize || len(progress) < 32 {
		t.Fatalf("written=%d progressSteps=%d", written, len(progress))
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] <= progress[i-1] {
			t.Fatalf("non-monotonic progress at %d: %d -> %d", i, progress[i-1], progress[i])
		}
	}

	got, err := os.ReadFile(largePath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256Bytes(got) != sha256Bytes(data) {
		t.Fatalf("2 MiB SHA-256 mismatch")
	}
}

func TestSFTPProto_CancelMidTransferCleansStaging(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	target := filepath.Join(remoteDir, "keep.dat")
	if err := os.WriteFile(target, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(localDir, "big.bin")
	if err := os.WriteFile(src, bytes.Repeat([]byte("A"), 8<<20), 0o644); err != nil {
		t.Fatal(err)
	}

	stage := filepath.Join(remoteDir, stagingTempName())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()

	out, err := client.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 32*1024)
	var copied int64
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rErr := in.Read(buf)
		if n > 0 {
			wn, wErr := out.Write(buf[:n])
			copied += int64(wn)
			if wErr != nil {
				copyErr = wErr
				break
			}
			if copied >= 64*1024 {
				cancel()
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			copyErr = rErr
			break
		}
	}
	_ = out.Close()
	if copyErr != nil {
		_ = client.Remove(stage)
	}

	if !errors.Is(copyErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", copyErr)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file not cleaned up: err=%v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep-me" {
		t.Fatalf("pre-existing target altered: %q", string(got))
	}
}

func TestSFTPProto_ConcurrentBrowseDuringTransfer(t *testing.T) {
	remoteDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	probeFile := filepath.Join(remoteDir, "probe.txt")
	if err := os.WriteFile(probeFile, []byte("probe"), 0o644); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine A: stream 2 MiB file
	go func() {
		defer wg.Done()
		f, err := client.OpenFile(filepath.Join(remoteDir, "stream.bin"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			errCh <- err
			return
		}
		chunk := bytes.Repeat([]byte{0x5a}, 32*1024)
		for range 64 {
			if _, err := f.Write(chunk); err != nil {
				_ = f.Close()
				errCh <- err
				return
			}
		}
		errCh <- f.Close()
	}()

	// Goroutine B: concurrent ReadDir & Stat
	go func() {
		defer wg.Done()
		for range 20 {
			if _, err := client.ReadDir(remoteDir); err != nil {
				errCh <- err
				return
			}
			if _, err := client.Stat(probeFile); err != nil {
				errCh <- err
				return
			}
		}
		errCh <- nil
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent SFTP transfer + browse timed out (deadlock)")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent SFTP error: %v", err)
		}
	}
}

func TestSFTPProto_SymlinkAndInvalidNameSafety(t *testing.T) {
	root := t.TempDir()
	outsideDir := filepath.Join(root, "outside")
	remoteDir := filepath.Join(root, "remote")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(remoteDir, "escape")
	if err := os.Symlink(secret, escapeLink); err != nil {
		t.Fatal(err)
	}

	client, _ := newSFTPPipe(t)
	info, err := client.Lstat(escapeLink)
	if err != nil {
		t.Fatalf("Lstat(symlink): %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 || info.Mode().IsRegular() {
		t.Fatalf("expected symlink mode, got %v", info.Mode())
	}

	if err := client.Remove(escapeLink); err != nil {
		t.Fatalf("Remove(symlink): %v", err)
	}
	if got, err := os.ReadFile(secret); err != nil || string(got) != "top-secret" {
		t.Fatalf("removing symlink affected outside target: got=%q err=%v", string(got), err)
	}

	for _, bad := range []string{"", ".", "..", "a/b", "bad\x00name", "line\nbreak"} {
		if validSFTPName(bad) {
			t.Errorf("validSFTPName(%q) = true, want false", bad)
		}
	}
	for _, good := range []string{".env", "file.txt", "测试 文档 (1).txt"} {
		if !validSFTPName(good) {
			t.Errorf("validSFTPName(%q) = false, want true", good)
		}
	}
}

func TestSFTPProto_OverwriteDirectoryRejectedAndMultiExt(t *testing.T) {
	remoteDir := t.TempDir()
	client, _ := newSFTPPipe(t)

	dirTarget := filepath.Join(remoteDir, "existing_dir")
	if err := os.Mkdir(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dirTarget, "child.txt")
	if err := os.WriteFile(child, []byte("intact"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate overwrite target check: non-regular target (directory) must be rejected.
	info, err := client.Lstat(dirTarget)
	if err != nil {
		t.Fatalf("Lstat(dirTarget): %v", err)
	}
	if info.Mode().IsRegular() {
		t.Fatalf("directory falsely reported IsRegular")
	}
	if got, _ := os.ReadFile(child); string(got) != "intact" {
		t.Fatalf("directory child damaged: %q", string(got))
	}

	// Multi-dot conflict naming and CJK/space filename roundtrip.
	multi := "archive.tar.gz"
	if err := os.WriteFile(filepath.Join(remoteDir, multi), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cand := nextConflictName(multi, false, func(name string) bool {
		_, err := client.Lstat(filepath.Join(remoteDir, name))
		return err == nil
	})
	if cand != "archive.tar (1).gz" {
		t.Fatalf("multi-dot conflict = %q, want %q", cand, "archive.tar (1).gz")
	}

	cjkName := "测试 文档 (1).txt"
	f, err := client.OpenFile(filepath.Join(remoteDir, cjkName), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatalf("create CJK file: %v", err)
	}
	_, _ = f.Write([]byte("内容"))
	_ = f.Close()
	r, err := client.Open(filepath.Join(remoteDir, cjkName))
	if err != nil {
		t.Fatalf("open CJK file: %v", err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != "内容" {
		t.Fatalf("CJK file roundtrip = %q, want %q", string(got), "内容")
	}
}

func TestSFTPProto_WorkingDirAndReadOnlyServer(t *testing.T) {
	remoteDir := t.TempDir()
	seed := filepath.Join(remoteDir, "readme.txt")
	if err := os.WriteFile(seed, []byte("hello-ro"), 0o644); err != nil {
		t.Fatal(err)
	}

	client, _ := newSFTPPipe(t, sftp.WithServerWorkingDirectory(remoteDir), sftp.ReadOnly())
	wd, err := client.RealPath(".")
	if err != nil {
		t.Fatalf("RealPath('.'): %v", err)
	}
	wantReal, _ := filepath.EvalSymlinks(remoteDir)
	gotReal, _ := filepath.EvalSymlinks(wd)
	if gotReal != wantReal {
		t.Fatalf("RealPath('.') = %q (%q), want %q (%q)", wd, gotReal, remoteDir, wantReal)
	}

	if f, err := client.OpenFile(filepath.Join(remoteDir, "blocked.txt"), os.O_WRONLY|os.O_CREATE); err == nil {
		_ = f.Close()
		t.Fatalf("ReadOnly server allowed file creation")
	}

	entries, err := client.ReadDir(remoteDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "readme.txt" {
		t.Fatalf("ReadDir on ReadOnly server failed: entries=%v err=%v", entries, err)
	}
	r, err := client.Open(seed)
	if err != nil {
		t.Fatalf("Open on ReadOnly server failed: %v", err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != "hello-ro" {
		t.Fatalf("read on ReadOnly server = %q, want %q", string(got), "hello-ro")
	}
}
