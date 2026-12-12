package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/sshconfig"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

type fileSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	localOnly      bool
	socket         string
	initialRemote  string
	local          filePane
	remote         filePane
	client         *sftp.Client
	connectErr     error
	busy           bool
	status         string
	form           *fileForm
	transferring   bool
	transferCancel context.CancelFunc
	transferName   string
	transferDone   int64
	transferTotal  int64
	transferRate   float64
	transferStart  time.Time
}

type filePane struct {
	sftpfs.Pane
	list ui.ListState
}

func (a *localTerm) launchLocalFiles(dir, entryID string) {
	if !filepath.IsAbs(dir) {
		var err error
		dir, err = os.UserHomeDir()
		if err != nil {
			a.workspace.terminalErrors = append(a.workspace.terminalErrors,
				a.tr("无法获取用户主目录：", "Could not find your home directory: ")+a.formatError(err))
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &fileSession{ctx: ctx, cancel: cancel, localOnly: true}
	f.local.Show(dir, nil)
	s := &session{entryID: entryID, name: a.tr("本地文件管理", "Local File Manager"), kind: store.Local, files: f}
	a.workspace.tabs = append(a.workspace.tabs, s)
	a.activate(s)
	a.refreshFiles(f, &f.local, dir, nil)
}

func (a *localTerm) launchSFTP(e store.Entry) {
	a.launchSFTPAt(e, "")
}

func (a *localTerm) launchSFTPAt(e store.Entry, remoteDir string) {
	if e.Kind != store.Host {
		return
	}
	e.StartupCommand = ""
	e, err := e.Validated()
	if err != nil {
		a.fileLaunchError(err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &fileSession{ctx: ctx, cancel: cancel, initialRemote: remoteDir}
	a.launchSession(e, f)
}

func validRemoteDirectory(dir string) bool {
	return path.IsAbs(dir) && !strings.ContainsRune(dir, 0)
}

func readInitialRemote(loc sftpfs.Location, requested string) (dir string, items []os.FileInfo, usedFallback bool, err error) {
	if validRemoteDirectory(requested) {
		dir, items, err = loc.ReadDir(requested)
		if err == nil {
			return dir, items, false, nil
		}
		usedFallback = true
	}
	dir, items, err = loc.ReadDir(".")
	return
}

func (a *localTerm) fileLaunchError(err error) {
	a.workspace.terminalErrors = append(a.workspace.terminalErrors, a.tr("无法打开 SFTP：", "Could not open SFTP: ")+a.formatError(err))
}

func (a *localTerm) connectFiles(s *session, host string) {
	f, term := s.files, s.term
	a.runTask(func() func() {
		home, err := os.UserHomeDir()
		var items []os.FileInfo
		if err == nil {
			home, items, err = (sftpfs.Location{}).ReadDir(home)
		}
		return func() {
			if f.ctx.Err() != nil {
				return
			}
			f.local.Show(home, items)
			if err != nil {
				f.status = a.formatError(err)
			}
		}
	})
	// The PTY starts SSH when first rendered. Wait independently of the UI thread.
	go func() {
		client, err := dialFiles(f.ctx, f.socket, host, term.Done())
		var dir string
		var items []os.FileInfo
		var usedFallback bool
		if err == nil {
			dir, items, usedFallback, err = readInitialRemote(sftpfs.Location{Client: client}, f.initialRemote)
		}
		if err != nil && client != nil {
			_ = client.Close()
			client = nil
		}
		if f.ctx.Err() != nil {
			return
		}
		publish := func() {
			if f.ctx.Err() != nil {
				return
			}
			f.client, f.connectErr = client, err
			f.remote.Show(dir, items)
			if usedFallback && err == nil {
				f.status = a.tr("无法打开终端当前目录，已显示远程主目录。", "Could not open the terminal's current directory. Showing the remote home directory.")
			}
			if client != nil && a.workspace.active == s {
				a.workspace.focusTab = true
			}
		}
		if a.update == nil {
			publish()
			return
		}
		a.update(publish)
		if client == nil {
			return
		}
		_ = client.Wait()
		a.update(func() {
			if f.ctx.Err() == nil {
				f.client = nil
				f.connectErr = &sftpfs.Error{Code: sftpfs.ErrSFTPDisconnected}
			}
		})
	}()
}

func dialFiles(ctx context.Context, socket, host string, masterDone <-chan struct{}) (*sftp.Client, error) {
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, err := os.Stat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-masterDone:
			return nil, &sftpfs.Error{Code: sftpfs.ErrSSHSessionExited}
		case <-ticker.C:
		}
	}

	// A failed multiplex request must fail locally instead of authenticating again.
	cmd := exec.CommandContext(ctx, sshconfig.SSHBinary(), "-F", os.DevNull, "-T", "-S", socket,
		"-o", "ControlMaster=no", "-o", "ProxyCommand=false", "-s", "--", host, "sftp")
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = in.Close()
		}
	}()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = out.Close()
		}
	}()
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	client, err := sftp.NewClientPipe(out, in, sftp.UseConcurrentReads(true), sftp.UseConcurrentWrites(true))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if message := strings.TrimSpace(diagnostics.String()); message != "" {
			err = fmt.Errorf("%w: %s", err, message)
		}
		return nil, err
	}
	go func() {
		_ = client.Wait()
		_ = cmd.Wait()
	}()
	return client, nil
}
