package main

import (
	"crypto/rand"
	"path/filepath"
	"slices"

	"github.com/dingxyang/localterm/internal/store"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) snapshotGeneralPane(s *session, n *paneNode) *store.SavedPaneSnapshot {
	if n == nil {
		return nil
	}
	if n.isLeaf() {
		if n.files != nil {
			return nil
		}
		entry := n.launchEntry
		if entry.Kind == "" && s != nil {
			entry = s.launchEntry
		}
		if entry.Kind == "" && s != nil && s.entryID != "" {
			entry = a.tree.byID(s.entryID)
		}
		switch entry.Kind {
		case store.Local:
			dir := entry.Path
			var resumeArgv []string
			var resumeCWD string
			if n.term != nil {
				if res := n.term.ProgramResume(); res != nil && len(res.Argv) > 0 {
					resumeArgv = append([]string(nil), res.Argv...)
					if res.CWD != "" && store.CheckDirectory(res.CWD) == nil {
						resumeCWD = res.CWD
						dir = res.CWD
					}
				}
				if resumeCWD == "" {
					if pdir := n.term.ProcessDir(); pdir != "" && store.CheckDirectory(pdir) == nil {
						dir = pdir
					} else if odir := n.term.Dir(); filepath.IsAbs(odir) && store.CheckDirectory(odir) == nil {
						dir = odir
					}
				}
			}
			if dir == "" {
				return nil
			}
			return &store.SavedPaneSnapshot{
				EntryID:    entry.ID,
				Kind:       store.Local,
				Name:       entry.Name,
				Path:       dir,
				ResumeArgv: resumeArgv,
				ResumeCWD:  resumeCWD,
			}
		case store.Host:
			if entry.Host == "" && entry.ID == "" {
				return nil
			}
			return &store.SavedPaneSnapshot{
				EntryID: entry.ID,
				Kind:    store.Host,
				Name:    entry.Name,
				Host:    entry.Host,
			}
		default:
			return nil
		}
	}
	first := a.snapshotGeneralPane(s, n.first)
	second := a.snapshotGeneralPane(s, n.second)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	axis := "horizontal"
	if n.axis == splitVertical {
		axis = "vertical"
	}
	return &store.SavedPaneSnapshot{
		Axis:   axis,
		Size:   n.size,
		First:  first,
		Second: second,
	}
}

func (a *localTerm) buildSavedTabSnapshots() []store.SavedTabSnapshot {
	var out []store.SavedTabSnapshot
	for _, s := range a.workspace.tabs {
		if s == nil || !s.isTerminal() {
			continue
		}
		root := a.snapshotGeneralPane(s, s.ensureRootPane())
		if root == nil {
			continue
		}
		c := s.tabColor
		out = append(out, store.SavedTabSnapshot{
			Name:        s.name,
			EntryID:     s.entryID,
			Pinned:      s.pinned,
			ManualTitle: s.manualTitle,
			Color:       [4]byte{c.R, c.G, c.B, c.A},
			Active:      s == a.workspace.active,
			Root:        root,
		})
	}
	return out
}

func (a *localTerm) saveGeneralWorkspaceNow() {
	if a.settings.statePath == "" || !a.settings.prefs.RestoreWorkspace {
		return
	}
	next := a.settings.state.Clone()
	next.SavedSession = a.buildSavedTabSnapshots()
	if saver := a.ensureStateSaver(); saver != nil {
		_ = saver.SaveNow(next)
		a.settings.state = next
		return
	}
	_ = store.SaveAppState(a.settings.statePath, next)
	a.settings.state = next
}

func (a *localTerm) resolveSavedPaneEntry(snap *store.SavedPaneSnapshot) (store.Entry, bool) {
	if snap == nil {
		return store.Entry{}, false
	}
	if snap.EntryID != "" {
		if saved := a.tree.byID(snap.EntryID); saved.ID != "" {
			saved.StartupCommand = ""
			if saved.Kind == store.Local && snap.Path != "" && store.CheckDirectory(snap.Path) == nil {
				saved.Path = snap.Path
			}
			return saved, true
		}
	}
	switch snap.Kind {
	case store.Local:
		if snap.Path == "" || store.CheckDirectory(snap.Path) != nil {
			return store.Entry{}, false
		}
		name := snap.Name
		if name == "" {
			name = filepath.Base(snap.Path)
		}
		return store.Entry{Kind: store.Local, Name: name, Path: snap.Path}, true
	case store.Host:
		if snap.Host == "" {
			return store.Entry{}, false
		}
		name := snap.Name
		if name == "" {
			name = snap.Host
		}
		return store.Entry{Kind: store.Host, Name: name, Host: snap.Host}, true
	default:
		return store.Entry{}, false
	}
}

