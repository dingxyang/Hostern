package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

type batchConflictChoice uint8

const (
	batchConflictRename batchConflictChoice = iota
	batchConflictOverwrite
	batchConflictSkip
)

type fileForm struct {
	pane          *filePane
	title         string
	name          string
	item          os.FileInfo
	items         []os.FileInfo
	srcInfo       os.FileInfo
	dstInfo       os.FileInfo
	conflictCount int
	remove        bool
	chmod         bool
	chmodMode     string
	downloading   bool
	open          bool
	conflict      func(overwrite bool)
	batchConflict func(choice batchConflictChoice)
	canOverwrite  bool
}

type sftpDragPayload struct {
	session    *fileSession
	fromRemote bool
	anchorName string
}

const (
	sftpSizeWidth = 70
	sftpTimeWidth = 104
	sftpPermWidth = 76
)

func (a *localTerm) fileBrowser(c *ui.Context, s *session) {
	a.fileBrowserFor(c, s, nil, s.files, s.term)
}

func (a *localTerm) fileBrowserNode(c *ui.Context, s *session, node *paneNode) {
	if node == nil || node.files == nil {
		return
	}
	a.fileBrowserFor(c, s, node, node.files, node.term)
}

func (a *localTerm) fileBrowserFor(c *ui.Context, s *session, node *paneNode, f *fileSession, authTerm *terminal.Terminal) {
	if f == nil {
		return
	}
	theme := c.Theme()
	showLocal := f.localOnly || !f.localCollapsed
	outer := ui.Column(c).Fill().Background(theme.Background)
	containerW := outer.Bounds().W
	if containerW <= 0 && node != nil {
		containerW = node.lastBounds.W
	}
	panelW := containerW
	if showLocal && !f.localOnly && containerW > 0 {
		panelW = max(1, (containerW-1)/2)
	}
	outer.Children(func() {
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			if showLocal {
				a.filePanel(c.Key("local"), s, node, f, authTerm, &f.local, a.tr("本地", "Local"), panelW)
			}
			if !f.localOnly {
				if showLocal {
					ui.Box(c).Width(1).Shrink(0).Background(theme.Border)
				}
				a.filePanel(c.Key("remote"), s, node, f, authTerm, &f.remote, a.tr("远程", "Remote"), panelW)
			}
		})
		if f.localOnly && f.status == "" {
			return
		}
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)
		ui.Row(c).Height(38).Shrink(0).AlignItems(ui.Center).Gap(6).PaddingX(8).Children(func() {
			var transferPanes []*filePane
			if !f.localOnly {
				if showLocal {
					transferPanes = []*filePane{&f.local, &f.remote}
				} else {
					transferPanes = []*filePane{&f.remote}
				}
			}
			for _, p := range transferPanes {
				selected := p.SelectedItems()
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

func (f *fileSession) canTransfer(p *filePane, file os.FileInfo) bool {
	return !f.transferring && !f.busy && f.client != nil && f.local.Dir != "" && f.remote.Dir != "" &&
		file != nil && (file.Mode().IsRegular() || file.IsDir())
}

func (f *fileSession) canTransferItems(p *filePane, items []os.FileInfo) bool {
	if len(items) == 0 || f.transferring || f.busy || f.client == nil || f.local.Dir == "" || f.remote.Dir == "" {
		return false
	}
	for _, it := range items {
		if it.Mode().IsRegular() || it.IsDir() {
			return true
		}
	}
	return false
}

func (a *localTerm) filePanel(c *ui.Context, s *session, node *paneNode, f *fileSession, authTerm *terminal.Terminal, p *filePane, title string, panelW float32) {
	theme := c.Theme()
	ready := p.Dir != "" && !f.busy
	isRemote := p == &f.remote
	isActivePane := node == nil || s == nil || s.activePane == node
	panel := ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Clip().Background(theme.Background)
	if panelW <= 0 {
		panelW = panel.Bounds().W
	}
	showSize := panelW <= 0 || panelW >= 210
	showTime := panelW <= 0 || panelW >= 310
	showPerm := panelW <= 0 || panelW >= 420
	showGoBtn := panelW <= 0 || panelW >= 260
	showOpenSSH := panelW <= 0 || node == nil || panelW >= 250
	paneClosed := func() bool {
		return node != nil && (node.files == nil || s == nil || s.rootPane == nil || !s.rootPane.contains(node))
	}
	if p.Dir != "" {
		panel.ContextMenu(func(m *ui.Menu) { a.fileContextMenu(c, m, s, node, f, p, nil) })
		if paneClosed() {
			return
		}
	}
	if isRemote && f.client != nil && f.remote.Dir != "" {
		if dropped := panel.DroppedFiles(); len(dropped) > 0 {
			a.uploadDroppedFiles(f, dropped)
		}
	}
	if !f.localOnly {
		if payload, dropped := ui.Drop[sftpDragPayload](panel); dropped && payload.session == f && payload.fromRemote != isRemote {
			srcPane := &f.local
			if payload.fromRemote {
				srcPane = &f.remote
			}
			var targets []os.FileInfo
			if srcPane.IsSelected(payload.anchorName) {
				targets = srcPane.SelectedItems()
			} else {
				for _, it := range srcPane.VisibleItems() {
					if it.Name() == payload.anchorName {
						targets = []os.FileInfo{it}
						break
					}
				}
			}
			if len(targets) == 1 {
				a.transferFile(f, srcPane, targets[0])
			} else if len(targets) > 1 {
				a.transferBatch(f, srcPane, targets)
			}
		} else if over, isOver := ui.DragOver[sftpDragPayload](panel); isOver && over.session == f && over.fromRemote != isRemote && (!isRemote || f.client != nil) {
			panel.DrawOver(func(painter *ui.Painter, r ui.Rect) {
				painter.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, r.W-2), H: max(0, r.H-2)}, theme.Accent, 4, 2)
			})
		}
	}
	navigate := func(dir string) { a.refreshFiles(f, p, dir, nil) }
	navigateHistory := func(delta int) {
		if !ready {
			return
		}
		targetIdx := p.historyIdx + delta
		if targetIdx < 0 || targetIdx >= len(p.history) {
			return
		}
		targetDir := p.history[targetIdx]
		a.updateFilesWithHistory(f, p, targetDir, "", false, nil, func() {
			p.historyIdx = targetIdx
		})
	}
	panel.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown || p.editingPath || p.filterOpen {
			return false
		}
		if ev.Mods == ui.Super && ev.Key == ui.KeyA {
			p.SelectAllVisible()
			return true
		}
		if ev.Mods == ui.Super && ev.Key == ui.KeyUp && ready {
			navigate("..")
			return true
		}
		if ev.Mods == ui.Super && ev.Key == ui.KeyL && ready {
			p.Input = p.Dir
			p.editingPath, p.focusPath = true, true
			return true
		}
		return false
	})
	panel.Children(func() {
		ui.Row(c).Padding(4, 8, 2, 10).Height(32).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
			if isRemote && !f.localOnly {
				toggleTip := a.tr("隐藏本地栏", "Hide local pane")
				if f.localCollapsed {
					toggleTip = a.tr("显示本地栏", "Show local pane")
				}
				tb := ui.ButtonBase(c.Key("toggle-local")).Size(24, 24).Radius(5).Center().Shrink(0).
					Label(toggleTip).Tooltip(toggleTip).
					Selected(!f.localCollapsed).Background(ui.Transparent).
					OnClick(func() {
						if node != nil && s != nil {
							s.setActivePane(node)
						}
						f.localCollapsed = !f.localCollapsed
					})
				if !f.localCollapsed {
					tb.Background(theme.Selection)
				} else if tb.Hovered() {
					tb.Background(theme.SurfaceHover)
				}
				tb.Children(func() {
					iconColor := theme.TextMuted
					if !f.localCollapsed {
						iconColor = theme.Text
					}
					ui.Box(c).Size(16, 14).Role(ui.RoleNone).Draw(func(painter *ui.Painter, r ui.Rect) {
						painter.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, iconColor, 2.5, 1.25)
						painter.Line(r.X+6, r.Y+1.5, r.X+6, r.Y+r.H-1.5, 1.25, iconColor)
					})
				})
			}
			ui.Text(c, title).Bold().SingleLine().MinWidth(0).FontSize(interfaceTextSize(c, 13)).Grow(1)
			if isRemote && f.client != nil && p.Dir != "" && showOpenSSH {
				ui.Button(c, a.tr("SSH 终端", "Open SSH")).Tooltip(a.tr("在此路径打开 SSH 终端", "Open SSH terminal in this remote directory")).
					OnClick(func() { a.openSSHFromSFTP(s, f, p.Dir) })
			}
			if p.Dir != "" && (!isRemote || f.client != nil) {
				filterActive := p.filterOpen || strings.TrimSpace(p.Filter) != ""
				filterTip := title + " · " + a.tr("筛选文件", "Filter files")
				fb := ui.ButtonBase(c.Key("toggle-filter")).Size(24, 24).Radius(5).Center().Shrink(0).
					Label(filterTip).Tooltip(filterTip).Selected(filterActive).Background(ui.Transparent).
					OnClick(func() {
						if filterActive {
							p.Filter = ""
							p.filterOpen = false
						} else {
							p.filterOpen = true
							p.focusFilter = true
						}
					})
				if filterActive {
					fb.Background(theme.Selection)
				} else if fb.Hovered() {
					fb.Background(theme.SurfaceHover)
				}
				fb.Children(func() {
					iconColor := theme.TextMuted
					if filterActive {
						iconColor = theme.Text
					}
					ui.Box(c).Size(13, 13).Role(ui.RoleNone).Draw(func(painter *ui.Painter, r ui.Rect) {
						x, y := r.X+5.5, r.Y+5.5
						var lens ui.Path
						lens.Circle(x, y, 3.5).MoveTo(x+2.6, y+2.6).LineTo(x+5.4, y+5.4)
						painter.StrokePath(&lens, 1.3, iconColor)
					})
				})

				hiddenTip := a.tr("显示隐藏文件", "Show hidden files")
				if p.ShowHidden {
					hiddenTip = a.tr("隐藏点文件", "Hide dotfiles")
				}
				hb := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().Shrink(0).Label(hiddenTip).Tooltip(hiddenTip).
					Selected(p.ShowHidden).Background(ui.Transparent).OnClick(func() { p.ShowHidden = !p.ShowHidden })
				if p.ShowHidden {
					hb.Background(theme.Selection)
				} else if hb.Hovered() {
					hb.Background(theme.SurfaceHover)
				}
				hb.Children(func() {
					ui.Text(c, "·").FontSize(interfaceTextSize(c, 16)).Bold().TextColor(theme.TextMuted)
				})
				label := title + " · " + a.tr("收藏路径", "Favorite Paths")
				iconButton(c, "☆", label).Center().Shrink(0).Menu(func(m *ui.Menu) { a.sftpFavoritesMenu(c, m, s, f, p) })
			}
			if isRemote && node != nil && s != nil && s.paneCount() > 1 {
				closeTip := a.tr("关闭当前分屏", "Close Active Pane")
				cb := ui.ButtonBase(c.Key("close-pane")).Size(24, 24).Radius(5).Center().Shrink(0).
					Label(closeTip).Tooltip(closeTip).Background(ui.Transparent).
					OnClick(func() { a.closePaneNode(s, node) })
				closeColor := theme.TextMuted
				if cb.Hovered() {
					cb.Background(theme.SurfaceHover)
					closeColor = theme.Text
				}
				cb.Children(func() {
					ui.Box(c).Size(10, 10).Role(ui.RoleNone).Draw(func(painter *ui.Painter, r ui.Rect) {
						var cross ui.Path
						cross.MoveTo(r.X+2, r.Y+2).LineTo(r.X+8, r.Y+8)
						cross.MoveTo(r.X+8, r.Y+2).LineTo(r.X+2, r.Y+8)
						painter.StrokePath(&cross, 1.4, closeColor)
					})
				})
			}
		})
		if paneClosed() {
			return
		}
		if isRemote && f.client == nil {
			a.sftpConnectionView(c, node, f, authTerm, isActivePane)
			return
		}
		if (isRemote || f.localOnly && ready) && isActivePane && a.workspace.focusTab {
			a.workspace.focusTab = false
		}
		ui.Row(c).AlignItems(ui.Center).Gap(3).Padding(0, 8, 5).Shrink(0).Children(func() {
			if showGoBtn {
				ui.Button(c, "←").Label(a.tr("后退", "Back")).Tooltip(a.tr("后退", "Back")).
					Disabled(!ready || !p.canGoBack()).OnClick(func() { navigateHistory(-1) })
				ui.Button(c, "→").Label(a.tr("前进", "Forward")).Tooltip(a.tr("前进", "Forward")).
					Disabled(!ready || !p.canGoForward()).OnClick(func() { navigateHistory(1) })
			}
			ui.Button(c, "↑").Label(a.tr("上一级", "Parent folder")).Tooltip(a.tr("上一级", "Parent folder")).
				Disabled(!ready).OnClick(func() { navigate("..") })

			label := a.tr("目录路径", "Folder path")
			if p.editingPath {
				input := ui.TextInput(c, &p.Input).Label(title + " · " + label).Placeholder(label).Grow(1).MinWidth(0).
					Disabled(!ready).OnSubmit(func() {
					p.editingPath = false
					navigate(p.Input)
				})
				if p.focusPath {
					input.Focus()
					p.focusPath = false
				}
				input.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
						p.editingPath = false
						p.Input = p.Dir
						return true
					}
					return false
				})
				if showGoBtn {
					ui.Button(c, a.tr("前往", "Go")).Disabled(!ready).OnClick(func() {
						p.editingPath = false
						navigate(p.Input)
					})
				}
			} else {
				a.renderSFTPBreadcrumbs(c, p, title, ready, isRemote, navigate)
			}

			ui.Button(c, "↻").Label(a.tr("刷新", "Refresh")).Tooltip(a.tr("刷新", "Refresh")).
				Disabled(!ready).OnClick(func() { navigate(p.Dir) })
		})
		if p.filterOpen || strings.TrimSpace(p.Filter) != "" {
			ui.Row(c).AlignItems(ui.Center).Gap(4).Padding(0, 8, 6).Shrink(0).Children(func() {
				fInput := ui.TextInput(c, &p.Filter).Label(title + " · " + a.tr("过滤", "Filter")).
					Placeholder(a.tr("快速过滤文件名…", "Filter files…")).Grow(1).MinWidth(0)
				if p.focusFilter {
					fInput.Focus()
					p.focusFilter = false
				}
				fInput.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
						p.Filter = ""
						p.filterOpen = false
						return true
					}
					return false
				})
				clearBtn := ui.ButtonBase(c.Key("close-filter")).Size(24, 24).Radius(5).Center().Shrink(0).
					Label(a.tr("关闭筛选", "Close filter")).Tooltip(a.tr("清除并关闭筛选", "Clear and close filter")).
					Background(ui.Transparent).OnClick(func() {
					p.Filter = ""
					p.filterOpen = false
				})
				if clearBtn.Hovered() {
					clearBtn.Background(theme.SurfaceHover)
				}
				clearBtn.Children(func() {
					ui.Text(c, "×").FontSize(interfaceTextSize(c, 14)).TextColor(theme.TextMuted)
				})
			})
		}
		sortHeader := func(label string, field sftpfs.SortField, width float32, alignEnd bool) {
			txt := label
			if p.SortField == field {
				if p.SortDesc {
					txt += " ↓"
				} else {
					txt += " ↑"
				}
			}
			b := ui.ButtonBase(c.Key(field)).Height(24).Background(ui.Transparent).Label(label).OnClick(func() {
				if p.SortField == field {
					p.SortDesc = !p.SortDesc
				} else {
					p.SortField = field
					p.SortDesc = false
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
			if showSize {
				sortHeader(a.tr("大小", "Size"), sftpfs.SortSize, sftpSizeWidth, true)
			}
			if showTime {
				sortHeader(a.tr("修改时间", "Modified"), sftpfs.SortModTime, sftpTimeWidth, true)
			}
			if showPerm {
				ui.Text(c, a.tr("权限", "Mode")).Width(sftpPermWidth).Shrink(0).TextAlign(ui.End).
					FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
			}
		})
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.Border)

		visible := p.VisibleItems()
		if len(visible) == 0 && p.Dir != "" && (!f.localOnly || !f.busy) {
			emptyMsg := a.tr("空文件夹", "Empty folder")
			if strings.TrimSpace(p.Filter) != "" {
				emptyMsg = a.tr("没有匹配的文件", "No matching files")
			}
			ui.Text(c, emptyMsg).TextColor(theme.TextMuted).Margin(12, 12)
		}
		ui.List(c, &p.list, len(visible), func(i int) {
			if paneClosed() {
				return
			}
			item := visible[i]
			name := item.Name()
			key := c.Key(name)
			sel := p.IsSelected(name)
			row := ui.ButtonBase(key).Height(29).FillWidth().PaddingX(12).Gap(8).AlignItems(ui.Center).
				Label(name).Tooltip(name).Selected(sel).Background(ui.Transparent).
				ContextMenu(func(m *ui.Menu) { a.fileContextMenu(c, m, s, node, f, p, item) }).
				OnClick(func() {
					if node != nil && s != nil {
						s.setActivePane(node)
					}
					mods := c.Modifiers()
					switch {
					case mods&ui.Shift != 0:
						p.SelectRange(name)
					case mods&ui.Super != 0:
						p.ToggleSelected(name)
					default:
						p.SelectOnly(name)
					}
				})
			if paneClosed() {
				return
			}
			if !f.localOnly && (item.Mode().IsRegular() || item.IsDir()) {
				row.Drag(sftpDragPayload{session: f, fromRemote: isRemote, anchorName: name})
			}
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
					a.openFileSessionPreview(s, f, item)
				}
			}
			if ready && isRemote && item.Mode().IsRegular() && row.Shortcut(0, ui.KeySpace) {
				a.openFileSessionPreview(s, f, item)
			}
			row.Children(func() {
				sftpItemIcon(key, item)
				ui.Text(key, name).SingleLine().Grow(1).MinWidth(0).FontSize(interfaceTextSize(c, 12))
				if showSize {
					ui.Text(key, sftpItemSize(item)).SingleLine().Width(sftpSizeWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				}
				if showTime {
					ui.Text(key, sftpItemTime(item)).SingleLine().Width(sftpTimeWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				}
				if showPerm {
					ui.Text(key, item.Mode().Perm().String()).SingleLine().Width(sftpPermWidth).Shrink(0).TextAlign(ui.End).
						FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
				}
			})
		}).Grow(1).MinHeight(0).FillWidth()
	})
}

