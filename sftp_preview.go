package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/pkg/sftp"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	previewTextLimit  = 512 << 10
	previewImageLimit = 12 << 20
)

var (
	errPreviewNotText     = errors.New("not a UTF-8 text file")
	errPreviewLargeImage  = errors.New("image exceeds preview limits")
	errPreviewDecodeImage = errors.New("could not decode image")
)

type filePreviewContent struct {
	text      string
	markdown  bool
	truncated bool
	bitmap    *ui.Bitmap
	perm      os.FileMode
}

type filePreview struct {
	source      *session
	files       *fileSession
	path        string
	cancel      context.CancelFunc
	loading     bool
	startInEdit bool
	editing     bool
	focusEditor bool
	saving      bool
	draft       string
	saveStatus  string
	saveErr     string
	content     filePreviewContent
	err         error
}

func (a *localTerm) openFilePreview(source *session, item os.FileInfo) {
	var f *fileSession
	if source != nil {
		f = source.files
	}
	a.openFileSessionPreviewMode(source, f, item, false)
}

func (a *localTerm) openFileSessionPreview(source *session, f *fileSession, item os.FileInfo) {
	a.openFileSessionPreviewMode(source, f, item, false)
}

func (a *localTerm) openFileSessionEdit(source *session, f *fileSession, item os.FileInfo) {
	a.openFileSessionPreviewMode(source, f, item, true)
}

func (a *localTerm) openFileSessionPreviewMode(source *session, f *fileSession, item os.FileInfo, startInEdit bool) {
	if f == nil && source != nil {
		f = source.files
	}
	if f == nil || f.client == nil || f.busy || f.remote.Dir == "" || !item.Mode().IsRegular() || !sftpfs.ValidFileName(item.Name()) {
		return
	}
	loc := f.location(&f.remote)
	index := slices.IndexFunc(a.workspace.tabs, func(s *session) bool { return s.preview != nil })
	var tab *session
	if index < 0 {
		tab = &session{}
		a.workspace.tabs = append(a.workspace.tabs, tab)
	} else {
		tab = a.workspace.tabs[index]
		tab.preview.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	preview := &filePreview{
		source:      source,
		files:       f,
		path:        loc.Resolve(item.Name()),
		cancel:      cancel,
		loading:     true,
		startInEdit: startInEdit,
	}
	entryID := f.entryID
	if entryID == "" && source != nil {
		entryID = source.entryID
	}
	tab.entryID, tab.preview = entryID, preview
	if !tab.manualTitle {
		tab.name = a.tr("预览 · ", "Preview · ") + item.Name()
	}
	a.activate(tab)
	a.runTask(func() func() {
		defer cancel()
		content, err := readFilePreview(ctx, loc.Client, preview.path)
		return func() {
			if tab.preview == preview {
				preview.content, preview.err, preview.loading = content, err, false
				if preview.startInEdit && err == nil && content.bitmap == nil && !content.truncated {
					preview.editing = true
					preview.draft = content.text
					preview.focusEditor = true
				}
			}
		}
	})
}

func readFilePreview(ctx context.Context, client *sftp.Client, target string) (filePreviewContent, error) {
	var content filePreviewContent
	if err := ctx.Err(); err != nil {
		return content, err
	}
	info, err := client.Lstat(target)
	if err != nil {
		return content, err
	}
	if !info.Mode().IsRegular() {
		return content, &sftpfs.Error{Code: sftpfs.ErrUnsupportedFileType, Target: path.Base(target)}
	}
	content.perm = info.Mode().Perm()
	ext := strings.ToLower(path.Ext(target))
	limit := previewTextLimit
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		limit = previewImageLimit
		if info.Size() > int64(limit) {
			return content, errPreviewLargeImage
		}
	}
	if err := ctx.Err(); err != nil {
		return content, err
	}
	file, err := client.Open(target)
	if err != nil {
		return content, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(previewReader{ctx, file}, int64(limit)+1))
	if err != nil {
		return content, err
	}
	if limit == previewImageLimit {
		if len(data) > limit {
			return content, errPreviewLargeImage
		}
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width < 1 || config.Height < 1 {
			return content, errPreviewDecodeImage
		}
		if config.Width > 8192 || config.Height > 8192 || config.Width*config.Height > 16<<20 {
			return content, errPreviewLargeImage
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return content, errPreviewDecodeImage
		}
		content.bitmap = ui.NewBitmap(img)
		return content, nil
	}
	if len(data) > limit {
		end := limit
		for end > limit-utf8.UTFMax && !utf8.RuneStart(data[end]) {
			end--
		}
		data, content.truncated = data[:end], true
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return content, errPreviewNotText
	}
	content.text = strings.TrimPrefix(string(data), "\ufeff")
	content.markdown = ext == ".md" || ext == ".markdown" || ext == ".mdown"
	return content, nil
}

