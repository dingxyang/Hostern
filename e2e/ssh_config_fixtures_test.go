//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
)

type fixtureEntry struct {
	ID                  string   `json:"id"`
	Parent              string   `json:"parent,omitempty"`
	Kind                string   `json:"kind"`
	Name                string   `json:"name"`
	Host                string   `json:"host,omitempty"`
	User                string   `json:"user,omitempty"`
	Port                int      `json:"port,omitempty"`
	IdentityFile        string   `json:"identityFile,omitempty"`
	Path                string   `json:"path,omitempty"`
	StartupCommand      string   `json:"startupCommand,omitempty"`
	ServerAliveInterval int      `json:"serverAliveInterval,omitempty"`
	ProxyJump           string   `json:"proxyJump,omitempty"`
	PortForwards        []string `json:"portForwards,omitempty"`
	ExtraSSHArgs        []string `json:"extraSSHArgs,omitempty"`
	InProjects          bool     `json:"inProjects,omitempty"`
	HiddenInProjects    bool     `json:"hiddenInProjects,omitempty"`
	ProjectTitle        string   `json:"projectTitle,omitempty"`
	ProjectIcon         string   `json:"projectIcon,omitempty"`
	ProjectImage        string   `json:"projectImage,omitempty"`
}

type fixtureSettings struct {
	Appearance          string                  `json:"appearance"`
	ThemeStyle          string                  `json:"themeStyle,omitempty"`
	TerminalTheme       string                  `json:"terminalTheme,omitempty"`
	InterfaceFont       string                  `json:"interfaceFont"`
	InterfaceFontSize   string                  `json:"interfaceFontSize"`
	InterfaceFontBold   bool                    `json:"interfaceFontBold,omitempty"`
	TerminalFontBold    bool                    `json:"terminalFontBold,omitempty"`
	Language            string                  `json:"language"`
	TerminalFont        string                  `json:"terminalFont"`
	TerminalFontSize    string                  `json:"terminalFontSize"`
	SkipStartupTerminal bool                    `json:"skipStartupTerminal,omitempty"`
	Shortcuts           []string                `json:"shortcuts,omitempty"`
	AgentArguments      [2]string               `json:"agentArguments,omitempty"`
	QuickCommands       []fixtureQC             `json:"quickCommands,omitempty"`
	SelectedConnection  string                  `json:"selectedConnection,omitempty"`
	SFTPFavorites       map[string][]fixtureFav `json:"sftpFavorites,omitempty"`
}

type fixtureQC struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

type fixtureFav struct {
	Path string `json:"path"`
	File bool   `json:"file,omitempty"`
}

type fixtureState struct {
	SelectedConnection string                  `json:"selectedConnection,omitempty"`
	SFTPFavorites      map[string][]fixtureFav `json:"sftpFavorites,omitempty"`
	RecentConnections  []string                `json:"recentConnections,omitempty"`
	SidebarWidth       float32                 `json:"sidebarWidth,omitempty"`
	SidebarHidden      bool                    `json:"sidebarHidden,omitempty"`
	ProjectView        bool                    `json:"projectView,omitempty"`
	ProjectID          string                  `json:"projectID,omitempty"`
}

func resolveGitBranchFixture(dir string) string {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	gitDir := dotGit
	if !info.IsDir() {
		raw, err := os.ReadFile(dotGit)
		if err != nil {
			return ""
		}
		line := strings.TrimSpace(string(raw))
		target, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return ""
		}
		target = strings.TrimSpace(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		gitDir = filepath.Clean(target)
	}
	headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(headRaw))
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return branch
		}
		return ref
	}
	if len(head) >= 7 {
		return head[:7]
	}
	return head
}

