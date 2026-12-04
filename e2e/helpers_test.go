//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

// realUserCacheDir captures the host user's cache directory at package init
// time before any test overrides HOME via t.Setenv.
var realUserCacheDir = func() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return dir
}()

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod starting from %q", dir)
		}
		dir = parent
	}
}

func nativeLibName() string {
	switch runtime.GOOS {
	case "darwin":
		return "libghostty-vt.dylib"
	case "windows":
		return "ghostty-vt.dll"
	default:
		return "libghostty-vt.so"
	}
}

type ghosttyManifest struct {
	Libraries []struct {
		Name  string `json:"name"`
		Files map[string]struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	} `json:"libraries"`
}

func findGhosttyLib(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("MYGO_GHOSTTY_VT"); p != "" {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("MYGO_GHOSTTY_VT=%q does not exist: %v", p, err)
		}
		return p
	}

	root := repoRoot(t)
	libName := nativeLibName()

	// Check manifest-matched path in realUserCacheDir.
	if realUserCacheDir != "" {
		manifestPath := filepath.Join(root, "internal", "terminal", "mygo-plugin.json")
		if raw, err := os.ReadFile(manifestPath); err == nil {
			var m ghosttyManifest
			if json.Unmarshal(raw, &m) == nil {
				target := runtime.GOOS + "-" + runtime.GOARCH
				for _, lib := range m.Libraries {
					if lib.Name != "libghostty-vt" {
						continue
					}
					if f, ok := lib.Files[target]; ok && f.SHA256 != "" && f.Name != "" {
						candidate := filepath.Join(realUserCacheDir, "mygo", "natives", f.SHA256, f.Name)
						if _, err := os.Stat(candidate); err == nil {
							return candidate
						}
					}
				}
			}
		}

		// Glob fallback in realUserCacheDir/mygo/natives/*/<libName>.
		matches, _ := filepath.Glob(filepath.Join(realUserCacheDir, "mygo", "natives", "*", libName))
		for _, m := range matches {
			if _, err := os.Stat(m); err == nil {
				return m
			}
		}
	}

	// Walk dist/ for packaged native library.
	distDir := filepath.Join(root, "dist")
	if _, err := os.Stat(distDir); err == nil {
		archHints := []string{runtime.GOARCH}
		if runtime.GOARCH == "amd64" {
			archHints = append(archHints, "x86_64")
		}
		var fallback string
		var preferred string
		_ = filepath.WalkDir(distDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() != libName {
				return nil
			}
			for _, h := range archHints {
				if strings.Contains(path, runtime.GOOS+"-"+h) {
					preferred = path
					return filepath.SkipAll
				}
			}
			if fallback == "" {
				fallback = path
			}
			return nil
		})
		if preferred != "" {
			return preferred
		}
		if fallback != "" {
			return fallback
		}
	}

	if p, err := terminal.LibraryPath(); err == nil {
		return p
	}
	return ""
}

func ensureGhosttyLib(t *testing.T) string {
	t.Helper()
	p := findGhosttyLib(t)
	if p != "" {
		t.Setenv("MYGO_GHOSTTY_VT", p)
	}
	if err := terminal.Load(); err != nil {
		t.Fatalf("terminal.Load: %v", err)
	}
	return p
}

type isolatedEnv struct {
	Root       string
	Home       string
	XDGConfig  string
	InstallDir string
	TmpDir     string
	SSHDir     string
	AppSupport string
}

func newIsolatedEnv(t *testing.T) isolatedEnv {
	t.Helper()
	ensureGhosttyLib(t)
	return newIsolatedFSOnlyEnv(t)
}

func newIsolatedFSOnlyEnv(t *testing.T) isolatedEnv {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg-config")
	installDir := filepath.Join(root, "Applications")
	tmpDir := filepath.Join(root, "tmp")
	sshDir := filepath.Join(home, ".ssh")
	appSupport := filepath.Join(home, "Library", "Application Support", "LocalTerm")

	for _, dir := range []string{home, xdg, installDir, tmpDir, appSupport} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", sshDir, err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOSTERN_INSTALL_DIR", installDir)
	t.Setenv("TMPDIR", tmpDir)

	return isolatedEnv{
		Root:       root,
		Home:       home,
		XDGConfig:  xdg,
		InstallDir: installDir,
		TmpDir:     tmpDir,
		SSHDir:     sshDir,
		AppSupport: appSupport,
	}
}

// pipeConn wraps net.Pipe() with a drained background reader on the server
// side so synchronous terminal.inputQueue writes never deadlock.
type pipeConn struct {
	client net.Conn
	server net.Conn

	mu     sync.Mutex
	buf    []byte
	closed bool
	notify chan struct{}
	done   chan struct{}
}