type breadcrumbSegment struct {
	label    string
	fullPath string
}

func splitSFTPBreadcrumbs(dir string, remote bool) []breadcrumbSegment {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	sep := string(filepath.Separator)
	if remote {
		sep = "/"
	}
	cleaned := dir
	if remote {
		cleaned = path.Clean(dir)
	} else {
		cleaned = filepath.Clean(dir)
	}
	if cleaned == sep {
		return []breadcrumbSegment{{label: sep, fullPath: sep}}
	}
	var segments []breadcrumbSegment
	if strings.HasPrefix(cleaned, sep) {
		segments = append(segments, breadcrumbSegment{label: sep, fullPath: sep})
		cleaned = strings.TrimPrefix(cleaned, sep)
	}
	parts := strings.Split(cleaned, sep)
	acc := ""
	if len(segments) > 0 {
		acc = sep
	}
	for _, part := range parts {
		if part == "" {
			continue
		}
		if acc == "" {
			acc = part
		} else if acc == sep {
			acc = sep + part
		} else {
			acc = acc + sep + part
		}
		segments = append(segments, breadcrumbSegment{label: part, fullPath: acc})
	}
	return segments
}

func (a *localTerm) renderSFTPBreadcrumbs(c *ui.Context, p *filePane, title string, ready, isRemote bool, navigate func(string)) {
	theme := c.Theme()
	segments := splitSFTPBreadcrumbs(p.Dir, isRemote)
	editTip := title + " · " + a.tr("编辑路径", "Edit path")
	startEdit := func() {
		if !ready {
			return
		}
		p.Input = p.Dir
		p.editingPath = true
		p.focusPath = true
	}
	ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 4, 0, 6).Gap(2).AlignItems(ui.Center).
		Radius(6).Background(theme.Surface).Border(1, theme.Border).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Height(26).AlignItems(ui.Center).Gap(1).Children(func() {
				for i, seg := range segments {
					targetPath := seg.fullPath
					isLast := i == len(segments)-1
					display := seg.label
					if display != "/" && display != `\` && !strings.HasSuffix(display, "/") {
						display += "/"
					}
					crumb := ui.ButtonBase(c.Key("crumb:" + targetPath)).Height(22).PaddingX(3).Radius(4).Center().
						TabStop(false).Disabled(!ready).Label(display).Tooltip(targetPath).Background(ui.Transparent).
						OnClick(func() {
							if isLast {
								startEdit()
							} else {
								navigate(targetPath)
							}
						})
					if isLast && p.lastCrumb != p.Dir {
						crumb.ScrollIntoView()
						p.lastCrumb = p.Dir
					}
					if crumb.Hovered() {
						crumb.Background(theme.SurfaceHover)
					}
					textColor := theme.TextMuted
					if isLast {
						textColor = theme.Text
					}
					crumb.Children(func() {
						txt := ui.Text(c, display).SingleLine().FontSize(interfaceTextSize(c, 11.5)).TextColor(textColor)
						if isLast {
							txt.Bold()
						}
					})
				}
				spacerBtn := ui.ButtonBase(c.Key("crumb-edit-space")).Height(22).MinWidth(16).Grow(1).
					TabStop(false).Disabled(!ready).Label(editTip).Tooltip(p.Dir).Background(ui.Transparent).
					OnClick(startEdit)
				_ = spacerBtn
			})
		})
		editBtn := ui.ButtonBase(c.Key("edit-path-btn")).Size(20, 20).Radius(4).Center().Shrink(0).
			Disabled(!ready).Label(editTip).Tooltip(editTip).Background(ui.Transparent).OnClick(startEdit)
		if editBtn.Hovered() {
			editBtn.Background(theme.SurfaceHover)
		}
		editBtn.Children(func() {
			ui.Text(c, "✎").FontSize(interfaceTextSize(c, 11)).TextColor(theme.TextMuted)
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

func (a *localTerm) sftpConnectionView(c *ui.Context, node *paneNode, f *fileSession, authTerm *terminal.Terminal, isActivePane bool) {
	if f.connectErr != nil {
		ui.Text(c, a.tr("连接失败：", "Connection failed: ")+a.formatError(f.connectErr)).Margin(6, 10)
	} else {
		ui.Text(c, a.tr("正在连接 SSH，请在下方完成认证。", "Connecting over SSH. Complete authentication below.")).Margin(6, 10)
	}
	if authTerm != nil {
		view := terminal.View(c, authTerm).Grow(1).MinHeight(0)
		if node != nil {
			view.Bind(&node.view)
		}
		if isActivePane && a.workspace.focusTab {
			view.Focus()
			a.workspace.focusTab = false
		}
	}
}

func (a *localTerm) fileContextMenu(c *ui.Context, m *ui.Menu, s *session, node *paneNode, f *fileSession, p *filePane, item os.FileInfo) {
	if node != nil && s != nil {
		s.setActivePane(node)
	}
	disabled := f.busy || p.Dir == ""
	if item != nil {
		name := item.Name()
		if !p.IsSelected(name) {
			p.SelectOnly(name)
		}
		selected := p.SelectedItems()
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
		if p == &f.remote && item.Mode().IsRegular() {
			if m.Item(a.tr("只读预览", "Read-only Preview")).Disabled(disabled || f.client == nil).Chosen() {
				a.openFileSessionPreview(s, f, item)
			}
			if m.Item(a.tr("编辑文件", "Edit File")).Disabled(disabled || f.client == nil).Chosen() {
				a.openFileSessionEdit(s, f, item)
			}
			if m.Item(a.tr("用本地编辑器打开", "Open in Local Editor")).Disabled(disabled || f.client == nil).Chosen() {
				a.openRemoteFileInLocalEditor(f, f.location(p).Resolve(item.Name()))
			}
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
	favorite := store.SFTPFavorite{Path: p.Dir}
	if item != nil {
		favorite = store.SFTPFavorite{Path: f.location(p).Resolve(item.Name()), File: !item.IsDir()}
	}
	if m.Item(a.tr("复制路径", "Copy Path")).Disabled(p.Dir == "").Chosen() {
		c.Services().WriteClipboard(favorite.Path)
	}
	a.sftpFavoriteItem(c, m, s, f, p, favorite, a.tr("收藏此路径", "Add Path to Favorites"))
	if m.Item(a.tr("刷新", "Refresh")).Disabled(disabled).Chosen() {
		a.refreshFiles(f, p, p.Dir, nil)
	}
	if !f.localOnly || (node != nil && s != nil && s.paneCount() > 1) {
		m.Separator()
		if !f.localOnly {
			toggleLabel := a.tr("隐藏本地栏", "Hide Local Pane")
			if f.localCollapsed {
				toggleLabel = a.tr("显示本地栏", "Show Local Pane")
			}
			if m.Item(toggleLabel).Chosen() {
				f.localCollapsed = !f.localCollapsed
			}
		}
		if node != nil && s != nil && s.paneCount() > 1 {
			if m.Item(a.tr("关闭当前分屏", "Close Active Pane")).Chosen() {
				a.closePaneNode(s, node)
			}
		}
	}
}

func (a *localTerm) fileActionDialog(c *ui.Context, f *fileSession, form *fileForm) {
	theme := c.Theme()
	ui.Modal(c, &form.open, func() {
		width := float32(340)
		if form.batchConflict != nil || form.conflict != nil {
			width = 390
		}
		ui.Column(c).Width(width).Gap(10).Children(func() {
			ui.Text(c, form.title).FontSize(interfaceTextSize(c, 16)).Bold()
			if form.batchConflict != nil {
				msg := a.tr("远程已存在「%s」等 %d 个同名项目。", "“%s” and %d total items already exist on the remote server.")
				if form.downloading {
					msg = a.tr("本地已存在「%s」等 %d 个同名项目。", "“%s” and %d total items already exist locally.")
				}
				ui.Text(c, fmt.Sprintf(msg, form.name, form.conflictCount))
				ui.Row(c).Wrap().Justify(ui.End).Gap(6).Margin(4, 0, 0).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
					ui.Button(c, a.tr("跳过冲突", "Skip Existing")).OnClick(func() {
						form.open = false
						form.batchConflict(batchConflictSkip)
					})
					if form.canOverwrite {
						ui.Button(c, a.tr("全部覆盖", "Overwrite All")).OnClick(func() {
							form.open = false
							form.batchConflict(batchConflictOverwrite)
						})
					}
					ui.PrimaryButton(c, a.tr("自动重命名", "Auto Rename")).OnClick(func() {
						form.open = false
						form.batchConflict(batchConflictRename)
					})
				})
				return
			}
			if form.conflict != nil {
				msg := a.tr("远程已存在「%s」。", "“%s” already exists on the remote server.")
				if form.downloading {
					msg = a.tr("本地已存在「%s」。", "“%s” already exists locally.")
				}
				ui.Text(c, fmt.Sprintf(msg, form.name))
				if form.srcInfo != nil && form.dstInfo != nil {
					ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(6).
						Background(theme.Surface).Border(1, theme.Border).Children(func() {
						for _, row := range []struct {
							label string
							info  os.FileInfo
						}{
							{a.tr("待传输：", "Source:"), form.srcInfo},
							{a.tr("已存在：", "Existing:"), form.dstInfo},
						} {
							detail := a.tr("文件夹", "Folder")
							if row.info.Mode().IsRegular() {
								detail = formatByteCount(row.info.Size())
							}
							if ts := sftpItemTime(row.info); ts != "" {
								detail += " · " + ts
							}
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, row.label).FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.TextMuted).Width(56).Shrink(0)
								ui.Text(c, detail).SingleLine().FontSize(interfaceTextSize(c, 11.5)).TextColor(theme.Text)
							})
						}
					})
				}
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
				parsed, parseErr := strconv.ParseUint(strings.TrimSpace(form.chmodMode), 8, 32)
				validMode := parseErr == nil && parsed <= 0o7777
				applyChmod := func() {
					if f.busy || !validMode {
						return
					}
					form.open = false
					p := form.pane
					item := form.item
					mode := os.FileMode(parsed)
					a.refreshFiles(f, p, p.Dir, func(loc sftpfs.Location) error {
						return loc.Chmod(item.Name(), mode)
					})
				}
				formInput(c, a.tr("八进制权限（如 0644 或 0755）", "Octal mode (e.g. 0644 or 0755)"), &form.chmodMode, "0644").
					AutoFocus().OnSubmit(applyChmod)
				ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
					ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
					ui.PrimaryButton(c, a.tr("应用", "Apply")).Disabled(f.busy || !validMode).OnClick(applyChmod)
				})
				return
			}
			canSubmit := !f.busy && (form.remove || (sftpfs.ValidFileName(form.name) && (form.item == nil || form.item.Name() != form.name)))
			commitForm := func() {
				if !canSubmit {
					return
				}
				form.open = false
				p := form.pane
				name, item, items, remove := form.name, form.item, form.items, form.remove
				a.refreshFiles(f, p, p.Dir, func(loc sftpfs.Location) error {
					switch {
					case remove:
						targets := items
						if len(targets) == 0 && item != nil {
							targets = []os.FileInfo{item}
						}
						for _, it := range targets {
							if err := loc.RemoveTree(f.ctx, it.Name()); err != nil {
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
			}
			if form.remove {
				if len(form.items) > 1 {
					ui.Text(c, fmt.Sprintf(a.tr("删除所选的 %d 个项目？", "Delete %d selected items?"), len(form.items)))
				} else {
					message := a.tr("删除「%s」？", "Delete “%s”?")
					if form.item.IsDir() {
						message = a.tr("删除文件夹「%s」及其全部内容？", "Delete folder “%s” and all of its contents?")
					}
					ui.Text(c, fmt.Sprintf(message, form.item.Name()))
				}
			} else {
				formInput(c, a.tr("名称", "Name"), &form.name, "").AutoFocus().OnSubmit(commitForm)
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, a.tr("取消", "Cancel")).OnClick(func() { form.open = false })
				if form.remove {
					ui.Button(c, a.tr("确认删除", "Confirm Delete")).TextColor(theme.Danger).Disabled(!canSubmit).OnClick(commitForm)
				} else {
					confirm := a.tr("创建", "Create")
					if form.item != nil {
						confirm = a.tr("保存", "Save")
					}
					ui.PrimaryButton(c, confirm).Disabled(!canSubmit).OnClick(commitForm)
				}
			})
		})
	})
}

func (f *fileSession) location(p *filePane) sftpfs.Location {
	loc := sftpfs.Location{Dir: p.Dir}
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
	destDir := destination.Dir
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
		cancelled := tctx.Err() == context.Canceled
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
			if readErr == nil && destination.Dir == destDir {
				destination.Show(current, items)
			}
			if err != nil {
				if cancelled {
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
				srcInfo:      item,
				dstInfo:      existing,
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
	cloned := slices.Clone(items)

	runBatch := func(policy batchConflictChoice) {
		label := fmt.Sprintf(a.tr("批量传输 %d 项", "Batch transfer (%d items)"), len(cloned))
		a.runBackgroundTransfer(f, destination, label, func(ctx context.Context, onProgress sftpfs.ProgressFunc) error {
			for _, item := range cloned {
				if err := ctx.Err(); err != nil {
					return err
				}
				name := item.Name()
				if !sftpfs.ValidFileName(name) {
					continue
				}
				destName := name
				overwrite := false
				if existing, err := target.Stat(name); err == nil {
					switch policy {
					case batchConflictSkip:
						continue
					case batchConflictOverwrite:
						if item.Mode().IsRegular() && existing.Mode().IsRegular() {
							overwrite = true
						} else {
							candidate, uerr := sftpfs.UniqueName(ctx, target, name, item.IsDir())
							if uerr != nil {
								return uerr
							}
							destName = candidate
						}
					default:
						candidate, uerr := sftpfs.UniqueName(ctx, target, name, item.IsDir())
						if uerr != nil {
							return uerr
						}
						destName = candidate
					}
				}
				var err error
				if item.IsDir() {
					err = sftpfs.CopyDirectoryWithProgress(ctx, source, target, name, destName, onProgress)
				} else if item.Mode().IsRegular() {
					err = sftpfs.CopyFileWithProgress(ctx, source, target, name, destName, overwrite, onProgress)
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
	}

	a.runTask(func() func() {
		var firstConflict string
		conflictCount := 0
		canOverwriteAny := false
		for _, item := range cloned {
			name := item.Name()
			if !sftpfs.ValidFileName(name) {
				continue
			}
			if existing, err := target.Stat(name); err == nil {
				if firstConflict == "" {
					firstConflict = name
				}
				conflictCount++
				if item.Mode().IsRegular() && existing.Mode().IsRegular() {
					canOverwriteAny = true
				}
			}
		}
		return func() {
			if f.ctx.Err() != nil {
				return
			}
			if conflictCount == 0 {
				runBatch(batchConflictRename)
				return
			}
			conflictTitle := a.tr("批量上传名称冲突", "Batch Upload Conflicts")
			if downloading {
				conflictTitle = a.tr("批量下载名称冲突", "Batch Download Conflicts")
			}
			f.form = &fileForm{
				title:         conflictTitle,
				name:          firstConflict,
				conflictCount: conflictCount,
				downloading:   downloading,
				canOverwrite:  canOverwriteAny,
				open:          true,
				batchConflict: runBatch,
			}
			f.status = ""
		}
	})
}

func (a *localTerm) uploadDroppedFiles(f *fileSession, paths []string) {
	if f.transferring || f.client == nil || f.remote.Dir == "" || len(paths) == 0 {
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

func (a *localTerm) openSSHFromSFTP(s *session, f *fileSession, remoteDir string) {
	entryID := ""
	if f != nil {
		entryID = f.entryID
	}
	if entryID == "" && s != nil {
		entryID = s.entryID
	}
	e := a.tree.byID(entryID)
	if e.Kind != store.Host && f != nil {
		e = f.launchEntry
	}
	if e.Kind != store.Host && s != nil {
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
	a.updateFilesWithHistory(f, p, dir, selection, true, change, after)
}

func (a *localTerm) updateFilesWithHistory(f *fileSession, p *filePane, dir, selection string, pushHistory bool, change func(sftpfs.Location) error, after func()) {
	if f.busy || p.Dir == "" || dir == "" || p == &f.remote && f.client == nil {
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
				p.editingPath = false
				p.Show(current, items)
				if pushHistory {
					p.recordHistory(current)
				}
			}
			if err != nil {
				f.status = strings.TrimSpace(a.formatError(err))
				return
			}
			f.status = ""
			if selection != "" {
				p.SelectOnly(selection)
				if p.CurrentItem() == nil {
					p.ClearSelection()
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
