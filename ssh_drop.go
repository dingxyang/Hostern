package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

type sshDropUpload struct {
	cancel    context.CancelFunc
	active    bool
	total     int
	current   string
	doneBytes int64
	totBytes  int64
	errText   string
	infoText  string
}

func (u *sshDropUpload) cancelUpload() {
	if u == nil {
		return
	}
	u.active = false
	if u.cancel != nil {
		u.cancel()
		u.cancel = nil
	}
}

func formatDroppedPaths(paths []string) string {
	var quoted []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		quoted = append(quoted, shellQuote(p))
	}
	return strings.Join(quoted, " ")
}

func shortDropID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	}
	return hex.EncodeToString(b[:])
}

func createRemoteDropDir(client *sftp.Client, id string) (string, error) {
	if client == nil {
		return "", errors.New("sftp client is nil")
	}
	tmpDir := path.Join("/tmp", "hostern-drop-"+id)
	if err := client.MkdirAll(tmpDir); err == nil {
		return tmpDir, nil
	}
	home, err := client.Getwd()
	if err != nil || !validRemoteDirectory(home) {
		return "", fmt.Errorf("create remote drop directory: %w", err)
	}
	fallback := path.Join(home, ".cache", "hostern-drop", id)
	if err := client.MkdirAll(fallback); err != nil {
		return "", err
	}
	return fallback, nil
}

func uploadPathsToLocation(ctx context.Context, target sftpfs.Location, paths []string, onProgress func(name string, done, total int64)) ([]string, error) {
	var remotePaths []string
	for _, fullPath := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Stat(fullPath)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(fullPath)
		if !sftpfs.ValidFileName(name) {
			continue
		}
		destName := name
		if _, err := target.Stat(name); err == nil {
			candidate, uerr := sftpfs.UniqueName(ctx, target, name, info.IsDir())
			if uerr != nil {
				return nil, uerr
			}
			destName = candidate
		}
		srcLoc := sftpfs.Location{Dir: filepath.Dir(fullPath)}
		var itemProgress sftpfs.ProgressFunc
		if onProgress != nil {
			itemName := name
			itemProgress = func(done, total int64) {
				onProgress(itemName, done, total)
			}
		}
		if info.IsDir() {
			err = sftpfs.CopyDirectoryWithProgress(ctx, srcLoc, target, name, destName, itemProgress)
		} else if info.Mode().IsRegular() {
			err = sftpfs.CopyFileWithProgress(ctx, srcLoc, target, name, destName, false, itemProgress)
		} else {
			continue
		}
		if err != nil {
			return nil, err
		}
		remotePaths = append(remotePaths, target.Resolve(destName))
	}
	return remotePaths, nil
}