type previewReader struct {
	ctx context.Context
	r   io.Reader
}

func (r previewReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func writeRemoteFileAtomic(client *sftp.Client, remotePath string, data []byte, perm os.FileMode) error {
	if client == nil {
		return &sftpfs.Error{Code: sftpfs.ErrSFTPDisconnected}
	}
	dir := path.Dir(remotePath)
	stagePath := path.Join(dir, ".hostern-edit-"+rand.Text())
	out, err := client.OpenFile(stagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	_, writeErr := out.Write(data)
	closeErr := out.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = client.Remove(stagePath)
		return err
	}
	if perm != 0 {
		_ = client.Chmod(stagePath, perm)
	}
	if _, ok := client.HasExtension("posix-rename@openssh.com"); ok {
		err = client.PosixRename(stagePath, remotePath)
	} else {
		_ = client.Remove(remotePath)
		err = client.Rename(stagePath, remotePath)
	}
	if err != nil {
		_ = client.Remove(stagePath)
		return err
	}
	return nil
}

func (a *localTerm) saveFilePreview(p *filePreview) {
	if p == nil || !p.editing || p.saving || p.files == nil || p.files.client == nil {
		return
	}
	client := p.files.client
	remotePath := p.path
	payload := p.draft
	perm := p.content.perm
	p.saving = true
	p.saveErr = ""
	p.saveStatus = ""
	a.runTask(func() func() {
		err := writeRemoteFileAtomic(client, remotePath, []byte(payload), perm)
		var remoteDir string
		var remoteItems []os.FileInfo
		var dirErr error
		if err == nil && p.files.ctx.Err() == nil && p.files.remote.Dir == path.Dir(remotePath) {
			loc := p.files.location(&p.files.remote)
			remoteDir, remoteItems, dirErr = loc.ReadDir(p.files.remote.Dir)
		}
		return func() {
			p.saving = false
			if err != nil {
				p.saveErr = a.tr("保存失败：", "Save failed: ") + a.formatError(err)
				return
			}
			p.content.text = payload
			p.saveStatus = a.tr("已保存", "Saved")
			if dirErr == nil && remoteDir != "" && p.files.remote.Dir == remoteDir {
				p.files.remote.Show(remoteDir, remoteItems)
			}
		}
	})
}

func (a *localTerm) launchExternalEditorCmd(localPath string) error {
	if a.openExternalEditor != nil {
		return a.openExternalEditor(localPath)
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-t", localPath).Start()
	case "windows":
		return exec.Command("cmd", "/c", "start", "", localPath).Start()
	default:
		return exec.Command("xdg-open", localPath).Start()
	}
}

func (a *localTerm) openRemoteFileInLocalEditor(f *fileSession, remotePath string) {
	if f == nil || f.client == nil || remotePath == "" {
		return
	}
	client := f.client
	fileName := path.Base(remotePath)
	if !sftpfs.ValidFileName(fileName) {
		return
	}
	f.status = a.tr("正在准备本地编辑…", "Preparing local editor…")
	a.runTask(func() func() {
		info, err := client.Lstat(remotePath)
		if err != nil {
			return func() { f.status = a.formatError(err) }
		}
		if !info.Mode().IsRegular() {
			return func() {
				f.status = a.formatError(&sftpfs.Error{Code: sftpfs.ErrUnsupportedFileType, Target: fileName})
			}
		}
		remoteFile, err := client.Open(remotePath)
		if err != nil {
			return func() { f.status = a.formatError(err) }
		}
		data, readErr := io.ReadAll(remoteFile)
		_ = remoteFile.Close()
		if readErr != nil {
			return func() { f.status = a.formatError(readErr) }
		}
		tmpDir, err := os.MkdirTemp("", "hostern-live-edit-*")
		if err != nil {
			return func() { f.status = a.formatError(err) }
		}
		localPath := filepath.Join(tmpDir, fileName)
		if err := os.WriteFile(localPath, data, 0o600); err != nil {
			_ = os.RemoveAll(tmpDir)
			return func() { f.status = a.formatError(err) }
		}
		lastHash := sha256.Sum256(data)
		stat, _ := os.Stat(localPath)
		var lastMod time.Time
		if stat != nil {
			lastMod = stat.ModTime()
		}
		perm := info.Mode().Perm()
		if err := a.launchExternalEditorCmd(localPath); err != nil {
			_ = os.RemoveAll(tmpDir)
			return func() {
				f.status = a.tr("无法启动外部编辑器：", "Could not open external editor: ") + a.formatError(err)
			}
		}
		return func() {
			if f.ctx.Err() != nil {
				_ = os.RemoveAll(tmpDir)
				return
			}
			f.liveEditDirs = append(f.liveEditDirs, tmpDir)
			f.status = fmt.Sprintf(a.tr("正在监听本地编辑保存：%s", "Watching local edits: %s"), fileName)
			a.watchLiveEditedFile(f, localPath, remotePath, fileName, perm, lastMod, lastHash)
		}
	})
}

func (a *localTerm) watchLiveEditedFile(f *fileSession, localPath, remotePath, fileName string, perm os.FileMode, initialMod time.Time, initialHash [32]byte) {
	go func() {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		lastMod := initialMod
		lastHash := initialHash
		for {
			select {
			case <-f.ctx.Done():
				return
			case <-ticker.C:
				st, err := os.Stat(localPath)
				if err != nil || !st.Mode().IsRegular() {
					continue
				}
				if st.ModTime().Equal(lastMod) && sha256FileUnchanged(localPath, lastHash) {
					continue
				}
				updated, err := os.ReadFile(localPath)
				if err != nil {
					continue
				}
				nextHash := sha256.Sum256(updated)
				lastMod = st.ModTime()
				if nextHash == lastHash {
					continue
				}
				client := f.client
				if client == nil {
					return
				}
				syncErr := writeRemoteFileAtomic(client, remotePath, updated, perm)
				if syncErr == nil {
					lastHash = nextHash
				}
				var remoteDir string
				var remoteItems []os.FileInfo
				var dirErr error
				if syncErr == nil && f.ctx.Err() == nil && f.remote.Dir == path.Dir(remotePath) {
					loc := f.location(&f.remote)
					remoteDir, remoteItems, dirErr = loc.ReadDir(f.remote.Dir)
				}
				publish := func() {
					if f.ctx.Err() != nil {
						return
					}
					if syncErr != nil {
						msg := fmt.Sprintf(a.tr("自动回传失败 (%s)：%s", "Auto-upload failed (%s): %s"), fileName, a.formatError(syncErr))
						f.status = msg
						a.workspace.terminalErrors = append(a.workspace.terminalErrors, msg)
						return
					}
					if dirErr == nil && remoteDir != "" && f.remote.Dir == remoteDir {
						f.remote.Show(remoteDir, remoteItems)
					}
					msg := fmt.Sprintf(a.tr("已自动同步到远端：%s", "Synced to remote: %s"), fileName)
					f.status = msg
					a.workspace.terminalErrors = append(a.workspace.terminalErrors, msg)
				}
				if a.update != nil {
					a.update(publish)
				} else {
					publish()
				}
			}
		}
	}()
}

func sha256FileUnchanged(localPath string, want [32]byte) bool {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return true
	}
	return sha256.Sum256(data) == want
}

