package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

type fileForm struct {
	pane         *filePane
	title        string
	name         string
	item         os.FileInfo
	items        []os.FileInfo
	remove       bool
	chmod        bool
	chmodMode    string
	downloading  bool
	open         bool
	conflict     func(overwrite bool)
	canOverwrite bool
}

const (
	sftpSizeWidth = 70
	sftpTimeWidth = 104
	sftpPermWidth = 76
)

func (a *localTerm) fileBrowser(c *ui.Context, s *session) {
	f := s.files
	theme := c.Theme()
	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.filePanel(c.Key("local"), s, &f.local, a.tr("本地", "Local"))
			if !f.localOnly {
				ui.Box(c).Width(1).Shrink(0).Background(theme.Border)
				a.filePanel(c.Key("remote"), s, &f.remote, a.tr("远程", "Remote"))
			}
		})
		if f.localOnly && f.status == "" {
			return
		}
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
		ui.Row(c).Height(38).Shrink(0).AlignItems(ui.Center).Gap(6).PaddingX(8).Children(func() {
			var transferPanes []*filePane
			if !f.localOnly {
				transferPanes = []*filePane{&f.local, &f.remote}
			}
			for _, p := range transferPanes {
				selected := p.selectedItems()
				var primary os.FileInfo
				if len(selected) > 0 {
					primary = selected[0]
				}
				label := a.tr("上传 →", "Upload →")
				if p == &f.remote {
					label = a.tr("← 下载", "← Download")
				}
				if len(selected) > 1 {
					label = fmt.Sprintf("%s (%d)", label, len(selected))
				}
				paneRef := p
				itemsRef := selected
				ui.Button(c.Key(paneRef), label).Disabled(!f.canTransferItems(paneRef, itemsRef)).OnClick(func() {
					if len(itemsRef) == 1 {
						a.transferFile(f, paneRef, itemsRef[0])
					} else if len(itemsRef) > 1 {
						a.transferBatch(f, paneRef, itemsRef)
					}
				})
				_ = primary
			}
			if f.transferring {
				ratio := 0.0
				if f.transferTotal > 0 {
					ratio = min(1.0, max(0.0, float64(f.transferDone)/float64(f.transferTotal)))
				}
				ui.Progress(c, ratio).Width(120).Shrink(0)
				pct := int(ratio * 100)
				info := fmt.Sprintf("%s · %d%%", f.transferName, pct)
				if f.transferRate > 0 {
					info += fmt.Sprintf(" · %s/s", formatByteCount(int64(f.transferRate)))
				}
				ui.Text(c, info).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 11)).
					TextColor(theme.TextMuted).Tooltip(info)
				ui.Button(c, a.tr("取消传输", "Cancel")).OnClick(func() {
					if f.transferCancel != nil {
						f.transferCancel()
					}
				})
			} else {
				status := f.status
				if status == "" && f.client != nil {
					status = a.tr("已连接", "Connected")
				}
				ui.Text(c, status).SingleLine().Grow(1).MinWidth(0).TextColor(theme.TextMuted).Tooltip(status)
			}
		})
	})
	if form := f.form; form != nil && form.open {
		a.fileActionDialog(c.Key(form), f, form)
	}
}

func selectedFile(p *filePane) os.FileInfo {
	for _, item := range p.items {
		if item.Name() == p.selected {
			return item
		}
	}
	return nil
}

func (f *fileSession) canTransfer(p *filePane, file os.FileInfo) bool {
	return !f.transferring && !f.busy && f.client != nil && f.local.dir != "" && f.remote.dir != "" &&
		file != nil && (file.Mode().IsRegular() || file.IsDir())
}

func (f *fileSession) canTransferItems(p *filePane, items []os.FileInfo) bool {
	if len(items) == 0 || f.transferring || f.busy || f.client == nil || f.local.dir == "" || f.remote.dir == "" {
		return false
	}
	for _, it := range items {
		if it.Mode().IsRegular() || it.IsDir() {
			return true
		}
	}
	return false
}