func newPipeConn(t *testing.T) *pipeConn {
	t.Helper()
	client, server := net.Pipe()
	pc := &pipeConn{
		client: client,
		server: server,
		notify: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	go pc.drain()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		select {
		case <-pc.done:
		case <-time.After(time.Second):
		}
	})
	return pc
}

func (p *pipeConn) drain() {
	defer close(p.done)
	tmp := make([]byte, 4096)
	for {
		n, err := p.server.Read(tmp)
		if n > 0 {
			p.mu.Lock()
			p.buf = append(p.buf, tmp[:n]...)
			p.mu.Unlock()
			select {
			case p.notify <- struct{}{}:
			default:
			}
		}
		if err != nil {
			p.mu.Lock()
			p.closed = true
			p.mu.Unlock()
			select {
			case p.notify <- struct{}{}:
			default:
			}
			return
		}
	}
}

func (p *pipeConn) Client() net.Conn { return p.client }

func (p *pipeConn) WriteFromRemote(data []byte) error {
	_, err := p.server.Write(data)
	return err
}

func (p *pipeConn) CloseRemote() error {
	return p.server.Close()
}

func (p *pipeConn) TakeSent(t *testing.T, minBytes int, timeout time.Duration) string {
	t.Helper()
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		p.mu.Lock()
		if len(p.buf) >= minBytes || (minBytes == 0 && p.closed) {
			out := string(p.buf)
			p.buf = nil
			p.mu.Unlock()
			return out
		}
		p.mu.Unlock()

		rem := time.Until(deadline)
		if rem <= 0 {
			p.mu.Lock()
			out := string(p.buf)
			p.buf = nil
			p.mu.Unlock()
			return out
		}
		select {
		case <-p.notify:
		case <-time.After(rem):
			p.mu.Lock()
			out := string(p.buf)
			p.buf = nil
			p.mu.Unlock()
			return out
		}
	}
}

func cellMetrics(t *testing.T, tt *ui.Tester) (ox, oy, cw, ch float32) {
	t.Helper()
	tt.Frame()
	caret, ok := tt.TextCaret()
	if !ok || caret.W <= 0 || caret.H <= 0 {
		t.Fatalf("TextCaret not available or zero-sized: %+v ok=%v", caret, ok)
	}
	return caret.X, caret.Y, caret.W, caret.H
}

func cellCenter(ox, oy, cw, ch float32, col, row int) (float32, float32) {
	return ox + (float32(col)+0.5)*cw, oy + (float32(row)+0.5)*ch
}

func waitUntil(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", timeout, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newSFTPPipe(t *testing.T, serverOpts ...sftp.ServerOption) (*sftp.Client, *sftp.Server) {
	t.Helper()
	conn, peer := net.Pipe()
	server, err := sftp.NewServer(peer, serverOpts...)
	if err != nil {
		_ = conn.Close()
		_ = peer.Close()
		t.Fatalf("sftp.NewServer: %v", err)
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve()
	}()
	client, err := sftp.NewClientPipe(conn, conn)
	if err != nil {
		_ = server.Close()
		_ = conn.Close()
		_ = peer.Close()
		t.Fatalf("sftp.NewClientPipe: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		_ = conn.Close()
		_ = peer.Close()
		select {
		case <-serveDone:
		case <-time.After(2 * time.Second):
		}
	})
	return client, server
}

func writeGhosttyTheme(t *testing.T, env isolatedEnv, name, body string) string {
	t.Helper()
	dir := filepath.Join(env.XDGConfig, "ghostty", "themes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir ghostty themes: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write ghostty theme %s: %v", p, err)
	}
	return p
}

func writeSSHConfigFixture(t *testing.T, sshDir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(sshDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir ssh fixture %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write ssh fixture %s: %v", p, err)
		}
	}
}

func initGitFixture(t *testing.T, dir, headContent string) {
	t.Helper()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(headContent), 0o644); err != nil {
		t.Fatalf("write .git/HEAD: %v", err)
	}
	trimmed := strings.TrimSpace(headContent)
	if ref, ok := strings.CutPrefix(trimmed, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		refPath := filepath.Join(gitDir, filepath.FromSlash(ref))
		if err := os.MkdirAll(filepath.Dir(refPath), 0o755); err != nil {
			t.Fatalf("mkdir ref dir: %v", err)
		}
		if err := os.WriteFile(refPath, []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
			t.Fatalf("write ref file: %v", err)
		}
	}
}

func writeTestPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir png dir: %v", err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png %s: %v", path, err)
	}
}

