package sysenv

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	fontsMu     sync.Mutex
	fontsLoaded bool
	fontsCache  []string
)

// LoadSystemFontsCached registers user fonts once and caches the enumerated font families.
func LoadSystemFontsCached() []string {
	fontsMu.Lock()
	defer fontsMu.Unlock()
	if !fontsLoaded {
		fontsCache = systemFontFamilies()
		fontsLoaded = true
	}
	return slices.Clone(fontsCache)
}

type ProbeOptions struct {
	CustomPaths       map[string]string
	InheritedPATH     string
	IncludeExtraDirs  bool
	IncludeLoginShell bool
	HomeDir           string
	Shell             string
}

func DefaultProbeOptions(customPaths map[string]string, extended bool) ProbeOptions {
	home, _ := os.UserHomeDir()
	return ProbeOptions{
		CustomPaths:       customPaths,
		InheritedPATH:     os.Getenv("PATH"),
		IncludeExtraDirs:  extended,
		IncludeLoginShell: extended && runtime.GOOS == "darwin",
		HomeDir:           home,
		Shell:             os.Getenv("SHELL"),
	}
}

var (
	loginShellMu        sync.Mutex
	loginShellPATHCache = make(map[string]string)
)

func ProbeExecutables(ctx context.Context, cmds []string, opts ProbeOptions) map[string]string {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	resolved := make(map[string]string, len(cmds))
	var remaining []string

	for _, cmd := range cmds {
		if custom := strings.TrimSpace(opts.CustomPaths[cmd]); custom != "" {
			if p := resolveCustomExecutable(custom, home, opts.InheritedPATH); p != "" {
				resolved[cmd] = p
			}
			continue
		}
		if p := lookPathInPATH(cmd, opts.InheritedPATH); p != "" {
			resolved[cmd] = p
			continue
		}
		remaining = append(remaining, cmd)
	}

	if len(remaining) > 0 && opts.IncludeExtraDirs {
		extraPATH := strings.Join(extraBinaryDirs(home), string(os.PathListSeparator))
		var stillMissing []string
		for _, cmd := range remaining {
			if p := lookPathInPATH(cmd, extraPATH); p != "" {
				resolved[cmd] = p
			} else {
				stillMissing = append(stillMissing, cmd)
			}
		}
		remaining = stillMissing
	}

	if len(remaining) > 0 && opts.IncludeLoginShell {
		if shellPATH := cachedLoginShellPATH(ctx, opts.Shell, home); shellPATH != "" {
			for _, cmd := range remaining {
				if p := lookPathInPATH(cmd, shellPATH); p != "" {
					resolved[cmd] = p
				}
			}
		}
	}

	return resolved
}

func resolveCustomExecutable(custom, home, pathEnv string) string {
	if custom == "~" && home != "" {
		custom = home
	} else if strings.HasPrefix(custom, "~/") && home != "" {
		custom = filepath.Join(home, custom[2:])
	}
	if strings.ContainsRune(custom, os.PathSeparator) || filepath.IsAbs(custom) {
		if isExecutableFile(custom) {
			if abs, err := filepath.Abs(custom); err == nil {
				return abs
			}
			return custom
		}
		return ""
	}
	return lookPathInPATH(custom, pathEnv)
}

func extraBinaryDirs(home string) []string {
	dirs := []string{
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/opt/local/bin",
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
		)
	}
	return dirs
}

func lookPathInPATH(file, pathEnv string) string {
	if file == "" || pathEnv == "" {
		return ""
	}
	if strings.ContainsRune(file, os.PathSeparator) {
		if isExecutableFile(file) {
			if abs, err := filepath.Abs(file); err == nil {
				return abs
			}
			return file
		}
		return ""
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, file)
		if isExecutableFile(candidate) {
			if abs, err := filepath.Abs(candidate); err == nil {
				return abs
			}
			return candidate
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func cachedLoginShellPATH(ctx context.Context, shell, home string) string {
	if shell == "" {
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		} else {
			shell = "/bin/sh"
		}
	}
	key := shell + "\x00" + home
	loginShellMu.Lock()
	cached, ok := loginShellPATHCache[key]
	loginShellMu.Unlock()
	if ok {
		return cached
	}

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, shell, "-lc", `printf "%s" "$PATH"`)
	if home != "" {
		cmd.Dir = home
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	shellPATH := strings.TrimSpace(string(out))
	loginShellMu.Lock()
	loginShellPATHCache[key] = shellPATH
	loginShellMu.Unlock()
	return shellPATH
}

// SSHIdentityNames recognizes private keys in ~/.ssh by inspecting only the beginning of each file.
func SSHIdentityNames() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return SSHIdentityNamesForHome(home)
}