func (a *localTerm) buildRestoredPaneTree(snap *store.SavedPaneSnapshot) *paneNode {
	if snap == nil {
		return nil
	}
	if snap.Axis == "" {
		entry, ok := a.resolveSavedPaneEntry(snap)
		if !ok {
			return nil
		}
		leaf := newLeafPane(entry, nil)
		leaf.initialSize = a.estimatedGrid()
		if len(snap.ResumeArgv) > 0 {
			leaf.resumeArgv = append([]string(nil), snap.ResumeArgv...)
			leaf.resumeCWD = snap.ResumeCWD
		}
		return leaf
	}
	first := a.buildRestoredPaneTree(snap.First)
	second := a.buildRestoredPaneTree(snap.Second)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	axis := splitHorizontal
	if snap.Axis == "vertical" {
		axis = splitVertical
	}
	return &paneNode{
		id:     rand.Text(),
		axis:   axis,
		size:   snap.Size,
		first:  first,
		second: second,
	}
}

func (a *localTerm) restoreGeneralWorkspace() bool {
	snapshots := a.settings.state.SavedSession
	if len(snapshots) == 0 {
		return false
	}
	var activeTarget *session
	restoredCount := 0

	for _, tabSnap := range snapshots {
		root := a.buildRestoredPaneTree(tabSnap.Root)
		if root == nil {
			continue
		}
		leaves := root.leaves()
		if len(leaves) == 0 {
			continue
		}
		primaryLeaf := leaves[0]
		primaryEntry := primaryLeaf.launchEntry
		c := tabSnap.Color
		s := &session{
			entryID:     tabSnap.EntryID,
			name:        tabSnap.Name,
			kind:        primaryEntry.Kind,
			launchEntry: primaryEntry,
			rootPane:    root,
			activePane:  primaryLeaf,
			pinned:      tabSnap.Pinned,
			manualTitle: tabSnap.ManualTitle,
			tabColor:    ui.Color{R: c[0], G: c[1], B: c[2], A: c[3]},
		}
		if s.entryID == "" {
			s.entryID = primaryEntry.ID
		}
		if primaryEntry.Kind == store.Host {
			master, release, err := a.acquireMaster(primaryEntry)
			if err == nil {
				s.master, s.releaseMaster = master, release
			}
		}
		a.workspace.tabs = append(a.workspace.tabs, s)
		restoredCount++
		if activeTarget == nil || tabSnap.Active {
			activeTarget = s
		}

		for _, leaf := range leaves {
			a.startRestoredPane(s, leaf)
		}
	}

	if activeTarget != nil {
		a.activate(activeTarget)
	}
	return restoredCount > 0
}

func (a *localTerm) startRestoredPane(s *session, leaf *paneNode) {
	leaf.startError = ""
	launch := a.terminalLaunch()
	entry := leaf.launchEntry
	a.runTask(func() func() {
		term, info, err := a.newTerminalFor(entry, s, leaf, launch)
		return func() {
			if !slices.Contains(a.workspace.tabs, s) || (s.rootPane != nil && !s.rootPane.contains(leaf)) {
				if term != nil {
					_ = term.Close()
				}
				return
			}
			if err != nil {
				leaf.startError = a.formatError(err)
				return
			}
			leaf.herdrAddress, leaf.createdMS = info.Address, info.CreatedMS
			leaf.term = term
			if s.activePane == leaf {
				s.term = term
			}
			a.applyPaneTerminalPrefs(leaf, a.settings.prefs)
			if a.workspace.consoleTheme != nil && a.workspace.consoleTheme != launch.theme {
				term.SetTheme(a.workspace.consoleTheme, nil)
			}
		}
	})
}
