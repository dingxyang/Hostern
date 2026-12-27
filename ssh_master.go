package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
)

// A lease belongs to a tab. Its panes use the same immutable socket path.
type sshMaster struct {
	socket           string
	refs             int
	mu               sync.Mutex
	dynamicForwards  []string
	canceledForwards []string
}

func (m *sshMaster) command(e store.Entry) []string {
	return slices.Insert(e.SSHCommand(), 1, "-S", m.socket, "-o", "ControlMaster=auto", "-o", "ControlPersist=60")
}

func socketParent() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp" // Leave room for OpenSSH's suffix in sockaddr_un.
}

func cleanOldSocketDirs() {
	for _, pattern := range []string{"hostern-sftp-*", "hostern-ssh-*"} {
		dirs, _ := filepath.Glob(filepath.Join(socketParent(), pattern))
		for _, dir := range dirs {
			if fi, err := os.Lstat(dir); err == nil && fi.IsDir() && time.Since(fi.ModTime()) > 24*time.Hour {
				// Remove only empty directories. An active control socket keeps its parent alive.
				_ = os.Remove(dir)
			}
		}
	}
}

func (a *localTerm) acquireMaster(e store.Entry) (*sshMaster, func(), error) {
	// Key on transport settings so edits to a host cannot reuse its old login.
	key := store.Entry{ID: e.ID, Host: e.Host, User: e.User, Port: e.Port, IdentityFile: e.IdentityFile, ProxyJump: e.ProxyJump, ServerAliveInterval: e.ServerAliveInterval, ExtraSSHArgs: e.ExtraSSHArgs, PortForwards: e.PortForwards}
	if a.masters == nil {
		a.masters = make(map[store.Entry]*sshMaster)
	}
	m := a.masters[key]
	if m == nil {
		dir, err := os.MkdirTemp(socketParent(), "hostern-ssh-")
		if err != nil {
			return nil, nil, err
		}
		m = &sshMaster{socket: filepath.Join(dir, "ssh")}
		a.masters[key] = m
	}
	m.refs++
	release := func() {
		m.refs--
		if m.refs != 0 {
			return
		}
		delete(a.masters, key)
		a.masterCleanup.Add(1)
		go func() {
			defer a.masterCleanup.Done()
			if _, err := os.Lstat(m.socket); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = exec.CommandContext(ctx, sshconfig.SSHBinary(), "-F", os.DevNull, "-S", m.socket, "-O", "exit", "--", e.Host).Run()
			}
			_ = os.RemoveAll(filepath.Dir(m.socket))
		}()
	}
	return m, sync.OnceFunc(release), nil
}