func (a *localTerm) filePanel(c *ui.Context, s *session, p *filePane, title string) {
	f := s.files
	theme := c.Theme()
	ready := p.dir != "" && !f.busy
	isRemote := p == &f.remote
	panel := ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Clip().Background(theme.Background)
	if p.dir != "" {
		panel.ContextMenu(func(m *ui.Menu) { a.fileContextMenu(c, m, s, p, nil) })
	}
	if isRemote && f.client != nil && f.remote.dir != "" {
		if dropped := panel.DroppedFiles(); len(dropped) > 0 {
			a.uploadDroppedFiles(f, dropped)
		}
	}
	panel.Children(func() {
		ui.Row(c).Padding(4, 8, 2, 10).Height(32).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Text(c, title).Bold().FontSize(interfaceTextSize(c, 13)).Grow(1)
			if isRemote && f.client != nil && p.dir != "" {
				ui.Button(c, a.tr("SSH 终端", "Open SSH")).Tooltip(a.tr("在此路径打开 SSH 终端", "Open SSH terminal in this remote directory")).
					OnClick(func() { a.openSSHFromSFTP(s, p.dir) })
			}
			if p.dir != "" && (!isRemote || f.client != nil) {
				hiddenTip := a.tr("显示隐藏文件", "Show hidden files")
				if p.showHidden {
					hiddenTip = a.tr("隐藏点文件", "Hide dotfiles")
				}
				hb := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().Label(hiddenTip).Tooltip(hiddenTip).
					Selected(p.showHidden).Background(ui.Transparent).OnClick(func() { p.showHidden = !p.showHidden })
				if p.showHidden {
					hb.Background(theme.Selection)
				} else if hb.Hovered() {
					hb.Background(theme.SurfaceHover)
				}
				hb.Children(func() {
					ui.Text(c, "·").FontSize(interfaceTextSize(c, 16)).Bold().TextColor(theme.TextMuted)
				})
				label := title + " · " + a.tr("收藏路径", "Favorite Paths")
				iconButton(c, "☆", label).Center().Shrink(0).Menu(func(m *ui.Menu) { a.sftpFavoritesMenu(c, m, s, p) })
			}
		})
		if isRemote && f.client == nil {
			a.sftpConnectionView(c, s)
			return
		}
		navigate := func(dir string) { a.refreshFiles(f, p, dir, nil) }
		ui.Row(c).AlignItems(ui.Center).Gap(4).Padding(0, 8, 4).Shrink(0).Children(func() {
			ui.Button(c, "↑").Label(a.tr("上一级", "Parent folder")).Tooltip(a.tr("上一级", "Parent folder")).
				Disabled(!ready).OnClick(func() { navigate("..") })
			label := a.tr("目录路径", "Folder path")
			input := ui.TextInput(c, &p.input).Label(title + " · " + label).Placeholder(label).Grow(1).MinWidth(0).
				Disabled(!ready).OnSubmit(func() { navigate(p.input) })
			if (isRemote || f.localOnly && ready) && a.workspace.focusTab {
				input.Focus()
				a.workspace.focusTab = false
			}
			ui.Button(c, a.tr("前往", "Go")).Disabled(!ready).OnClick(func() { navigate(p.input) })
			ui.Button(c, "↻").Label(a.tr("刷新", "Refresh")).Tooltip(a.tr("刷新", "Refresh")).
				Disabled(!ready).OnClick(func() { navigate(p.dir) })
		})
		ui.Row(c).AlignItems(ui.Center).Gap(4).Padding(0, 8, 6).Shrink(0).Children(func() {
			ui.TextInput(c, &p.filter).Label(title + " · " + a.tr("过滤", "Filter")).
				Placeholder(a.tr("快速过滤文件名…", "Filter files…")).Grow(1).MinWidth(0)
		})
		sortHeader := func(label string, field sftpfs.SortField, width float32, alignEnd bool) {
			txt := label
			if p.sortField == field {
				if p.sortDesc {
					txt += " ↓"
				} else {
					txt += " ↑"
				}
			}
			b := ui.ButtonBase(c.Key(field)).Height(24).Background(ui.Transparent).Label(label).OnClick(func() {
				if p.sortField == field {
					p.sortDesc = !p.sortDesc
				} else {
					p.sortField = field
					p.sortDesc = false
				}
			})
			if width > 0 {
				b.Width(width).Shrink(0)
			} else {
				b.Grow(1).MinWidth(0)
			}
			if alignEnd {
				b.Justify(ui.End)
			} else {
				b.Justify(ui.Start)
			}
			b.Children(func() {
				t := ui.Text(c, txt).SingleLine().FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				if alignEnd {
					t.TextAlign(ui.End)
				}
			})
		}
		ui.Row(c).Height(26).Shrink(0).PaddingX(12).Gap(8).AlignItems(ui.Center).Background(theme.Surface).Children(func() {
			sortHeader(a.tr("名称", "Name"), sftpfs.SortName, 0, false)
			sortHeader(a.tr("大小", "Size"), sftpfs.SortSize, sftpSizeWidth, true)
			sortHeader(a.tr("修改时间", "Modified"), sftpfs.SortModTime, sftpTimeWidth, true)
			ui.Text(c, a.tr("权限", "Mode")).Width(sftpPermWidth).Shrink(0).TextAlign(ui.End).
				FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
		})
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)

		visible := sftpfs.FilterEntries(p.items, sftpfs.FilterOptions{
			Query:      p.filter,
			ShowHidden: p.showHidden,
		})
		sftpfs.SortEntries(visible, p.sortField, p.sortDesc)

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if len(visible) == 0 && p.dir != "" && (!f.localOnly || !f.busy) {
				emptyMsg := a.tr("空文件夹", "Empty folder")
				if strings.TrimSpace(p.filter) != "" {
					emptyMsg = a.tr("没有匹配的文件", "No matching files")
				}
				ui.Text(c, emptyMsg).TextColor(theme.TextMuted).Margin(12, 12)
			}
			for _, item := range visible {
				name := item.Name()
				key := c.Key(name)
				sel := p.isSelected(name)
				row := ui.ButtonBase(key).Height(29).FillWidth().PaddingX(12).Gap(8).AlignItems(ui.Center).
					Label(name).Tooltip(name).Selected(sel).Background(ui.Transparent).
					ContextMenu(func(m *ui.Menu) { a.fileContextMenu(c, m, s, p, item) }).
					OnClick(func() {
						if c.Modifiers()&ui.Super != 0 {
							p.toggleSelected(name)
						} else {
							p.selectOnly(name)
						}
					})
				if sel {
					row.Background(theme.Selection)
				} else if row.Hovered() {
					row.Background(theme.SurfaceHover)
				}
				isDir := item.IsDir() || item.Mode()&os.ModeSymlink != 0
				if ready && (isDir || isRemote && item.Mode().IsRegular()) && (row.DoubleClicked() || row.Shortcut(0, ui.KeyEnter)) {
					if isDir {
						navigate(name)
					} else {
						a.openFilePreview(s, item)
					}
				}
				row.Children(func() {
					sftpItemIcon(key, item)
					ui.Text(key, name).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 12))
					ui.Text(key, sftpItemSize(item)).SingleLine().Width(sftpSizeWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
					ui.Text(key, sftpItemTime(item)).SingleLine().Width(sftpTimeWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
					ui.Text(key, item.Mode().Perm().String()).SingleLine().Width(sftpPermWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				})
			}
		})
	})
}