func scanSSHIdentityNamesFixture(sshDir string) []string {
	entries, err := os.ReadDir(sshDir)
	if err != nil {
		return nil
	}
	headers := []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----",
		"-----BEGIN ENCRYPTED PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN EC PRIVATE KEY-----",
		"-----BEGIN DSA PRIVATE KEY-----",
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasSuffix(name, ".pub") {
			continue
		}
		hasCtrl := false
		for _, r := range name {
			if unicode.IsControl(r) {
				hasCtrl = true
				break
			}
		}
		if hasCtrl {
			continue
		}
		f, err := os.Open(filepath.Join(sshDir, name))
		if err != nil {
			continue
		}
		buf := make([]byte, 64)
		n, _ := f.Read(buf)
		_ = f.Close()
		head := string(buf[:n])
		for _, h := range headers {
			if strings.Contains(head, h) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

func TestFixtures_JSONSchemasConnectionsSettingsState(t *testing.T) {
	env := newIsolatedFSOnlyEnv(t)

	iconPath := filepath.Join(env.Root, "icon.png")
	writeTestPNG(t, iconPath, 64, 64, color.RGBA{R: 0x22, G: 0x66, B: 0xaa, A: 0xff})
	rawPNG, err := os.ReadFile(iconPath)
	if err != nil {
		t.Fatal(err)
	}
	b64PNG := base64.StdEncoding.EncodeToString(rawPNG)
	if len(b64PNG) > 32768 {
		t.Fatalf("64x64 PNG base64 exceeded 32 KiB: %d", len(b64PNG))
	}

	localDir := filepath.Join(env.Root, "workspace")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}

	entries := []fixtureEntry{
		{ID: "cat-1", Kind: "category", Name: "Production"},
		{
			ID:                  "ssh-1",
			Parent:              "cat-1",
			Kind:                "ssh",
			Name:                "Web01",
			Host:                "10.0.0.10",
			User:                "deploy",
			Port:                2222,
			IdentityFile:        "~/.ssh/id_ed25519",
			ServerAliveInterval: 30,
			ProxyJump:           "bastion",
			PortForwards:        []string{"-L 8080:127.0.0.1:80"},
			ExtraSSHArgs:        []string{"-o", "StrictHostKeyChecking=accept-new"},
		},
		{
			ID:           "loc-1",
			Kind:         "local",
			Name:         "Hostern",
			Path:         localDir,
			InProjects:   true,
			ProjectTitle: "Hostern",
			ProjectIcon:  "H",
			ProjectImage: b64PNG,
		},
	}

	connPath := filepath.Join(env.AppSupport, "connections.json")
	connBytes, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(connPath, connBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var gotEntries []fixtureEntry
	rawConn, _ := os.ReadFile(connPath)
	if err := json.Unmarshal(rawConn, &gotEntries); err != nil {
		t.Fatalf("unmarshal connections.json: %v", err)
	}
	if len(gotEntries) != 3 || gotEntries[1].Port != 2222 || gotEntries[1].ProxyJump != "bastion" || gotEntries[2].ProjectImage != b64PNG {
		t.Fatalf("connections.json roundtrip mismatch: %+v", gotEntries)
	}

	settings := fixtureSettings{
		Appearance:          "dark",
		ThemeStyle:          "ocean",
		TerminalTheme:       "Catppuccin Mocha",
		InterfaceFont:       "System Default",
		InterfaceFontSize:   "13",
		Language:            "en",
		TerminalFont:        "Menlo",
		TerminalFontSize:    "13",
		SkipStartupTerminal: true,
		Shortcuts:           []string{"⌘T", "⌘W", "⌘⇧B", "⌘,"},
		QuickCommands:       []fixtureQC{{Name: "Logs", Command: "tail -f /var/log/syslog"}},
	}
	setBytes, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	setPath := filepath.Join(env.AppSupport, "settings.json")
	if err := os.WriteFile(setPath, setBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(setBytes, &rawMap); err != nil {
		t.Fatal(err)
	}
	if ap, ok := rawMap["appearance"].(string); !ok || ap != "dark" {
		t.Fatalf("appearance must be string enum, got %T (%v)", rawMap["appearance"], rawMap["appearance"])
	}

	st := fixtureState{
		SelectedConnection: "ssh-1",
		SFTPFavorites:      map[string][]fixtureFav{"ssh-1": {{Path: "/var/www", File: false}}},
		RecentConnections:  []string{"ssh-1", "loc-1"},
		SidebarWidth:       240,
		ProjectView:        true,
		ProjectID:          "loc-1",
	}
	stBytes, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	stPath := filepath.Join(env.AppSupport, "state.json")
	if err := os.WriteFile(stPath, stBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var gotState fixtureState
	if err := json.Unmarshal(stBytes, &gotState); err != nil {
		t.Fatalf("unmarshal state.json: %v", err)
	}
	if gotState.SelectedConnection != "ssh-1" || !gotState.ProjectView || gotState.SidebarWidth != 240 {
		t.Fatalf("state.json roundtrip mismatch: %+v", gotState)
	}
}

func TestFixtures_SSHConfigRecursiveInclude(t *testing.T) {
	env := newIsolatedFSOnlyEnv(t)

	writeSSHConfigFixture(t, env.SSHDir, map[string]string{
		"config": `Include conf.d/*.conf

Host bastion
  HostName jump.example.com
  User ops
  Port 2202
  IdentityFile ~/.ssh/id_ed25519
`,
		"conf.d/prod.conf": `Host web-1 web-primary
  HostName 10.20.30.40
  User deploy
  ProxyJump bastion
  ServerAliveInterval 60
  LocalForward 8080 127.0.0.1:80
  RemoteForward 9090 localhost:9000
  DynamicForward 1080
`,
		"id_ed25519":     "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n",
		"id_ed25519.pub": "ssh-ed25519 AAAA test@host\n",
		"legacy_rsa":     "-----BEGIN RSA PRIVATE KEY-----\nBBBB\n-----END RSA PRIVATE KEY-----\n",
	})

	info, err := os.Stat(filepath.Join(env.SSHDir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("~/.ssh/config perm = %o, want 0600", info.Mode().Perm())
	}

	globbed, err := filepath.Glob(filepath.Join(env.SSHDir, "conf.d", "*.conf"))
	if err != nil || len(globbed) != 1 || filepath.Base(globbed[0]) != "prod.conf" {
		t.Fatalf("Include glob = %v err=%v", globbed, err)
	}
	content, err := os.ReadFile(globbed[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"web-1 web-primary", "ProxyJump bastion", "ServerAliveInterval 60", "LocalForward", "RemoteForward", "DynamicForward"} {
		if !strings.Contains(string(content), token) {
			t.Fatalf("prod.conf missing %q", token)
		}
	}
}

func TestFixtures_GitHeadBranchFixtures(t *testing.T) {
	root := t.TempDir()

	mainDir := filepath.Join(root, "repo-main")
	initGitFixture(t, mainDir, "ref: refs/heads/main\n")
	if got := resolveGitBranchFixture(mainDir); got != "main" {
		t.Fatalf("main repo branch = %q, want %q", got, "main")
	}

	slashDir := filepath.Join(root, "repo-slash")
	initGitFixture(t, slashDir, "ref: refs/heads/feat/ssh-config\n")
	if got := resolveGitBranchFixture(slashDir); got != "feat/ssh-config" {
		t.Fatalf("slash branch = %q, want %q", got, "feat/ssh-config")
	}

	detachedDir := filepath.Join(root, "repo-detached")
	initGitFixture(t, detachedDir, "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678\n")
	if got := resolveGitBranchFixture(detachedDir); got != "a1b2c3d" {
		t.Fatalf("detached HEAD = %q, want %q", got, "a1b2c3d")
	}

	wtBase := filepath.Join(root, "repo-wt")
	wtGitDir := filepath.Join(root, "main-bare.git", "worktrees", "wt1")
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "HEAD"), []byte("ref: refs/heads/hotfix/sftp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtBase, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtBase, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitBranchFixture(wtBase); got != "hotfix/sftp" {
		t.Fatalf("worktree branch = %q, want %q", got, "hotfix/sftp")
	}

	nonGit := filepath.Join(root, "plain-dir")
	if err := os.MkdirAll(nonGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitBranchFixture(nonGit); got != "" {
		t.Fatalf("non-git branch = %q, want empty", got)
	}
}

func TestFixtures_PNGIconBoundaryFixtures(t *testing.T) {
	dir := t.TempDir()

	p64 := filepath.Join(dir, "icon64.png")
	writeTestPNG(t, p64, 64, 64, color.RGBA{R: 0x10, G: 0x80, B: 0x40, A: 0xff})
	raw64, _ := os.ReadFile(p64)
	cfg64, fmtName, err := image.DecodeConfig(bytes.NewReader(raw64))
	if err != nil || fmtName != "png" || cfg64.Width != 64 || cfg64.Height != 64 {
		t.Fatalf("64x64 decode config = %+v %q err=%v", cfg64, fmtName, err)
	}
	if b64 := base64.StdEncoding.EncodeToString(raw64); len(b64) > 32768 {
		t.Fatalf("64x64 base64 length %d exceeds 32768", len(b64))
	}

	p128 := filepath.Join(dir, "icon128x64.png")
	writeTestPNG(t, p128, 128, 64, color.RGBA{R: 0xff, G: 0x00, B: 0x00, A: 0xff})
	raw128, _ := os.ReadFile(p128)
	cfg128, _, err := image.DecodeConfig(bytes.NewReader(raw128))
	if err != nil || cfg128.Width != 128 || cfg128.Height != 64 {
		t.Fatalf("128x64 decode config = %+v err=%v", cfg128, err)
	}

	p4097 := filepath.Join(dir, "oversized.png")
	writeTestPNG(t, p4097, 4097, 1, color.RGBA{R: 0, G: 0, B: 0, A: 255})
	raw4097, _ := os.ReadFile(p4097)
	cfg4097, _, err := image.DecodeConfig(bytes.NewReader(raw4097))
	if err != nil || cfg4097.Width != 4097 {
		t.Fatalf("4097x1 decode config = %+v err=%v", cfg4097, err)
	}

	corrupt := filepath.Join(dir, "corrupt.png")
	if err := os.WriteFile(corrupt, []byte("not-a-png-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader([]byte("not-a-png-payload"))); err == nil {
		t.Fatalf("corrupt bytes unexpectedly decoded as image")
	}
	_ = png.BestCompression
}

func TestSmoke_CompiledBinaryIsolatedLaunch(t *testing.T) {
	// Resolve the module cache before this test isolates HOME.
	modCache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	env := newIsolatedEnv(t)
	libPath := findGhosttyLib(t)
	root := repoRoot(t)

	binPath := filepath.Join(env.Root, "Hostern")
	goCache := filepath.Join(env.Root, "gocache")
	if err := os.MkdirAll(goCache, 0o755); err != nil {
		t.Fatal(err)
	}

	buildCtx, buildCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer buildCancel()
	buildCmd := exec.CommandContext(buildCtx, "go", "build", "-o", binPath, ".")
	buildCmd.Dir = root
	buildCmd.Env = append(os.Environ(), "GOCACHE="+goCache, "GOMODCACHE="+strings.TrimSpace(string(modCache)))
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build -o %s . failed: %v\n%s", binPath, err, string(out))
	}

	seedSettings, err := json.Marshal(fixtureSettings{
		Appearance:          "system",
		InterfaceFont:       "System Default",
		InterfaceFontSize:   "13",
		Language:            "en",
		TerminalFont:        "Menlo",
		TerminalFontSize:    "13",
		SkipStartupTerminal: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.AppSupport, "settings.json"), seedSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	runCtx, runCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer runCancel()
	runCmd := exec.CommandContext(runCtx, binPath)
	runCmd.Dir = env.Home
	runCmd.Env = []string{
		"HOME=" + env.Home,
		"XDG_CONFIG_HOME=" + env.XDGConfig,
		"TMPDIR=" + env.TmpDir,
		"MYGO_GHOSTTY_VT=" + libPath,
		"PATH=/usr/bin:/bin",
	}
	var stderr bytes.Buffer
	runCmd.Stderr = &stderr
	runErr := runCmd.Run()

	errStr := stderr.String()
	if strings.Contains(errStr, "panic:") || strings.Contains(errStr, "fatal error:") {
		t.Fatalf("Hostern binary panicked/fatal on launch:\n%s", errStr)
	}
	if runErr != nil && !errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Hostern binary exited unexpectedly before timeout: err=%v stderr=%q", runErr, errStr)
	}
}

func TestFixtures_SSHConfigIncludeCycleAndWildcards(t *testing.T) {
	env := newIsolatedFSOnlyEnv(t)
	writeSSHConfigFixture(t, env.SSHDir, map[string]string{
		"config": `Include a.conf

Host *.prod
  User prod-ops

Host *
  ServerAliveInterval 15
`,
		"a.conf":    "Include b.conf\nHost app-a\n  HostName 10.0.1.1\n",
		"b.conf":    "Include a.conf\nInclude self.conf\nHost app-b\n  HostName 10.0.1.2\n",
		"self.conf": "Include self.conf\nHost app-self\n  HostName 10.0.1.3\n",
	})

	// Walk include graph with visited guard to verify cycle fixtures are well-formed and terminate cleanly.
	visited := map[string]bool{}
	var hosts []string
	var walk func(rel string)
	walk = func(rel string) {
		abs := filepath.Clean(filepath.Join(env.SSHDir, rel))
		if visited[abs] {
			return
		}
		visited[abs] = true
		data, err := os.ReadFile(abs)
		if err != nil {
			t.Fatalf("read %s: %v", abs, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(strings.TrimSpace(line))
			if len(fields) >= 2 && strings.EqualFold(fields[0], "Include") {
				walk(fields[1])
			} else if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
				hosts = append(hosts, fields[1:]...)
			}
		}
	}
	walk("config")

	if len(visited) != 4 {
		t.Fatalf("visited %d files, want 4", len(visited))
	}
	if !strings.Contains(strings.Join(hosts, ","), "*.prod") || !strings.Contains(strings.Join(hosts, ","), "app-self") {
		t.Fatalf("unexpected collected hosts: %v", hosts)
	}
}

func TestFixtures_MalformedAndCyclicConnectionsJSON(t *testing.T) {
	cases := map[string][]fixtureEntry{
		"duplicate_ids": {
			{ID: "dup", Kind: "category", Name: "One"},
			{ID: "dup", Kind: "ssh", Name: "Two", Host: "example.com", Port: 22},
		},
		"dangling_parent": {
			{ID: "ssh-1", Parent: "missing-cat", Kind: "ssh", Name: "Web", Host: "example.com", Port: 22},
		},
		"non_category_parent": {
			{ID: "ssh-parent", Kind: "ssh", Name: "ParentSSH", Host: "a.example.com", Port: 22},
			{ID: "ssh-child", Parent: "ssh-parent", Kind: "ssh", Name: "Child", Host: "b.example.com", Port: 22},
		},
		"parent_cycle": {
			{ID: "cat-a", Parent: "cat-b", Kind: "category", Name: "A"},
			{ID: "cat-b", Parent: "cat-a", Kind: "category", Name: "B"},
		},
	}

	for name, list := range cases {
		raw, err := json.Marshal(list)
		if err != nil {
			t.Fatalf("%s marshal: %v", name, err)
		}
		var decoded []fixtureEntry
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("%s unmarshal: %v", name, err)
		}
		if len(decoded) != len(list) {
			t.Fatalf("%s decoded len = %d, want %d", name, len(decoded), len(list))
		}
	}
}

func TestFixtures_LegacySettingsMigrationPayload(t *testing.T) {
	env := newIsolatedFSOnlyEnv(t)
	legacy := `{
  "appearance": "system",
  "interfaceFont": "System Default",
  "interfaceFontSize": "13",
  "language": "zh-Hans",
  "terminalFont": "Menlo",
  "terminalFontSize": "13",
  "selectedConnection": "ssh-prod",
  "sftpFavorites": {
    "ssh-prod": [
      {"path": "/etc/nginx", "file": false},
      {"path": "/etc/nginx/nginx.conf", "file": true}
    ]
  }
}`
	p := filepath.Join(env.AppSupport, "settings.json")
	if err := os.WriteFile(p, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	var s fixtureSettings
	data, _ := os.ReadFile(p)
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("unmarshal legacy settings: %v", err)
	}
	if s.Appearance != "system" || s.Language != "zh-Hans" || s.SelectedConnection != "ssh-prod" {
		t.Fatalf("legacy settings fields mismatch: %+v", s)
	}
	if favs := s.SFTPFavorites["ssh-prod"]; len(favs) != 2 || favs[0].File || !favs[1].File {
		t.Fatalf("legacy sftpFavorites mismatch: %+v", favs)
	}
}

func TestFixtures_GitWorktreeRelativeAndBrokenGitdir(t *testing.T) {
	root := t.TempDir()

	// Relative gitdir with CRLF.
	relGitDir := filepath.Join(root, ".git", "worktrees", "w1")
	if err := os.MkdirAll(relGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relGitDir, "HEAD"), []byte("ref: refs/heads/release/v2\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(root, "wt-rel")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: ../.git/worktrees/w1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitBranchFixture(wtDir); got != "release/v2" {
		t.Fatalf("relative CRLF worktree branch = %q, want %q", got, "release/v2")
	}

	// Broken/missing gitdir target must return "" gracefully.
	brokenDir := filepath.Join(root, "wt-broken")
	if err := os.MkdirAll(brokenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, ".git"), []byte("gitdir: ./nonexistent-gitdir\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitBranchFixture(brokenDir); got != "" {
		t.Fatalf("broken worktree branch = %q, want empty", got)
	}
}

func TestFixtures_SSHPrivateKeyHeaderDetection(t *testing.T) {
	env := newIsolatedFSOnlyEnv(t)
	writeSSHConfigFixture(t, env.SSHDir, map[string]string{
		"key_openssh":     "-----BEGIN OPENSSH PRIVATE KEY-----\nxxx\n",
		"key_pkcs8":       "-----BEGIN PRIVATE KEY-----\nxxx\n",
		"key_encrypted":   "-----BEGIN ENCRYPTED PRIVATE KEY-----\nxxx\n",
		"key_rsa":         "-----BEGIN RSA PRIVATE KEY-----\nxxx\n",
		"key_ec":          "-----BEGIN EC PRIVATE KEY-----\nxxx\n",
		"key_dsa":         "-----BEGIN DSA PRIVATE KEY-----\nxxx\n",
		"key_openssh.pub": "ssh-ed25519 AAAA ignored\n",
		"known_hosts":     "example.com ssh-ed25519 AAAA\n",
		"bad\nkey":        "-----BEGIN OPENSSH PRIVATE KEY-----\nxxx\n",
	})

	got := scanSSHIdentityNamesFixture(env.SSHDir)
	want := []string{"key_dsa", "key_ec", "key_encrypted", "key_openssh", "key_pkcs8", "key_rsa"}
	if len(got) != len(want) {
		t.Fatalf("detected keys = %q, want %q", got, want)
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(got, ","), w) {
			t.Fatalf("missing key %q in %q", w, got)
		}
	}
}