func (a *localTerm) filePreviewView(c *ui.Context, p *filePreview) {
	theme := c.Theme()
	canEdit := !p.loading && p.err == nil && p.content.bitmap == nil && !p.content.truncated &&
		p.files != nil && p.files.client != nil
	dirty := p.editing && p.draft != p.content.text

	if p.editing && canEdit && c.Shortcut(ui.Super, ui.KeyS) {
		a.saveFilePreview(p)
	}

	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		ui.Row(c).Padding(6, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			if slices.Contains(a.workspace.tabs, p.source) {
				back := ui.Button(c, a.tr("返回文件列表", "Back to Files")).OnClick(func() { a.activate(p.source) })
				if a.workspace.focusTab && !p.editing {
					back.Focus()
				}
			}
			a.workspace.focusTab = false
			ui.Text(c, p.path).SingleLine().Grow(1).MinWidth(0).Tooltip(p.path)
			if p.saveErr != "" {
				ui.Text(c, p.saveErr).SingleLine().FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.Danger)
			} else if p.saveStatus != "" && !dirty {
				ui.Text(c, p.saveStatus).SingleLine().FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.Success)
			}
			if canEdit {
				if p.editing {
					badgeText := a.tr("编辑中", "Editing")
					badgeColor := theme.TextMuted
					if dirty {
						badgeText = a.tr("● 未保存", "● Unsaved")
						badgeColor = theme.Accent
					}
					ui.Text(c, badgeText).FontSize(interfaceTextSize(c, 11.5)).Bold().TextColor(badgeColor).Shrink(0)
					ui.Button(c, a.tr("退出编辑", "Exit Edit")).Disabled(p.saving).OnClick(func() {
						p.editing = false
						p.saveErr = ""
					})
					saveLabel := a.tr("保存 (⌘S)", "Save (⌘S)")
					if p.saving {
						saveLabel = a.tr("正在保存…", "Saving…")
					}
					ui.PrimaryButton(c, saveLabel).Disabled(p.saving || !dirty).OnClick(func() {
						a.saveFilePreview(p)
					})
				} else {
					ui.Text(c, a.tr("只读", "Read-only")).TextColor(theme.TextMuted).Shrink(0)
					ui.Button(c, a.tr("编辑", "Edit")).OnClick(func() {
						p.editing = true
						p.draft = p.content.text
						p.saveErr = ""
						p.saveStatus = ""
						p.focusEditor = true
					})
					ui.Button(c, a.tr("用本地编辑器打开", "Open in Local Editor")).OnClick(func() {
						a.openRemoteFileInLocalEditor(p.files, p.path)
					})
				}
			} else {
				ui.Text(c, a.tr("只读", "Read-only")).TextColor(theme.TextMuted).Shrink(0)
			}
		})
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
		switch {
		case p.loading:
			ui.Text(c, a.tr("正在读取远程文件…", "Reading remote file…")).TextColor(theme.TextMuted).Margin(12)
		case p.err != nil:
			message := a.formatError(p.err)
			switch p.err {
			case errPreviewNotText:
				message = a.tr("此文件不是可预览的 UTF-8 文本。", "This file is not UTF-8 text.")
			case errPreviewLargeImage:
				message = a.tr("图片超出预览大小限制。", "This image exceeds the preview size limits.")
			case errPreviewDecodeImage:
				message = a.tr("无法解码图片。", "Could not decode this image.")
			}
			ui.Text(c, message).TextColor(theme.Danger).Margin(12)
		case p.content.bitmap != nil:
			ui.Image(c, p.content.bitmap).Fit(ui.ScaleDown).Label(path.Base(p.path)).Grow(1).FillWidth().MinHeight(0).Margin(12)
		case p.editing:
			editorArea := ui.TextAreaBase(c, &p.draft).ReadOnly(false).Label(a.tr("编辑文件内容", "Edit file contents")).
				Font(terminalFontFor(a.settings.prefs).Family).FontSize(interfaceTextSize(c, 13)).
				Padding(10, 12).Grow(1).MinHeight(0).FillWidth()
			if p.focusEditor {
				editorArea.Focus()
				p.focusEditor = false
			}
		case p.content.text == "":
			ui.Text(c, a.tr("空文件", "Empty file")).TextColor(theme.TextMuted).Margin(12)
		default:
			if p.content.truncated {
				ui.Text(c, a.tr("仅显示文件开头的 512 KiB。", "Showing the first 512 KiB of this file.")).
					TextColor(theme.TextMuted).Padding(6, 12).Shrink(0)
			}
			if p.content.markdown {
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
					// Render remote markup in place without fetching embedded resources or opening links.
					markdown.View(c, p.content.text, &markdown.Options{OnLink: func(string) {}}).Padding(12).FillWidth()
				})
			} else {
				ui.TextAreaBase(c, &p.content.text).ReadOnly(true).Label(a.tr("文件内容", "File contents")).
					Font(terminalFontFor(a.settings.prefs).Family).FontSize(interfaceTextSize(c, 13)).
					Padding(10, 12).Grow(1).MinHeight(0).FillWidth()
			}
		}
	})
}
