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
	p.Dir, p.Input, p.items, p.Selected = dir, dir, items, ""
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
	p.selectedSet = map[string]bool{name: true}
}

func (p *Pane) ToggleSelected(name string) {
	p.selection = nil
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
	p.selectedSet = nil
	p.selection = nil
}
