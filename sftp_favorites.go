package main

import (
	"maps"
	"path"
	"path/filepath"
	"slices"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func sftpFavoriteGroup(s *session, f *fileSession, p *filePane) string {
	if p == &f.local {
		return ""
	}
	if f.entryID != "" {
		return f.entryID
	}
	if s != nil {
		return s.entryID
	}
	return ""
}

func (a *localTerm) sftpFavoritesMenu(c *ui.Context, m *ui.Menu, s *session, f *fileSession, p *filePane) {
	a.sftpFavoriteItem(c, m, s, f, p, store.SFTPFavorite{Path: p.Dir}, a.tr("收藏当前目录", "Add Current Folder to Favorites"))
	favorites := a.settings.state.SFTPFavorites[sftpFavoriteGroup(s, f, p)]
	if len(favorites) == 0 {
		return
	}
	m.Separator()
	for _, favorite := range favorites {
		if m.Item(favorite.Path).Disabled(f.busy).Chosen() {
			dir, name := favorite.Path, ""
			if favorite.File {
				dir, name = path.Dir(dir), path.Base(dir)
				if p == &f.local {
					dir, name = filepath.Dir(favorite.Path), filepath.Base(favorite.Path)
				}
			}
			a.refreshFileSelection(f, p, dir, name, nil)
		}
	}
	m.Submenu(a.tr("移除收藏", "Remove Favorite"), func(m *ui.Menu) {
		for _, favorite := range favorites {
			if m.Item(favorite.Path).Chosen() {
				a.setSFTPFavorite(c, s, f, p, favorite, false)
			}
		}
	})
}

func (a *localTerm) sftpFavoriteItem(c *ui.Context, m *ui.Menu, s *session, f *fileSession, p *filePane, favorite store.SFTPFavorite, label string) {
	favorites := a.settings.state.SFTPFavorites[sftpFavoriteGroup(s, f, p)]
	saved := slices.ContainsFunc(favorites, func(item store.SFTPFavorite) bool { return item.Path == favorite.Path })
	if m.Item(label).Checked(saved).Disabled(favorite.Path == "" || saved || a.settings.statePath == "").Chosen() {
		a.setSFTPFavorite(c, s, f, p, favorite, true)
	}
}

func (a *localTerm) setSFTPFavorite(c *ui.Context, s *session, f *fileSession, p *filePane, favorite store.SFTPFavorite, add bool) {
	group := sftpFavoriteGroup(s, f, p)
	next := a.settings.state.Clone()
	next.SFTPFavorites = maps.Clone(next.SFTPFavorites)
	if next.SFTPFavorites == nil {
		next.SFTPFavorites = make(map[string][]store.SFTPFavorite)
	}
	favorites := slices.Clone(next.SFTPFavorites[group])
	if add {
		favorites = append(favorites, favorite)
	} else {
		favorites = slices.DeleteFunc(favorites, func(saved store.SFTPFavorite) bool { return saved == favorite })
	}
	if len(favorites) == 0 {
		delete(next.SFTPFavorites, group)
	} else {
		next.SFTPFavorites[group] = favorites
	}
	a.saveAppStateAsync(c, next)
}
