//go:build e2e

package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallScript_HelpAndUnknownFlags(t *testing.T) {
	t.Run("help", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stdout, stderr, code, err := sb.run(ctx, "--help")
		if err != nil || code != 0 {
			t.Fatalf("--help failed: code=%d err=%v stderr=%q", code, err, stderr)
		}
		if !strings.Contains(stdout, "--no-launch") || !strings.Contains(stdout, "--skip-test") {
			t.Fatalf("unexpected --help output:\n%s", stdout)
		}
		if tr := sb.trace(t); tr != "" {
			t.Fatalf("--help should not execute tools, got trace:\n%s", tr)
		}
	})

	t.Run("short_help", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stdout, stderr, code, err := sb.run(ctx, "-h")
		if err != nil || code != 0 {
			t.Fatalf("-h failed: code=%d err=%v stderr=%q", code, err, stderr)
		}
		if !strings.Contains(stdout, "--skip-test") {
			t.Fatalf("unexpected -h output:\n%s", stdout)
		}
	})

	t.Run("unknown_flag_exits_2", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, stderr, code, _ := sb.run(ctx, "--bogus-flag")
		if code != 2 {
			t.Fatalf("unknown flag exit code = %d, want 2 (stderr=%q)", code, stderr)
		}
		if !strings.Contains(stderr, "未知参数") {
			t.Fatalf("expected unknown-arg message in stderr, got %q", stderr)
		}
	})
}