func formatByteCount(n int64) string {
	size := float64(n)
	if size < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	for _, unit := range [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		size /= 1024
		if size < 1024 || unit == "EiB" {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
	}
	return ""
}

func sftpItemSize(item os.FileInfo) string {
	if !item.Mode().IsRegular() {
		return ""
	}
	return formatByteCount(item.Size())
}

func sftpItemTime(item os.FileInfo) string {
	t := item.ModTime()
	if t.IsZero() {
		return ""
	}
	return t.Format("01-02 15:04")
}

func sftpItemIcon(c *ui.Context, item os.FileInfo) {
	theme := c.Theme()
	if item.IsDir() {
		connectionIcon(c, store.Category, theme.Text)
		return
	}
	ui.Box(c).Size(16, 16).Shrink(0).Role(ui.RoleNone).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X, r.Y
		color := theme.TextMuted
		const stroke = 1.25
		var outline ui.Path
		outline.MoveTo(x+3, y+14).LineTo(x+3, y+2).LineTo(x+9, y+2).
			LineTo(x+13, y+6).LineTo(x+13, y+14).Close()
		p.StrokePath(&outline, stroke, color)
		var fold ui.Path
		fold.MoveTo(x+9, y+2).LineTo(x+9, y+6).LineTo(x+13, y+6)
		p.StrokePath(&fold, stroke, color)
		if item.Mode()&os.ModeSymlink != 0 {
			var arrow ui.Path
			arrow.MoveTo(x+5, y+12).LineTo(x+9, y+8).MoveTo(x+6, y+8).
				LineTo(x+9, y+8).LineTo(x+9, y+11)
			p.StrokePath(&arrow, stroke, color)
		}
	})
}