type sandboxConfig struct {
	GoBuildExit         int
	GoTestExit          int
	MygoExit            int
	MygoSkipCreate      bool
	MygoAppVersion      string
	PtmxExit            int
	OsascriptStopHost   bool
	HosternRunning      bool
	OmitMygoStub        bool
}

type installSandbox struct {
	Root       string
	ScriptPath string
	BinDir     string
	InstallDir string
	TmpDir     string
	HomeDir    string
	TraceFile  string
	RunningFlg string
	Arch       string
	cfg        sandboxConfig
}

func newInstallSandbox(t *testing.T, cfg sandboxConfig) *installSandbox {
	t.Helper()
	if cfg.MygoAppVersion == "" {
		cfg.MygoAppVersion = "new"
	}

	arch := "arm64"
	if out, err := exec.Command("uname", "-m").Output(); err == nil {
		if m := strings.TrimSpace(string(out)); m != "" {
			arch = m
		}
	}

	root := t.TempDir()
	scriptDst := filepath.Join(root, "scripts", "install-local.sh")
	binDir := filepath.Join(root, "bin")
	installDir := filepath.Join(root, "install")
	tmpDir := filepath.Join(root, "tmp")
	homeDir := filepath.Join(root, "home")
	traceFile := filepath.Join(root, "trace.log")
	runningFlg := filepath.Join(root, "hostern.running")

	for _, d := range []string{filepath.Dir(scriptDst), binDir, installDir, tmpDir, homeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	srcScript, err := os.ReadFile(filepath.Join(repoRoot(t), "scripts", "install-local.sh"))
	if err != nil {
		t.Fatalf("read scripts/install-local.sh: %v", err)
	}
	if err := os.WriteFile(scriptDst, srcScript, 0o755); err != nil {
		t.Fatalf("write sandbox install-local.sh: %v", err)
	}

	// Minimal source tree files with baseline mtime (now - 60s) so Bash 3.2.57
	// 1-second -nt comparisons can separate timestamps cleanly (>= 2s gaps).
	baseTime := time.Now().Add(-60 * time.Second)
	for rel, body := range map[string]string{
		"go.mod":      "module example.com/hostern-sandbox\n\ngo 1.27.1\n",
		"mise.toml":   "[tools]\ngo = \"1.27.1\"\n",
		"main.go":     "package main\nfunc main() {}\n",
		"settings.go": "package main\nvar settingsVersion = 1\n",
	} {
		p := filepath.Join(root, rel)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		if err := os.Chtimes(p, baseTime, baseTime); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	writeStub := func(name, content string) {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
	}

	writeStub("mise", fmt.Sprintf(`#!/usr/bin/env bash
if [[ "${1:-}" == "which" && "${2:-}" == "go" ]]; then
  echo "%s/go"
  exit 0
fi
if [[ "${1:-}" == "activate" ]]; then
  echo ":"
  exit 0
fi
exit 0
`, binDir))

	writeStub("go", `#!/usr/bin/env bash
printf 'go %s\n' "$*" >> "$STUB_TRACE_FILE"
case "${1:-}" in
  build) exit "${STUB_GO_BUILD_EXIT:-0}" ;;
  test)  exit "${STUB_GO_TEST_EXIT:-0}" ;;
  list)
    printf '%s\n' \
      "example.com/hostern-sandbox" \
      "example.com/hostern-sandbox/internal/terminal" \
      "example.com/hostern-sandbox/internal/terminal/internal/pty" \
      "example.com/hostern-sandbox/internal/terminal/internal/vt"
    exit 0
    ;;
  *)     exit 0 ;;
esac
`)

	if !cfg.OmitMygoStub {
		writeStub("mygo", `#!/usr/bin/env bash
printf 'mygo %s\n' "$*" >> "$STUB_TRACE_FILE"
if [[ "${STUB_MYGO_EXIT:-0}" -ne 0 ]]; then
  exit "${STUB_MYGO_EXIT}"
fi
if [[ "${STUB_MYGO_SKIP_CREATE:-0}" -eq 1 ]]; then
  exit 0
fi
arch="$(uname -m)"
app="$STUB_ROOT/dist/darwin-$arch/Hostern.app"
mkdir -p "$app/Contents/MacOS"
printf '#!/usr/bin/env bash\nexit 0\n' > "$app/Contents/MacOS/Hostern"
chmod +x "$app/Contents/MacOS/Hostern"
printf '%s\n' "${STUB_MYGO_APP_VERSION:-new}" > "$app/Contents/Info.plist"
exit 0
`)
	}

	writeStub("pgrep", `#!/usr/bin/env bash
[[ -f "$STUB_HOSTERN_RUNNING_FILE" ]]
`)

	writeStub("osascript", `#!/usr/bin/env bash
printf 'osascript %s\n' "$*" >> "$STUB_TRACE_FILE"
if [[ "${STUB_OSASCRIPT_STOP_HOSTERN:-0}" -eq 1 ]]; then
  rm -f "$STUB_HOSTERN_RUNNING_FILE"
fi
exit 0
`)

	writeStub("open", `#!/usr/bin/env bash
if [[ "${1:-}" == "/dev/ptmx" ]]; then
  exit "${STUB_PTMX_EXIT:-1}"
fi
printf 'open %s\n' "$*" >> "$STUB_TRACE_FILE"
exit 0
`)

	if cfg.HosternRunning {
		if err := os.WriteFile(runningFlg, []byte("running\n"), 0o644); err != nil {
			t.Fatalf("write running flag: %v", err)
		}
	}

	return &installSandbox{
		Root:       root,
		ScriptPath: scriptDst,
		BinDir:     binDir,
		InstallDir: installDir,
		TmpDir:     tmpDir,
		HomeDir:    homeDir,
		TraceFile:  traceFile,
		RunningFlg: runningFlg,
		Arch:       arch,
		cfg:        cfg,
	}
}

func (s *installSandbox) distAppDir() string {
	return filepath.Join(s.Root, "dist", "darwin-"+s.Arch, "Hostern.app")
}

func (s *installSandbox) installedAppDir() string {
	return filepath.Join(s.InstallDir, "Hostern.app")
}

func (s *installSandbox) writeAppBundle(t *testing.T, dir, version string, mtime time.Time) {
	t.Helper()
	bin := filepath.Join(dir, "Contents", "MacOS", "Hostern")
	plist := filepath.Join(dir, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatalf("mkdir app bundle: %v", err)
	}
	if err := os.WriteFile(bin, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write bundle bin: %v", err)
	}
	if err := os.WriteFile(plist, []byte(version+"\n"), 0o644); err != nil {
		t.Fatalf("write bundle plist: %v", err)
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(bin, mtime, mtime)
		_ = os.Chtimes(plist, mtime, mtime)
		_ = os.Chtimes(dir, mtime, mtime)
	}
}

func (s *installSandbox) seedInstalledApp(t *testing.T, version string) {
	t.Helper()
	s.writeAppBundle(t, s.installedAppDir(), version, time.Time{})
}

func (s *installSandbox) seedDistApp(t *testing.T, version string, mtime time.Time) {
	t.Helper()
	s.writeAppBundle(t, s.distAppDir(), version, mtime)
}

func (s *installSandbox) installedVersion(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.installedAppDir(), "Contents", "Info.plist"))
	if err != nil {
		t.Fatalf("read installed Info.plist: %v", err)
	}
	return strings.TrimSpace(string(data))
}

