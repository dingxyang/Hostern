package herdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dingxyang/localterm/internal/sysenv"
)

const defaultSessionName = "default"

// SocketCandidates returns candidate Unix domain socket paths for herdr-core
// in priority order matching herdr-core's own lookup rules.
func SocketCandidates(session string) []string {
	if override := strings.TrimSpace(os.Getenv("HC_SOCKET")); override != "" {
		return []string{override}
	}
	session = strings.TrimSpace(session)
	if session == "" {
		session = defaultSessionName
	}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		for _, existing := range out {
			if existing == p {
				return
			}
		}
		out = append(out, p)
	}
	if runtimeDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); runtimeDir != "" {
		add(filepath.Join(runtimeDir, "herdr-core", session+".sock"))
	}
	if runtime.GOOS == "linux" {
		runDir := fmt.Sprintf("/run/user/%d/herdr-core", os.Getuid())
		add(filepath.Join(runDir, session+".sock"))
	}
	stateBase := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if stateBase == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			stateBase = filepath.Join(home, ".local", "state")
		}
	}
	if stateBase != "" {
		add(filepath.Join(stateBase, "herdr-core", session, session+".sock"))
		add(filepath.Join(stateBase, "herdr-core", session+".sock"))
	}
	return out
}

// SocketPath resolves the best Unix socket path for herdr-core, preferring
// any candidate that currently exists on disk.
func SocketPath(session string) string {
	candidates := SocketCandidates(session)
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// FindBinary locates the `hc` CLI binary, checking customPath first, then PATH
// and common user/Homebrew installation directories.
func FindBinary(customPath string) string {
	customPath = strings.TrimSpace(customPath)
	if customPath != "" {
		if fi, err := os.Stat(customPath); err == nil && !fi.IsDir() {
			return customPath
		}
		if p, err := exec.LookPath(customPath); err == nil {
			return p
		}
	}
	opts := sysenv.DefaultProbeOptions(nil, true)
	found := sysenv.ProbeExecutables(context.Background(), []string{"hc"}, opts)
	if p := strings.TrimSpace(found["hc"]); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		var extra []string
		if runtime.GOOS == "windows" {
			extra = []string{
				filepath.Join(home, ".local", "bin", "hc.exe"),
				filepath.Join(os.Getenv("LOCALAPPDATA"), "herdr-core", "bin", "hc.exe"),
			}
		} else {
			extra = []string{
				filepath.Join(home, ".local", "bin", "hc"),
				"/opt/homebrew/bin/hc",
				"/usr/local/bin/hc",
			}
		}
		for _, p := range extra {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	return ""
}

// IsNotRunning reports whether err indicates that the herdr-core daemon is
// simply not running (missing or stale socket, or hc binary not installed),
// rather than an unexpected transport or protocol failure.
func IsNotRunning(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	return strings.Contains(err.Error(), "herdr-core (hc) not found")
}

// Dial connects to herdr-core using direct Unix sockets on Unix (auto-starting
// the daemon if needed when autoStart is true), or `hc connect` on Windows / fallback.
func Dial(ctx context.Context, socketOverride, binary string, autoStart bool) (io.ReadWriteCloser, error) {
	if runtime.GOOS != "windows" {
		if conn, err := dialUnixCandidates(ctx, socketOverride); err == nil {
			return conn, nil
		} else if !autoStart {
			return nil, err
		}
		if binary != "" {
			if err := EnsureServer(ctx, socketOverride, binary); err == nil {
				if conn, err := dialUnixCandidates(ctx, socketOverride); err == nil {
					return conn, nil
				}
			}
		}
	}
	if binary == "" {
		return nil, errors.New("herdr-core (hc) not found")
	}
	return dialStdioConnect(ctx, binary)
}

func dialUnixCandidates(ctx context.Context, socketOverride string) (net.Conn, error) {
	var candidates []string
	if strings.TrimSpace(socketOverride) != "" {
		candidates = []string{strings.TrimSpace(socketOverride)}
	} else {
		candidates = SocketCandidates(defaultSessionName)
	}
	var dialer net.Dialer
	dialer.Timeout = 1500 * time.Millisecond
	var lastErr error
	for _, path := range candidates {
		if path == "" {
			continue
		}
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no herdr-core socket path available")
	}
	return nil, lastErr
}

// EnsureServer starts the herdr-core daemon via `hc server start` if it is not
// already reachable.
func EnsureServer(ctx context.Context, socketOverride, binary string) error {
	if runtime.GOOS != "windows" {
		if conn, err := dialUnixCandidates(ctx, socketOverride); err == nil {
			_ = conn.Close()
			return nil
		}
	}
	if strings.TrimSpace(binary) == "" {
		return errors.New("herdr-core (hc) binary not configured or found")
	}
	startCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(startCtx, binary, "server", "start")
	if s := strings.TrimSpace(socketOverride); s != "" {
		cmd.Env = append(os.Environ(), "HC_SOCKET="+s)
	}
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("hc server start: %w (%s)", err, msg)
		}
		return fmt.Errorf("hc server start: %w", err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := dialUnixCandidates(ctx, socketOverride); err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
	return errors.New("herdr-core daemon started but socket did not become ready")
}

// StopServer stops the running herdr-core daemon via `hc server stop`.
func StopServer(ctx context.Context, socketOverride, binary string) error {
	if strings.TrimSpace(binary) == "" {
		return errors.New("herdr-core (hc) binary not configured or found")
	}
	stopCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(stopCtx, binary, "server", "stop")
	if s := strings.TrimSpace(socketOverride); s != "" {
		cmd.Env = append(os.Environ(), "HC_SOCKET="+s)
	}
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("hc server stop: %w (%s)", err, msg)
		}
		return fmt.Errorf("hc server stop: %w", err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := dialUnixCandidates(ctx, socketOverride)
		if err != nil {
			return nil
		}
		_ = conn.Close()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
	return errors.New("herdr-core daemon did not stop in time")
}

// stdioConn wraps `hc connect` over stdin/stdout as an io.ReadWriteCloser.
type stdioConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
}

func dialStdioConnect(ctx context.Context, binary string) (io.ReadWriteCloser, error) {
	cmd := exec.Command(binary, "connect")
	hideConsoleWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return &stdioConn{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

func (s *stdioConn) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *stdioConn) Write(p []byte) (int, error) { return s.stdin.Write(p) }

func (s *stdioConn) Close() error {
	var err error
	s.once.Do(func() {
		_ = s.stdin.Close()
		_ = s.stdout.Close()
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
			_ = s.cmd.Wait()
		}
	})
	return err
}
