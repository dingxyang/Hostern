package main

import (
	"crypto/rand"
	"reflect"
	"strconv"

	"github.com/dingxyang/localterm/internal/herdr"
	"github.com/dingxyang/localterm/internal/store"
	"github.com/dingxyang/localterm/internal/terminal"
	"github.com/egoist/mygo/ui"
)

func (a *localTerm) estimatedGrid() herdr.InitialSize {
	w, h := a.workspace.windowW, a.workspace.windowH
	if w <= 0 || h <= 0 {
		return herdr.InitialSize{Cols: 80, Rows: 24}
	}
	if a.currentViewMode() == viewModeSidebar && !a.workspace.sidebarHidden {
		w -= a.workspace.sidebar
	}
	if a.currentViewMode() == viewModeProjects {
		w -= 60
	}
	size, _ := strconv.ParseFloat(a.settings.prefs.Size, 32)
	if size <= 0 {
		size = 13
	}
	lh, _ := strconv.ParseFloat(a.settings.prefs.LineHeight, 32)
	if lh <= 0 {
		lh = 1
	}
	return herdr.InitialSize{Cols: max(1, int(float64(w-8)/(size*.61))), Rows: max(1, int(float64(h-40)/(size*1.25*lh)))}
}

func snapshotPane(n *paneNode) *store.WorkspacePane {
	if n == nil {
		return nil
	}
	if n.isLeaf() {
		if n.herdrAddress == "" {
			return nil
		}
		return &store.WorkspacePane{Address: n.herdrAddress, CreatedMS: n.createdMS}
	}
	first, second := snapshotPane(n.first), snapshotPane(n.second)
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
	return &store.WorkspacePane{Axis: axis, Size: n.size, First: first, Second: second}
}

func (a *localTerm) saveHerdrWorkspace() {
	if a.workspace.restorePending || a.workspace.openOnStart || !a.settings.prefs.HerdrCore || a.settings.statePath == "" {
		return
	}
	var tabs []store.WorkspaceTab
	for _, s := range a.workspace.tabs {
		root := snapshotPane(s.rootPane)
		if root == nil {
			continue
		}
		c := s.tabColor
		tab := store.WorkspaceTab{Name: s.name, Root: root, Pinned: s.pinned, ManualTitle: s.manualTitle, Color: [4]byte{c.R, c.G, c.B, c.A}, Active: s == a.workspace.active}
		if s.activePane != nil {
			tab.Focus = s.activePane.herdrAddress
		}
		tabs = append(tabs, tab)
	}
	if reflect.DeepEqual(tabs, a.settings.state.Workspace) {
		return
	}
	next := a.settings.state.Clone()
	next.Workspace = tabs
	a.saveAppStateAsync(nil, next)
}

// Rebuild only live leaves. Creation times distinguish addresses reused after
// a daemon restart. Missing siblings collapse into the surviving pane.
func restorePane(p *store.WorkspacePane, live map[string]herdr.TerminalInfo) *paneNode {
	if p == nil {
		return nil
	}
	if p.Address != "" {
		info, ok := live[p.Address]
		if !ok || info.CreatedMS != p.CreatedMS {
			return nil
		}
		delete(live, p.Address)
		entry := store.Entry{ID: info.Labels["hostern.entry"], Kind: store.Local, Name: info.DisplayName(), Path: info.CWD}
		n := newLeafPane(entry, nil)
		n.herdrAddress, n.createdMS = info.Address, info.CreatedMS
		return n
	}
	first, second := restorePane(p.First, live), restorePane(p.Second, live)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	axis := splitHorizontal
	if p.Axis == "vertical" {
		axis = splitVertical
	}
	return &paneNode{id: rand.Text(), axis: axis, size: p.Size, first: first, second: second}
}