func (s *installSandbox) trace(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(s.TraceFile)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatalf("read trace.log: %v", err)
	}
	return string(data)
}

func (s *installSandbox) run(ctx context.Context, args ...string) (stdout, stderr string, exitCode int, err error) {
	cmd := exec.CommandContext(ctx, s.ScriptPath, args...)
	cmd.Dir = s.Root
	boolInt := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	cmd.Env = []string{
		"PATH=" + s.BinDir + ":/usr/bin:/bin",
		"HOME=" + s.HomeDir,
		"TMPDIR=" + s.TmpDir,
		"HOSTERN_INSTALL_DIR=" + s.InstallDir,
		"STUB_ROOT=" + s.Root,
		"STUB_TRACE_FILE=" + s.TraceFile,
		"STUB_GO_BUILD_EXIT=" + fmt.Sprintf("%d", s.cfg.GoBuildExit),
		"STUB_GO_TEST_EXIT=" + fmt.Sprintf("%d", s.cfg.GoTestExit),
		"STUB_MYGO_EXIT=" + fmt.Sprintf("%d", s.cfg.MygoExit),
		"STUB_MYGO_SKIP_CREATE=" + boolInt(s.cfg.MygoSkipCreate),
		"STUB_MYGO_APP_VERSION=" + s.cfg.MygoAppVersion,
		"STUB_PTMX_EXIT=" + fmt.Sprintf("%d", s.cfg.PtmxExit),
		"STUB_OSASCRIPT_STOP_HOSTERN=" + boolInt(s.cfg.OsascriptStopHost),
		"STUB_HOSTERN_RUNNING_FILE=" + s.RunningFlg,
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return outBuf.String(), errBuf.String(), ee.ExitCode(), err
		}
		return outBuf.String(), errBuf.String(), -1, err
	}
	return outBuf.String(), errBuf.String(), 0, nil
}