func SSHIdentityNamesForHome(home string) []string {
	if home == "" {
		return nil
	}
	dir := filepath.Join(home, ".ssh")
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, file := range files {
		name := file.Name()
		if strings.HasSuffix(name, ".pub") || strings.ContainsFunc(name, unicode.IsControl) {
			continue
		}
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		var header [64]byte
		n, _ := io.ReadFull(f, header[:])
		f.Close()
		line, _, _ := strings.Cut(string(header[:n]), "\n")
		switch strings.TrimSpace(strings.TrimPrefix(line, "\ufeff")) {
		case "-----BEGIN OPENSSH PRIVATE KEY-----",
			"-----BEGIN PRIVATE KEY-----",
			"-----BEGIN ENCRYPTED PRIVATE KEY-----",
			"-----BEGIN RSA PRIVATE KEY-----",
			"-----BEGIN EC PRIVATE KEY-----",
			"-----BEGIN DSA PRIVATE KEY-----":
			names = append(names, name)
		}
	}
	return names
}

// OpenLocalPath opens a local file or directory using the system handler or editor.
// If line > 0 and an editor CLI supporting file:line is available in PATH, or on macOS
// via `open`, it opens the file accordingly.
func OpenLocalPath(target string, line, col int) error {
	if target == "" {
		return nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() && line > 0 {
		loc := target + ":" + intString(line)
		if col > 0 {
			loc += ":" + intString(col)
		}
		for _, editor := range []string{"cursor", "code"} {
			if bin, lookErr := exec.LookPath(editor); lookErr == nil {
				return exec.Command(bin, "--goto", loc).Start()
			}
		}
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("/usr/bin/open", target).Start()
	}
	return exec.Command("xdg-open", target).Start()
}

func intString(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// ReadGitBranch reads the current Git branch (or short detached HEAD commit) for dir
// by inspecting .git/HEAD directly without spawning subprocesses.
func ReadGitBranch(dir string) string {
	return RefreshGitHead(dir, GitHead{}).Branch
}

type GitHead struct {
	Branch string
	path   string
	info   os.FileInfo
}

func RefreshGitHead(dir string, old GitHead) GitHead {
	path := gitHeadPath(dir)
	if path == "" {
		return GitHead{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return GitHead{}
	}
	if old.path == path && old.info != nil && os.SameFile(old.info, info) && old.info.Size() == info.Size() && old.info.ModTime() == info.ModTime() {
		return old
	}
	return GitHead{Branch: parseGitHead(path), path: path, info: info}
}

func gitHeadPath(dir string) string {
	if dir == "" {
		return ""
	}
	cur := filepath.Clean(dir)
	for {
		gitPath := filepath.Join(cur, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			var headPath string
			if info.IsDir() {
				headPath = filepath.Join(gitPath, "HEAD")
			} else if info.Mode().IsRegular() {
				// Git worktree or submodule: ".git" file contains "gitdir: <path>"
				if data, readErr := os.ReadFile(gitPath); readErr == nil {
					line := strings.TrimSpace(string(data))
					if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
						target = strings.TrimSpace(target)
						if !filepath.IsAbs(target) {
							target = filepath.Join(cur, target)
						}
						headPath = filepath.Join(target, "HEAD")
					}
				}
			}
			if headPath != "" {
				return headPath
			}
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func parseGitHead(headPath string) string {
	data, err := os.ReadFile(headPath)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(line, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return branch
		}
		return filepath.Base(ref)
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return line
}
