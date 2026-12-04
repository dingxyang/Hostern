package sysenv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func writeExecutable(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if body == "" {
		body = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProbeExecutables(t *testing.T) {
	home := t.TempDir()
	pathDir := t.TempDir()
	customDir := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	loginBin := t.TempDir()

	codexInPath := writeExecutable(t, pathDir, "codex", "")
	customClaude := writeExecutable(t, customDir, "claude-custom", "")
	writeExecutable(t, localBin, "extra-tool", "")
	loginTool := writeExecutable(t, loginBin, "login-tool", "")

	// Non-executable file should not match
	nonExec := filepath.Join(customDir, "not-exec")
	if err := os.WriteFile(nonExec, []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mock shell script returning loginBin for -lc 'printf "%s" "$PATH"'
	mockShell := writeExecutable(t, t.TempDir(), "mock-shell", "#!/bin/sh\nprintf '%s' '"+loginBin+"'\n")

	// 1. Strict PATH-only mode (used by PATH-isolated tests)
	strict := ProbeExecutables(context.Background(), []string{"codex", "claude", "extra-tool", "login-tool"}, ProbeOptions{
		InheritedPATH: pathDir,
		HomeDir:       home,
	})
	if strict["codex"] != codexInPath {
		t.Fatalf("strict codex = %q, want %q", strict["codex"], codexInPath)
	}
	if _, ok := strict["claude"]; ok {
		t.Fatal("strict mode unexpectedly resolved missing claude")
	}
	if _, ok := strict["extra-tool"]; ok {
		t.Fatal("strict mode unexpectedly scanned extra dirs")
	}

	// 2. Custom path + extra user dirs + login shell fallback
	resolved := ProbeExecutables(context.Background(), []string{"codex", "claude", "extra-tool", "login-tool", "not-exec"}, ProbeOptions{
		CustomPaths: map[string]string{
			"claude":   customClaude,
			"not-exec": nonExec,
		},
		InheritedPATH:     pathDir,
		IncludeExtraDirs:  true,
		IncludeLoginShell: true,
		HomeDir:           home,
		Shell:             mockShell,
	})
	if resolved["codex"] != codexInPath {
		t.Fatalf("codex = %q, want %q", resolved["codex"], codexInPath)
	}
	if resolved["claude"] != customClaude {
		t.Fatalf("claude = %q, want %q", resolved["claude"], customClaude)
	}
	if resolved["extra-tool"] != filepath.Join(localBin, "extra-tool") {
		t.Fatalf("extra-tool = %q, want in ~/.local/bin", resolved["extra-tool"])
	}
	if resolved["login-tool"] != loginTool {
		t.Fatalf("login-tool = %q, want %q", resolved["login-tool"], loginTool)
	}
	if _, ok := resolved["not-exec"]; ok {
		t.Fatal("non-executable custom path should not resolve")
	}

	// 3. Tilde expansion in custom path
	tildeBin := writeExecutable(t, filepath.Join(home, "bin"), "myagent", "")
	tildeRes := ProbeExecutables(context.Background(), []string{"codex"}, ProbeOptions{
		CustomPaths: map[string]string{"codex": "~/bin/myagent"},
		HomeDir:     home,
	})
	if tildeRes["codex"] != tildeBin {
		t.Fatalf("tilde custom path = %q, want %q", tildeRes["codex"], tildeBin)
	}
}

func TestSSHIdentityNamesForHome(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"id_ed25519": "-----BEGIN OPENSSH PRIVATE KEY-----\n",
		"legacy":     "-----BEGIN ENCRYPTED PRIVATE KEY-----\r\n",
		"id_rsa.pub": "ssh-rsa AAAA\n",
		"config":     "Host dev\n",
	} {
		if err := os.WriteFile(filepath.Join(sshDir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := SSHIdentityNamesForHome(home)
	if !slices.Equal(got, []string{"id_ed25519", "legacy"}) {
		t.Fatalf("SSHIdentityNamesForHome = %v, want [id_ed25519 legacy]", got)
	}
}

func TestLoadSystemFontsCached(t *testing.T) {
	first := LoadSystemFontsCached()
	second := LoadSystemFontsCached()
	if runtime.GOOS == "darwin" && len(first) == 0 {
		t.Fatal("expected non-empty system font families on darwin")
	}
	if !slices.Equal(first, second) {
		t.Fatalf("cached font lists differ: %d vs %d", len(first), len(second))
	}
}
