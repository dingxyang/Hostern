package sftpfs

import "os"

type paneFilter struct {
	query        string
	hidden, desc bool
	field        SortField
}
type Pane struct {
	visible     []os.FileInfo
	cached      bool
	filterKey   paneFilter
	Dir         string
	Input       string
	items       []os.FileInfo
	Selected    string
	anchor      string
	selectedSet map[string]bool
	selection   []os.FileInfo
	SortField   SortField
	SortDesc    bool
	ShowHidden  bool
	Filter      string
}

func (p *Pane) Show(dir string, items []os.FileInfo) {
	p.cached = false
	p.selection = nil
	p.visible = nil
	p.Dir, p.Input, p.items, p.Selected, p.anchor = dir, dir, items, "", ""
	p.selectedSet = nil
}

func (p *Pane) VisibleItems() []os.FileInfo {
	key := paneFilter{p.Filter, p.ShowHidden, p.SortDesc, p.SortField}
	if !p.cached || p.filterKey != key {
		p.visible = FilterEntries(p.items, FilterOptions{Query: p.Filter, ShowHidden: p.ShowHidden})
		SortEntries(p.visible, p.SortField, p.SortDesc)
		p.cached, p.filterKey = true, key
	}
	return p.visible
}

func (p *Pane) IsSelected(name string) bool {
	if len(p.selectedSet) > 0 {
		return p.selectedSet[name]
	}
	return p.Selected != "" && p.Selected == name
}

func (p *Pane) SelectOnly(name string) {
	p.selection = nil
	p.Selected = name
	p.anchor = name
	p.selectedSet = map[string]bool{name: true}
}

func (p *Pane) SelectRange(name string) {
	visible := p.VisibleItems()
	if len(visible) == 0 {
		return
	}
	anchor := p.anchor
	if anchor == "" {
		anchor = p.Selected
	}
	startIdx, endIdx := -1, -1
	for i, item := range visible {
		if item.Name() == anchor {
			startIdx = i
		}
		if item.Name() == name {
			endIdx = i
		}
	}
	if startIdx < 0 || endIdx < 0 {
		p.SelectOnly(name)
		return
	}
	if startIdx > endIdx {
		startIdx, endIdx = endIdx, startIdx
	}
	p.selection = nil
	p.selectedSet = make(map[string]bool, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		p.selectedSet[visible[i].Name()] = true
	}
	p.Selected = name
}

func (p *Pane) SelectAllVisible() {
	visible := p.VisibleItems()
	if len(visible) == 0 {
		return
	}
	p.selection = nil
	p.selectedSet = make(map[string]bool, len(visible))
	for _, item := range visible {
		p.selectedSet[item.Name()] = true
	}
	if p.Selected == "" || !p.selectedSet[p.Selected] {
		p.Selected = visible[0].Name()
	}
	if p.anchor == "" {
		p.anchor = p.Selected
	}
}

func (p *Pane) ToggleSelected(name string) {
	p.selection = nil
	p.anchor = name
	if p.selectedSet == nil {
		p.selectedSet = make(map[string]bool)
		if p.Selected != "" {
			p.selectedSet[p.Selected] = true
		}
	}
	if p.selectedSet[name] {
		delete(p.selectedSet, name)
		if p.Selected == name {
			p.Selected = ""
			for k := range p.selectedSet {
				p.Selected = k
				break
			}
		}
	} else {
		p.selectedSet[name] = true
		p.Selected = name
	}
}

func (p *Pane) SelectedItems() []os.FileInfo {
	if p.Selected == "" && len(p.selectedSet) == 0 {
		return nil
	}
	if p.selection == nil {
		p.selection = make([]os.FileInfo, 0, len(p.selectedSet))
		for _, item := range p.items {
			if p.IsSelected(item.Name()) {
				p.selection = append(p.selection, item)
			}
		}
	}
	return p.selection
}

func (p *Pane) CurrentItem() os.FileInfo {
	for _, item := range p.items {
		if item.Name() == p.Selected {
			return item
		}
	}
	return nil
}

func (p *Pane) ClearSelection() {
	p.Selected = ""
	p.anchor = ""
	p.selectedSet = nil
	p.selection = nil
}