func (a *localTerm) sftpConnectionView(c *ui.Context, s *session) {
	f := s.files
	if f.connectErr != nil {
		ui.Text(c, a.tr("连接失败：", "Connection failed: ")+a.formatError(f.connectErr)).Margin(6, 10)
	} else {
		ui.Text(c, a.tr("正在连接 SSH，请在下方完成认证。", "Connecting over SSH. Complete authentication below.")).Margin(6, 10)
	}
	if s.term != nil {
		view := terminal.View(c, s.term).Grow(1).MinHeight(0)
		if a.workspace.focusTab {
			view.Focus()
			a.workspace.focusTab = false
		}
	}
}

func (a *localTerm) fileContextMenu(c *ui.Context, m *ui.Menu, s *session, p *filePane, item os.FileInfo) {
	f := s.files
	disabled := f.busy || p.dir == ""
	if item != nil {
		name := item.Name()
		if !p.isSelected(name) {
			p.selectOnly(name)
		}
		selected := p.selectedItems()
		label := a.tr("上传", "Upload")
		if p == &f.remote {
			label = a.tr("下载", "Download")
		}
		if len(selected) > 1 {
			label = fmt.Sprintf("%s (%d)", label, len(selected))
		}
		if m.Item(a.tr("打开目录", "Open Folder")).Disabled(disabled || !item.IsDir() && item.Mode()&os.ModeSymlink == 0).Chosen() {
			a.refreshFiles(f, p, name, nil)
		}
		if p == &f.remote && item.Mode().IsRegular() &&
			m.Item(a.tr("只读预览", "Read-only Preview")).Disabled(disabled || f.client == nil).Chosen() {
			a.openFilePreview(s, item)
		}
		if !f.localOnly && m.Item(label).Disabled(!f.canTransferItems(p, selected)).Chosen() {
			if len(selected) > 1 {
				a.transferBatch(f, p, selected)
			} else {
				a.transferFile(f, p, item)
			}
		}
		m.Separator()
		if m.Item(a.tr("重命名…", "Rename…")).Disabled(disabled).Chosen() {
			f.form = &fileForm{pane: p, title: a.tr("重命名", "Rename"), name: name, item: item, open: true}
		}
		if m.Item(a.tr("修改权限 (chmod)…", "Permissions (chmod)…")).Disabled(disabled).Chosen() {
			f.form = &fileForm{
				pane:      p,
				title:     a.tr("修改权限", "Change Permissions"),
				item:      item,
				chmod:     true,
				chmodMode: fmt.Sprintf("%04o", item.Mode().Perm()),
				open:      true,
			}
		}
		deleteLabel := a.tr("删除…", "Delete…")
		if len(selected) > 1 {
			deleteLabel = fmt.Sprintf(a.tr("删除所选 (%d)…", "Delete Selected (%d)…"), len(selected))
		}
		if m.Item(deleteLabel).Disabled(disabled).Chosen() {
			f.form = &fileForm{pane: p, title: a.tr("删除", "Delete"), item: item, items: selected, remove: true, open: true}
		}
		m.Separator()
	}
	if m.Item(a.tr("新建文件夹…", "New Folder…")).Disabled(disabled).Chosen() {
		f.form = &fileForm{pane: p, title: a.tr("新建文件夹", "New Folder"), open: true}
	}
	favorite := store.SFTPFavorite{Path: p.dir}
	if item != nil {
		favorite = store.SFTPFavorite{Path: f.location(p).Resolve(item.Name()), File: !item.IsDir()}
	}
	if m.Item(a.tr("复制路径", "Copy Path")).Disabled(p.dir == "").Chosen() {
		c.Services().WriteClipboard(favorite.Path)
	}
	a.sftpFavoriteItem(c, m, s, p, favorite, a.tr("收藏此路径", "Add Path to Favorites"))
	if m.Item(a.tr("刷新", "Refresh")).Disabled(disabled).Chosen() {
		a.refreshFiles(f, p, p.dir, nil)
	}
}