func (a *localTerm) restoreHerdrWorkspace(infos []herdr.TerminalInfo) {
	if !a.workspace.restorePending {
		return
	}
	a.workspace.restorePending = false
	live := make(map[string]herdr.TerminalInfo)
	byAddress := make(map[string]herdr.TerminalInfo)
	attached := a.attachedHerdrMap()
	for _, info := range infos {
		if info.IsLive() && attached[info.Address] == nil {
			live[info.Address] = info
			byAddress[info.Address] = info
		}
	}
	selected := a.workspace.active
	for _, tab := range a.settings.state.Workspace {
		root := restorePane(tab.Root, live)
		if root == nil {
			continue
		}
		leaves := root.leaves()
		active := leaves[0]
		for _, n := range leaves {
			if n.herdrAddress == tab.Focus {
				active = n
			}
		}
		c := tab.Color
		s := &session{name: tab.Name, entryID: active.launchEntry.ID, kind: store.Local, launchEntry: active.launchEntry, rootPane: root, activePane: active, pinned: tab.Pinned, manualTitle: tab.ManualTitle, tabColor: ui.Color{R: c[0], G: c[1], B: c[2], A: c[3]}}
		a.workspace.tabs = append(a.workspace.tabs, s)
		if selected == nil || tab.Active && a.workspace.active == nil {
			selected = s
		}
		for _, leaf := range leaves {
			a.attachHerdrPane(s, leaf, byAddress[leaf.herdrAddress])
		}
	}
	if selected != nil {
		a.activate(selected)
	}
	a.saveHerdrWorkspace()
	if len(a.workspace.tabs) == 0 {
		a.workspace.openOnStart = !a.settings.prefs.SkipStartupTerminal
	}
}

func (a *localTerm) updateHerdrTerminals(list []herdr.TerminalInfo) {
	previous := a.herdr.statuses
	states := make(map[string]*herdr.Status, len(list))
	for _, info := range list {
		if info.Status != nil {
			states[info.Address] = info.Status
		}
	}
	a.modals.palette.cached = false
	a.herdr.terminals, a.herdr.statuses = list, states
	if a.settings.prefs.HerdrNotify && previous != nil {
		attached := a.attachedHerdrMap()
		for address, st := range states {
			old := previous[address]
			if old != nil && old.State == st.State {
				continue
			}
			if s := attached[address]; s != nil && (st.State == "error" || st.State == "done" || st.State == "blocked") {
				label, _ := a.herdrStatusLabel(st)
				a.notifyTerminalEvent(s, s.name+" · "+label, st.Msg, false)
			}
		}
	}
}
func (a *localTerm) tabHerdrStatus(s *session) *herdr.Status {
	if !a.herdr.connected || len(a.herdr.statuses) == 0 {
		return nil
	}
	var best *herdr.Status
	for _, addr := range s.herdrAddresses() {
		st := a.herdr.statuses[addr]
		if st == nil {
			continue
		}
		if statusPriority(st.State) > statusPriorityOf(best) {
			best = st
		}
	}
	return best
}

func statusPriority(state string) int {
	switch state {
	case "error":
		return 5
	case "blocked":
		return 4
	case "working":
		return 3
	case "done":
		return 2
	case "idle":
		return 1
	default:
		return 0
	}
}

func statusPriorityOf(st *herdr.Status) int {
	if st == nil {
		return 0
	}
	return statusPriority(st.State)
}

func oscToHerdrStatus(st *terminal.ProgramStatus) *herdr.Status {
	if st == nil {
		return nil
	}
	out := &herdr.Status{
		State: st.State,
		App:   st.App,
		Title: st.Title,
		Msg:   st.Msg,
	}
	if st.Kind != "" {
		k := st.Kind
		out.Kind = &k
	}
	if st.Progress != nil {
		p := *st.Progress
		out.Progress = &p
	}
	return out
}

// tabStatus returns the highest-priority program status across all panes of a
// tab, combining herdr-core reported states and direct OSC 7501 reports.
func (a *localTerm) tabStatus(s *session) *herdr.Status {
	best := a.tabHerdrStatus(s)
	if s == nil || !s.isTerminal() || s.rootPane == nil {
		return best
	}
	for _, leaf := range s.rootPane.leaves() {
		if leaf.files != nil {
			continue
		}
		st := leaf.oscStatus
		if st == nil && leaf.term != nil {
			st = leaf.term.ProgramStatus()
		}
		if st == nil {
			continue
		}
		// Ignore stale active states after the terminal process has exited.
		if leaf.term != nil && (st.State == "working" || st.State == "blocked") {
			select {
			case <-leaf.term.Done():
				continue
			default:
			}
		}
		cand := oscToHerdrStatus(st)
		if statusPriority(cand.State) > statusPriorityOf(best) {
			best = cand
		}
	}
	return best
}