func (a *localTerm) handleTerminalFileDrop(s *session, node *paneNode, paths []string) {
	if s == nil || node == nil || node.term == nil || len(paths) == 0 {
		return
	}
	select {
	case <-node.term.Done():
		return
	default:
	}

	entry, isHost := a.sessionHostEntry(s, node)
	if !isHost || entry.Kind != store.Host {
		if text := formatDroppedPaths(paths); text != "" {
			node.term.Paste(text)
			s.setActivePane(node)
			a.focusActiveTerminal()
		}
		return
	}

	if node.dropUpload != nil && node.dropUpload.active {
		return
	}
	if s.master == nil || s.master.socket == "" {
		node.dropUpload = &sshDropUpload{
			errText: a.tr("当前 SSH 会话未启用复用通道，无法拖入上传。", "SSH multiplexing is unavailable for this session; cannot upload dropped files."),
		}
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	up := &sshDropUpload{
		cancel: cancel,
		active: true,
		total:  len(paths),
	}
	node.dropUpload = up
	socket := s.master.socket
	host := entry.Host
	termRef := node.term
	dropID := shortDropID()
	copiedPaths := append([]string(nil), paths...)

	go func() {
		defer cancel()
		client, err := dialFiles(ctx, socket, host, termRef.Done())
		var remotePaths []string
		if err == nil {
			defer client.Close()
			var remoteDir string
			remoteDir, err = createRemoteDropDir(client, dropID)
			if err == nil {
				target := sftpfs.Location{Client: client, Dir: remoteDir}
				var lastTick time.Time
				remotePaths, err = uploadPathsToLocation(ctx, target, copiedPaths, func(name string, done, total int64) {
					now := time.Now()
					if !lastTick.IsZero() && now.Sub(lastTick) < 80*time.Millisecond && done < total {
						return
					}
					lastTick = now
					publish := func() {
						if node.dropUpload == up && up.active {
							up.current = name
							up.doneBytes = done
							up.totBytes = total
						}
					}
					if a.update != nil {
						a.update(publish)
					}
				})
			}
		}

		finish := func() {
			if !slices.Contains(a.workspace.tabs, s) || (s.rootPane != nil && !s.rootPane.contains(node)) {
				return
			}
			if node.dropUpload != up {
				return
			}
			up.active = false
			up.cancel = nil
			if errors.Is(err, context.Canceled) {
				node.dropUpload = nil
				return
			}
			if err != nil {
				up.errText = a.tr("拖入上传失败：", "Drop upload failed: ") + a.formatError(err)
				return
			}
			if len(remotePaths) == 0 {
				node.dropUpload = nil
				return
			}
			if node.term == termRef {
				select {
				case <-termRef.Done():
				default:
					termRef.Paste(formatDroppedPaths(remotePaths))
					s.setActivePane(node)
					if a.workspace.active == s && !a.hasOpenModal() {
						a.focusActiveTerminal()
					}
				}
			}
			up.infoText = fmt.Sprintf(a.tr("已上传 %d 项并插入远端路径", "Uploaded %d item(s) and inserted remote path(s)"), len(remotePaths))
			if a.update != nil {
				time.AfterFunc(4*time.Second, func() {
					a.update(func() {
						if node.dropUpload == up && !up.active && up.errText == "" {
							node.dropUpload = nil
						}
					})
				})
			}
		}
		if a.update != nil {
			a.update(finish)
		} else {
			finish()
		}
	}()
}

func (a *localTerm) renderPaneDropBanner(c *ui.Context, node *paneNode) {
	if node == nil || node.dropUpload == nil {
		return
	}
	up := node.dropUpload
	theme := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(10).Padding(6, 12).Background(theme.Surface).FillWidth().Shrink(0).Children(func() {
		if up.active {
			msg := fmt.Sprintf(a.tr("正在上传 %d 项到远端临时目录…", "Uploading %d item(s) to remote temp dir…"), up.total)
			if up.current != "" {
				if up.totBytes > 0 {
					pct := min(100, int(up.doneBytes*100/up.totBytes))
					msg = fmt.Sprintf(a.tr("正在上传 %s (%d%%)…", "Uploading %s (%d%%)…"), up.current, pct)
				} else {
					msg = fmt.Sprintf(a.tr("正在上传 %s…", "Uploading %s…"), up.current)
				}
			}
			ui.Text(c, msg).SingleLine().FontSize(11).TextColor(theme.TextMuted).Grow(1).MinWidth(0)
			ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() {
				up.cancelUpload()
				if node.dropUpload == up {
					node.dropUpload = nil
				}
			})
			return
		}
		if up.errText != "" {
			ui.Text(c, up.errText).SingleLine().FontSize(11).TextColor(theme.Danger).Grow(1).MinWidth(0).Tooltip(up.errText)
			ui.Button(c, a.tr("关闭", "Dismiss")).OnClick(func() {
				if node.dropUpload == up {
					node.dropUpload = nil
				}
			})
			return
		}
		if up.infoText != "" {
			ui.Text(c, up.infoText).SingleLine().FontSize(11).TextColor(theme.TextMuted).Grow(1).MinWidth(0)
			ui.Button(c, a.tr("关闭", "Dismiss")).OnClick(func() {
				if node.dropUpload == up {
					node.dropUpload = nil
				}
			})
		}
	})
}