func (a *localTerm) fileActionDialog(c *ui.Context, f *fileSession, form *fileForm) {
	ui.Modal(c, &form.open, func() {
		ui.Column(c).Width(330).Gap(10).Children(func() {
			ui.Text(c, form.title).Bold()
			if form.conflict != nil {
				msg := a.tr("远程已存在「%s」。", "“%s” already exists on the remote server.")
				if form.downloading {
					msg = a.tr("本地已存在「%s」。", "“%s” already exists locally.")
				}
				ui.Text(c, fmt.Sprintf(msg, form.name))
				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
					if form.canOverwrite {
						ui.Button(c, a.tr("覆盖", "Overwrite")).OnClick(func() { form.open = false; form.conflict(true) })
					}
					ui.PrimaryButton(c, a.tr("自动重命名", "Auto Rename")).OnClick(func() { form.open = false; form.conflict(false) })
				})
				return
			}
			if form.chmod {
				formInput(c, a.tr("八进制权限（如 0644 或 0755）", "Octal mode (e.g. 0644 or 0755)"), &form.chmodMode, "0644").AutoFocus()
				parsed, parseErr := strconv.ParseUint(strings.TrimSpace(form.chmodMode), 8, 32)
				validMode := parseErr == nil && parsed <= 0o7777
				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
					ui.PrimaryButton(c, a.tr("应用", "Apply")).Disabled(f.busy || !validMode).OnClick(func() {
						form.open = false
						p := form.pane
						item := form.item
						mode := os.FileMode(parsed)
						a.refreshFiles(f, p, p.dir, func(loc sftpfs.Location) error {
							return loc.Chmod(item.Name(), mode)
						})
					})
				})
				return
			}
			if form.remove {
				if len(form.items) > 1 {
					ui.Text(c, fmt.Sprintf(a.tr("删除所选的 %d 个项目？", "Delete %d selected items?"), len(form.items)))
				} else {
					message := a.tr("删除「%s」？", "Delete “%s”?")
					if form.item.IsDir() {
						message = a.tr("删除文件夹「%s」？仅可删除空文件夹。", "Delete folder “%s”? Only empty folders can be deleted.")
					}
					if form.item.IsDir() && form.pane == &f.remote {
						message = a.tr("删除文件夹「%s」及其全部内容？", "Delete folder “%s” and all of its contents?")
					}
					ui.Text(c, fmt.Sprintf(message, form.item.Name()))
				}
			} else {
				formInput(c, a.tr("名称", "Name"), &form.name, "").AutoFocus()
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				confirm := a.tr("创建", "Create")
				if form.remove {
					confirm = a.tr("确认删除", "Confirm Delete")
				} else if form.item != nil {
					confirm = a.tr("保存", "Save")
				}
				ui.PrimaryButton(c, confirm).Disabled(f.busy || !form.remove && (!sftpfs.ValidFileName(form.name) ||
					form.item != nil && form.item.Name() == form.name)).OnClick(func() {
					form.open = false
					p := form.pane
					name, item, items, remove := form.name, form.item, form.items, form.remove
					a.refreshFiles(f, p, p.dir, func(loc sftpfs.Location) error {
						switch {
						case remove:
							targets := items
							if len(targets) == 0 && item != nil {
								targets = []os.FileInfo{item}
							}
							for _, it := range targets {
								var err error
								if loc.Client != nil {
									err = loc.RemoveTree(f.ctx, it.Name())
								} else {
									err = loc.Remove(it.Name(), it.IsDir())
								}
								if err != nil {
									return err
								}
							}
							return nil
						case item != nil:
							return loc.Rename(item.Name(), name)
						default:
							return loc.Mkdir(name)
						}
					})
				})
			})
		})
	})
}

func (f *fileSession) location(p *filePane) sftpfs.Location {
	loc := sftpfs.Location{Dir: p.dir}
	if p == &f.remote {
		loc.Client = f.client
	}
	return loc
}

