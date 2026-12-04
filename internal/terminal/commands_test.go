package terminal

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandHistoryTracksOutput(t *testing.T) {
	loadLib(t)
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	term, err := New(Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.commands = &commandHistory{}
	term.Resize(18, 5)
	term.Feed([]byte(commandMarker[:4]))
	term.Feed([]byte(commandMarker[4:] + "A\a$ first\r\n" + commandMarker + "C\a"))
	term.Feed([]byte("first output with a wrapped line\r\n" + commandMarker + "D;"))
	term.Feed([]byte("7\a" + commandMarker + "A\a$ second\r\n" + commandMarker + "C\asecond output\r\n" + commandMarker + "D;0\a$ "))
	term.Resize(22, 6)
	for _, want := range []struct {
		delta, code int
		output      string
	}{
		{-1, 0, "second output"},
		{-1, 7, "first output with a wrapped line"},
		{1, 0, "second output"},
	} {
		if code, ok := term.JumpCommand(want.delta); !ok || code != want.code {
			t.Fatalf("jump %d = %d, %v; want %d", want.delta, code, ok, want.code)
		}
		if output, ok := term.CommandOutput(); !ok || output != want.output {
			t.Fatalf("command output = %q, %v; want %q", output, ok, want.output)
		}
	}
}

func TestZshCommandIntegration(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh unavailable")
	}
	loadLib(t)
	t.Setenv("SHELL", zsh)
	dir := t.TempDir()
	t.Setenv("ZDOTDIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte("fixture_prompt='fixture> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), []byte("PS1=$fixture_prompt\nprecmd() { true; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	term, err := New(Options{ShellIntegration: true, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Resize(60, 8)
	wait := func(check func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if check() {
				return
			}
			if time.Now().After(end) {
				t.Fatal("timed out waiting for fixture shell")
			}
		}
	}
	wait(func() bool { return strings.Contains(term.Text(), "fixture>") })
	term.Send([]byte("printf '\\033[32mfixture output\\033[0m\\n'; false\r"))
	wait(func() bool { _, ok := term.CommandExitCode(); return ok })
	if code, _ := term.CommandExitCode(); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if output, ok := term.CommandOutput(); !ok || output != "fixture output" {
		t.Fatalf("command output = %q, %v", output, ok)
	}
	term.Send([]byte("printf 'no trailing newline'\r"))
	wait(func() bool { code, ok := term.CommandExitCode(); return ok && code == 0 })
	if output, ok := term.CommandOutput(); !ok || output != "no trailing newline" {
		t.Fatalf("partial line output = %q, %v", output, ok)
	}
	term.Send([]byte("printf '%060d' 0; (exit 3)\r"))
	wait(func() bool { code, ok := term.CommandExitCode(); return ok && code == 3 })
	if output, ok := term.CommandOutput(); !ok || output != strings.Repeat("0", 60) {
		t.Fatalf("exact width output = %q, %v", output, ok)
	}
	term.Send([]byte("exit\r"))
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("fixture shell did not exit")
	}
}