func TestInstallScript_FreshInstallWithSkipTest(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{MygoAppVersion: "v1.0.0-fresh"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, stderr, code, err := sb.run(ctx, "--skip-test")
	if err != nil || code != 0 {
		t.Fatalf("fresh install failed: code=%d err=%v\nstdout:\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	if got := sb.installedVersion(t); got != "v1.0.0-fresh" {
		t.Fatalf("installed version = %q, want %q", got, "v1.0.0-fresh")
	}
	if !strings.Contains(stdout, "原应用：无（首次安装）") {
		t.Fatalf("stdout missing first-install backup notice:\n%s", stdout)
	}
	tr := sb.trace(t)
	if strings.Contains(tr, "go test") {
		t.Fatalf("--skip-test still ran go test:\n%s", tr)
	}
	if !strings.Contains(tr, "mygo build -skip-dmg -platform darwin/"+sb.Arch) {
		t.Fatalf("trace missing expected mygo build invocation:\n%s", tr)
	}
	if strings.Contains(tr, "open ") {
		t.Fatalf("fresh install without running Hostern should not invoke open:\n%s", tr)
	}
}

func TestInstallScript_BackupAndReplaceWhenRunning(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{
		MygoAppVersion:    "v2.0.0",
		HosternRunning:    true,
		OsascriptStopHost: true,
	})
	sb.seedInstalledApp(t, "v1.0.0-old")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, stderr, code, err := sb.run(ctx, "--skip-test")
	if err != nil || code != 0 {
		t.Fatalf("replace running app failed: code=%d err=%v\nstdout:\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	if got := sb.installedVersion(t); got != "v2.0.0" {
		t.Fatalf("installed version = %q, want %q", got, "v2.0.0")
	}
	tr := sb.trace(t)
	if !strings.Contains(tr, `osascript -e quit app id "com.dingxyang.localterm"`) {
		t.Fatalf("expected osascript quit in trace:\n%s", tr)
	}
	if !strings.Contains(tr, "open "+sb.installedAppDir()) {
		t.Fatalf("expected open relaunch in trace:\n%s", tr)
	}
	backups, err := filepath.Glob(filepath.Join(sb.TmpDir, "Hostern-backup-*"))
	if err != nil || len(backups) == 0 {
		t.Fatalf("expected backup bundle in %s, glob=%v err=%v", sb.TmpDir, backups, err)
	}
	oldPlist, err := os.ReadFile(filepath.Join(backups[0], "Contents", "Info.plist"))
	if err != nil || strings.TrimSpace(string(oldPlist)) != "v1.0.0-old" {
		t.Fatalf("backup Info.plist = %q err=%v", string(oldPlist), err)
	}
}

func TestInstallScript_NoLaunchSkipsOpenWhenRunning(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{
		MygoAppVersion:    "v2.1.0",
		HosternRunning:    true,
		OsascriptStopHost: true,
	})
	sb.seedInstalledApp(t, "v1.0.0-old")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, stderr, code, err := sb.run(ctx, "--skip-test", "--no-launch")
	if err != nil || code != 0 {
		t.Fatalf("--no-launch failed: code=%d err=%v\nstdout:\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	if got := sb.installedVersion(t); got != "v2.1.0" {
		t.Fatalf("installed version = %q, want %q", got, "v2.1.0")
	}
	tr := sb.trace(t)
	if !strings.Contains(tr, "osascript ") {
		t.Fatalf("expected running app to be quit even with --no-launch:\n%s", tr)
	}
	if strings.Contains(tr, "open ") {
		t.Fatalf("--no-launch must not invoke open:\n%s", tr)
	}
}

// TestInstallScript_RejectsStaleBinaryWhenNonMainEdited covers T1-F10-04 (R2.4):
// when a non-main.go file is newer than the existing dist Hostern binary and
// mygo build leaves that stale binary intact without overwriting it, the script
// must reject the stale artifact and leave the installed .app untouched.
func TestInstallScript_RejectsStaleBinaryWhenNonMainEdited(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{
		MygoSkipCreate: true,
	})
	sb.seedInstalledApp(t, "v1.0.0-installed")

	now := time.Now()
	mainTime := now.Add(-60 * time.Second)
	staleBinTime := now.Add(-30 * time.Second)
	editedTime := now.Add(-10 * time.Second)

	if err := os.Chtimes(filepath.Join(sb.Root, "main.go"), mainTime, mainTime); err != nil {
		t.Fatalf("chtimes main.go: %v", err)
	}
	sb.seedDistApp(t, "stale-build", staleBinTime)
	if err := os.WriteFile(filepath.Join(sb.Root, "settings.go"), []byte("package main\nvar settingsVersion = 2\n"), 0o644); err != nil {
		t.Fatalf("update settings.go: %v", err)
	}
	if err := os.Chtimes(filepath.Join(sb.Root, "settings.go"), editedTime, editedTime); err != nil {
		t.Fatalf("chtimes settings.go: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
	if code == 0 {
		t.Fatalf("expected stale binary to be rejected (R2.4), but install-local.sh exited 0 and installed %q\nstdout:\n%s\nstderr:\n%s",
			sb.installedVersion(t), stdout, stderr)
	}
	if got := sb.installedVersion(t); got != "v1.0.0-installed" {
		t.Fatalf("installed app was replaced despite stale binary: got %q, want %q", got, "v1.0.0-installed")
	}
}

func TestInstallScript_NonMainFileEditFreshBuildSucceeds(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{
		MygoAppVersion: "v2.2.0-fresh",
	})
	sb.seedInstalledApp(t, "v1.0.0-old")

	now := time.Now()
	mainTime := now.Add(-60 * time.Second)
	editedTime := now.Add(-5 * time.Second)
	if err := os.Chtimes(filepath.Join(sb.Root, "main.go"), mainTime, mainTime); err != nil {
		t.Fatalf("chtimes main.go: %v", err)
	}
	if err := os.Chtimes(filepath.Join(sb.Root, "settings.go"), editedTime, editedTime); err != nil {
		t.Fatalf("chtimes settings.go: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, stderr, code, err := sb.run(ctx, "--skip-test", "--no-launch")
	if err != nil || code != 0 {
		t.Fatalf("fresh build after non-main edit failed: code=%d err=%v\nstdout:\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	if got := sb.installedVersion(t); got != "v2.2.0-fresh" {
		t.Fatalf("installed version = %q, want %q", got, "v2.2.0-fresh")
	}
}

func TestInstallScript_MissingMygoFails(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{OmitMygoStub: true})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
	if code == 0 {
		t.Fatalf("expected non-zero exit when mygo is missing")
	}
	if !strings.Contains(stderr, "未找到 mygo") {
		t.Fatalf("expected missing mygo error in stderr, got %q", stderr)
	}
}

func TestInstallScript_BuildFailurePreservesExistingApp(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{MygoExit: 1})
	sb.seedInstalledApp(t, "v1.0.0-keep")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
	if code == 0 {
		t.Fatalf("expected non-zero exit when mygo build fails")
	}
	if !strings.Contains(stderr, "mygo build 失败") {
		t.Fatalf("expected build failure message in stderr, got %q", stderr)
	}
	if got := sb.installedVersion(t); got != "v1.0.0-keep" {
		t.Fatalf("installed version = %q, want %q", got, "v1.0.0-keep")
	}
	backups, _ := filepath.Glob(filepath.Join(sb.TmpDir, "Hostern-backup-*"))
	if len(backups) != 0 {
		t.Fatalf("expected no dangling backups on build failure, got %v", backups)
	}
}

func TestInstallScript_MissingAppBundleRejected(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{MygoSkipCreate: true})
	sb.seedInstalledApp(t, "v1.0.0-keep")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
	if code == 0 {
		t.Fatalf("expected non-zero exit when Hostern.app was not created")
	}
	if !strings.Contains(stderr, "未生成") {
		t.Fatalf("expected missing bundle message in stderr, got %q", stderr)
	}
	if got := sb.installedVersion(t); got != "v1.0.0-keep" {
		t.Fatalf("installed version = %q, want %q", got, "v1.0.0-keep")
	}
}

func TestInstallScript_TestFailureAbortsBeforeBuild(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{GoTestExit: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, stderr, code, _ := sb.run(ctx, "--no-launch")
	if code == 0 {
		t.Fatalf("expected non-zero exit when go test fails (stderr=%q)", stderr)
	}
	tr := sb.trace(t)
	if strings.Contains(tr, "mygo ") {
		t.Fatalf("mygo build should not run when go test fails, trace:\n%s", tr)
	}
}

func TestInstallScript_UnwritableInstallDirAndTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses POSIX directory write permissions")
	}

	t.Run("unwritable_install_dir", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{MygoAppVersion: "v2.0.0"})
		if err := os.Chmod(sb.InstallDir, 0o555); err != nil {
			t.Fatalf("chmod install dir: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(sb.InstallDir, 0o755) })

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
		if code == 0 {
			t.Fatalf("expected non-zero exit for unwritable install dir")
		}
		if !strings.Contains(stderr, "权限") {
			t.Fatalf("expected permission error in stderr, got %q", stderr)
		}
	})

	t.Run("unwritable_existing_app", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{MygoAppVersion: "v2.0.0"})
		sb.seedInstalledApp(t, "v1.0.0-locked")
		if err := os.Chmod(sb.installedAppDir(), 0o555); err != nil {
			t.Fatalf("chmod installed app: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(sb.installedAppDir(), 0o755) })

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, stderr, code, _ := sb.run(ctx, "--skip-test", "--no-launch")
		if code == 0 {
			t.Fatalf("expected non-zero exit for unwritable target .app")
		}
		if !strings.Contains(stderr, "权限") {
			t.Fatalf("expected permission error in stderr, got %q", stderr)
		}
		if got := sb.installedVersion(t); got != "v1.0.0-locked" {
			t.Fatalf("installed version = %q, want %q", got, "v1.0.0-locked")
		}
	})
}

func TestInstallScript_RunningHosternRefusesToQuitAborts(t *testing.T) {
	sb := newInstallSandbox(t, sandboxConfig{
		MygoAppVersion:    "v2.0.0",
		HosternRunning:    true,
		OsascriptStopHost: false,
	})
	sb.seedInstalledApp(t, "v1.0.0-running")

	// install-local.sh polls 40 x 0.25s = 10s before aborting.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, stderr, code, err := sb.run(ctx, "--skip-test", "--no-launch")
	if ctx.Err() != nil {
		t.Fatalf("script timed out waiting for running Hostern abort: %v", ctx.Err())
	}
	if code == 0 || err == nil {
		t.Fatalf("expected abort when running Hostern refuses to quit")
	}
	if !strings.Contains(stderr, "Hostern 未能退出") {
		t.Fatalf("expected abort message in stderr, got %q", stderr)
	}
	if got := sb.installedVersion(t); got != "v1.0.0-running" {
		t.Fatalf("installed version = %q, want %q", got, "v1.0.0-running")
	}
}

func TestInstallScript_PTYFallbackTestCommand(t *testing.T) {
	t.Run("ptmx_unavailable", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{PtmxExit: 1})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, stderr, code, err := sb.run(ctx, "--no-launch")
		if err != nil || code != 0 {
			t.Fatalf("ptmx fallback run failed: code=%d err=%v stderr=%q", code, err, stderr)
		}
		tr := sb.trace(t)
		if !strings.Contains(tr, "go test -short example.com/hostern-sandbox example.com/hostern-sandbox/internal/terminal example.com/hostern-sandbox/internal/terminal/internal/vt") {
			t.Fatalf("expected fallback non-PTY go test command in trace:\n%s", tr)
		}
		for _, line := range strings.Split(tr, "\n") {
			if strings.HasPrefix(line, "go test ") && strings.Contains(line, "/internal/terminal/internal/pty") {
				t.Fatalf("fallback go test must exclude internal/terminal/internal/pty, got:\n%s", line)
			}
		}
	})

	t.Run("ptmx_available", func(t *testing.T) {
		sb := newInstallSandbox(t, sandboxConfig{PtmxExit: 0})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, stderr, code, err := sb.run(ctx, "--no-launch")
		if err != nil || code != 0 {
			t.Fatalf("ptmx full test run failed: code=%d err=%v stderr=%q", code, err, stderr)
		}
		tr := sb.trace(t)
		if !strings.Contains(tr, "go test -short ./...") {
			t.Fatalf("expected full go test -short ./... in trace:\n%s", tr)
		}
	})
}