func (a *localTerm) runBackgroundTransfer(f *fileSession, destination *filePane, label string, work func(ctx context.Context, onProgress sftpfs.ProgressFunc) error) {
	if f.transferring {
		return
	}
	tctx, tcancel := context.WithCancel(f.ctx)
	f.transferring = true
	f.transferCancel = tcancel
	f.transferName = label
	f.transferDone = 0
	f.transferTotal = 0
	f.transferRate = 0
	f.transferStart = time.Now()
	destDir := destination.dir
	destLoc := f.location(destination)

	var lastPublish time.Time
	onProgress := func(done, total int64) {
		now := time.Now()
		if done < total && now.Sub(lastPublish) < 80*time.Millisecond {
			return
		}
		lastPublish = now
		elapsed := now.Sub(f.transferStart).Seconds()
		rate := 0.0
		if elapsed > 0.05 {
			rate = float64(done) / elapsed
		}
		publish := func() {
			if f.ctx.Err() != nil {
				return
			}
			f.transferDone = done
			f.transferTotal = total
			f.transferRate = rate
		}
		if a.update != nil {
			a.update(publish)
		} else {
			publish()
		}
	}

	a.runTask(func() func() {
		err := work(tctx, onProgress)
		tcancel()
		var current string
		var items []os.FileInfo
		var readErr error
		if f.ctx.Err() == nil && destDir != "" {
			current, items, readErr = destLoc.ReadDir(destDir)
		}
		return func() {
			if f.ctx.Err() != nil {
				return
			}
			f.transferring = false
			f.transferCancel = nil
			if readErr == nil && destination.dir == destDir {
				destination.show(current, items)
			}
			if err != nil {
				if tctx.Err() == context.Canceled {
					f.status = a.tr("传输已取消", "Transfer cancelled")
				} else {
					f.status = strings.TrimSpace(a.formatError(err))
				}
				return
			}
			f.status = a.tr("传输完成", "Transfer complete")
		}
	})
}

func (a *localTerm) transferFile(f *fileSession, p *filePane, item os.FileInfo) {
	if !f.canTransfer(p, item) {
		return
	}
	downloading := p == &f.remote
	destination := &f.remote
	if downloading {
		destination = &f.local
	}
	source := f.location(p)
	target := f.location(destination)
	name := item.Name()

	doTransfer := func(destName string, overwrite bool) {
		a.runBackgroundTransfer(f, destination, name, func(ctx context.Context, onProgress sftpfs.ProgressFunc) error {
			if !sftpfs.ValidFileName(name) {
				return &sftpfs.Error{Code: sftpfs.ErrInvalidFileName, Target: name}
			}
			if item.IsDir() {
				return sftpfs.CopyDirectoryWithProgress(ctx, source, target, name, destName, onProgress)
			}
			return sftpfs.CopyFileWithProgress(ctx, source, target, name, destName, overwrite, onProgress)
		})
	}

	a.runTask(func() func() {
		existing, statErr := target.Stat(name)
		return func() {
			if f.ctx.Err() != nil {
				return
			}
			if os.IsNotExist(statErr) {
				doTransfer(name, false)
				return
			}
			if statErr != nil {
				f.status = strings.TrimSpace(a.formatError(statErr))
				return
			}
			conflictTitle := a.tr("上传名称冲突", "Upload Name Conflict")
			if downloading {
				conflictTitle = a.tr("下载名称冲突", "Download Name Conflict")
			}
			f.form = &fileForm{
				title: conflictTitle, name: name, downloading: downloading, open: true,
				canOverwrite: item.Mode().IsRegular() && existing.Mode().IsRegular(),
				conflict: func(overwrite bool) {
					if overwrite {
						doTransfer(name, true)
						return
					}
					a.runBackgroundTransfer(f, destination, name, func(ctx context.Context, onProgress sftpfs.ProgressFunc) error {
						candidate, err := sftpfs.UniqueName(ctx, target, name, item.IsDir())
						if err != nil {
							return err
						}
						if item.IsDir() {
							return sftpfs.CopyDirectoryWithProgress(ctx, source, target, name, candidate, onProgress)
						}
						return sftpfs.CopyFileWithProgress(ctx, source, target, name, candidate, false, onProgress)
					})
				},
			}
			f.status = ""
		}
	})
}

