package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"slices"
	"strings"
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
}

type filePreview struct {
	source  *session
	path    string
	cancel  context.CancelFunc
	loading bool
	content filePreviewContent
	err     error
}

func (a *localTerm) openFilePreview(source *session, item os.FileInfo) {
	f := source.files
	if f.client == nil || f.busy || f.remote.dir == "" || !item.Mode().IsRegular() || !sftpfs.ValidFileName(item.Name()) {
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
	preview := &filePreview{source: source, path: loc.Resolve(item.Name()), cancel: cancel, loading: true}
	tab.entryID, tab.preview = source.entryID, preview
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

func (a *localTerm) filePreviewView(c *ui.Context, p *filePreview) {
	theme := c.Theme()
	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		ui.Row(c).Padding(6, 12).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			if slices.Contains(a.workspace.tabs, p.source) {
				back := ui.Button(c, a.tr("返回文件列表", "Back to Files")).OnClick(func() { a.activate(p.source) })
				if a.workspace.focusTab {
					back.Focus()
				}
			}
			a.workspace.focusTab = false
			ui.Text(c, p.path).SingleLine().Grow(1).MinWidth(0).Tooltip(p.path)
			ui.Text(c, a.tr("只读", "Read-only")).TextColor(theme.TextMuted).Shrink(0)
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