func (a *localTerm) transferBatch(f *fileSession, p *filePane, items []os.FileInfo) {
	if !f.canTransferItems(p, items) {
		return
	}
	downloading := p == &f.remote
	destination := &f.remote
	if downloading {
		destination = &f.local
	}
	source := f.location(p)
	target := f.location(destination)
	label := fmt.Sprintf(a.tr("批量传输 %d 项", "Batch transfer (%d items)"), len(items))
	a.runBackgroundTransfer(f, destination, label, func(ctx context.Context, onProgress sftpfs.ProgressFunc) error {
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := item.Name()
			if !sftpfs.ValidFileName(name) {
				continue
			}
			destName := name
			if _, err := target.Stat(name); err == nil {
				candidate, uerr := sftpfs.UniqueName(ctx, target, name, item.IsDir())
				if uerr != nil {
					return uerr
				}
				destName = candidate
			}
			var err error
			if item.IsDir() {
				err = sftpfs.CopyDirectoryWithProgress(ctx, source, target, name, destName, onProgress)
			} else if item.Mode().IsRegular() {
				err = sftpfs.CopyFileWithProgress(ctx, source, target, name, destName, false, onProgress)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *localTerm) uploadDroppedFiles(f *fileSession, paths []string) {
	if f.transferring || f.client == nil || f.remote.dir == "" || len(paths) == 0 {
		return
	}
	target := f.location(&f.remote)
	label := fmt.Sprintf(a.tr("拖入上传 %d 项", "Drop upload (%d items)"), len(paths))
	a.runBackgroundTransfer(f, &f.remote, label, func(ctx context.Context, onProgress sftpfs.ProgressFunc) error {
		for _, fullPath := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			info, err := os.Stat(fullPath)
			if err != nil {
				return err
			}
			srcLoc := sftpfs.Location{Dir: filepath.Dir(fullPath)}
			name := filepath.Base(fullPath)
			if !sftpfs.ValidFileName(name) {
				continue
			}
			destName := name
			if _, err := target.Stat(name); err == nil {
				candidate, uerr := sftpfs.UniqueName(ctx, target, name, info.IsDir())
				if uerr != nil {
					return uerr
				}
				destName = candidate
			}
			if info.IsDir() {
				err = sftpfs.CopyDirectoryWithProgress(ctx, srcLoc, target, name, destName, onProgress)
			} else if info.Mode().IsRegular() {
				err = sftpfs.CopyFileWithProgress(ctx, srcLoc, target, name, destName, false, onProgress)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *localTerm) openSSHFromSFTP(s *session, remoteDir string) {
	e := a.tree.byID(s.entryID)
	if e.Kind != store.Host {
		e = s.launchEntry
	}
	if e.Kind != store.Host {
		return
	}
	if remoteDir != "" {
		e.StartupCommand = fmt.Sprintf("cd %s && exec \"${SHELL:-/bin/sh}\" -l", shellQuote(remoteDir))
	}
	a.launch(e)
}

func (a *localTerm) refreshFiles(f *fileSession, p *filePane, dir string, change func(sftpfs.Location) error) {
	a.refreshFileSelection(f, p, dir, "", change)
}

func (a *localTerm) refreshFileSelection(f *fileSession, p *filePane, dir, selection string, change func(sftpfs.Location) error) {
	a.updateFiles(f, p, dir, selection, change, nil)
}

func (a *localTerm) updateFiles(f *fileSession, p *filePane, dir, selection string, change func(sftpfs.Location) error, after func()) {
	if f.busy || p.dir == "" || dir == "" || p == &f.remote && f.client == nil {
		return
	}
	loc := f.location(p)
	f.busy = true
	f.status = a.tr("正在处理…", "Working…")
	a.runTask(func() func() {
		var err error
		if change != nil {
			err = change(loc)
		}
		current, items, readErr := loc.ReadDir(dir)
		if err == nil {
			err = readErr
		}
		return func() {
			if f.ctx.Err() != nil {
				return
			}
			f.busy = false
			if readErr == nil {
				p.show(current, items)
			}
			if err != nil {
				f.status = strings.TrimSpace(a.formatError(err))
				return
			}
			f.status = ""
			if selection != "" {
				p.selectOnly(selection)
				if selectedFile(p) == nil {
					p.selected = ""
					p.selectedSet = nil
					f.status = a.tr("找不到收藏的文件：", "Favorite file not found: ") + filepath.Base(selection)
				}
			}
			if change != nil {
				f.status = a.tr("操作完成", "Operation complete")
			}
			if after != nil {
				after()
			}
		}
	})
}
