package store

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dingxyang/localterm/internal/sshconfig"
)

type EntryKind string

const (
	Category EntryKind = "category"
	Host     EntryKind = "ssh"
	Local    EntryKind = "local"
)

type Entry struct {
	ID                  string    `json:"id"`
	Parent              string    `json:"parent,omitempty"`
	Kind                EntryKind `json:"kind"`
	Name                string    `json:"name"`
	Host                string    `json:"host,omitempty"`
	User                string    `json:"user,omitempty"`
	Port                string    `json:"port,omitempty"`
	IdentityFile        string    `json:"identityFile,omitempty"`
	ProxyJump           string    `json:"proxyJump,omitempty"`
	ServerAliveInterval int       `json:"serverAliveInterval,omitempty"`
	PortForwards        string    `json:"portForwards,omitempty"`
	ExtraSSHArgs        string    `json:"extraSshArgs,omitempty"`
	Path                string    `json:"path,omitempty"`
	StartupCommand      string    `json:"startupCommand,omitempty"`
	ProxyDisabled       bool      `json:"proxyDisabled,omitempty"`
	ProxyURL            string    `json:"proxyUrl,omitempty"`
	NoProxy             string    `json:"noProxy,omitempty"`
	InProjects          bool      `json:"inProjects,omitempty"`
	HiddenInProjects    bool      `json:"hiddenInProjects,omitempty"`
	ProjectTitle        string    `json:"projectTitle,omitempty"`
	ProjectIcon         string    `json:"projectIcon,omitempty"`
	ProjectImage        string    `json:"projectImage,omitempty"`
}

func (e Entry) IsProject() bool {
	return e.Kind == Local && !e.HiddenInProjects || e.Kind == Host && e.InProjects
}

var (
	sshHost = regexp.MustCompile(`^[A-Za-z0-9_.:][A-Za-z0-9_.:%-]*$`)
	sshUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)
)

func (e Entry) Validated() (Entry, error) {
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" || strings.ContainsAny(e.Name, "\r\n\x00") {
		return e, &ValidationError{Code: ErrNameSingleLine, Field: "name"}
	}
	e.ProjectTitle = strings.TrimSpace(e.ProjectTitle)
	e.ProjectIcon = strings.TrimSpace(e.ProjectIcon)
	if strings.ContainsFunc(e.ProjectTitle, unicode.IsControl) {
		return e, &ValidationError{Code: ErrProjectTitleSingleLine, Field: "projectTitle"}
	}
	if strings.ContainsFunc(e.ProjectIcon, unicode.IsControl) || utf8.RuneCountInString(e.ProjectIcon) > 12 {
		return e, &ValidationError{Code: ErrProjectIconInvalid, Field: "projectIcon"}
	}
	if e.Kind == Category || strings.TrimSpace(e.StartupCommand) == "" {
		e.StartupCommand = ""
	} else {
		if strings.ContainsRune(e.StartupCommand, '\x00') {
			return e, &ValidationError{Code: ErrStartupCommandInvalid, Field: "startupCommand"}
		}
		e.StartupCommand = strings.ReplaceAll(e.StartupCommand, "\r\n", "\n")
		e.StartupCommand = strings.ReplaceAll(e.StartupCommand, "\r", "\n")
	}
	if e.Kind != Host {
		e.IdentityFile = ""
		e.ProxyJump = ""
		e.ServerAliveInterval = 0
		e.PortForwards = ""
		e.ExtraSSHArgs = ""
	}
	if e.Kind != Local {
		e.ProxyURL, e.NoProxy, e.ProxyDisabled = "", "", false
	}
	switch e.Kind {
	case Category:
		e.Host, e.User, e.Port, e.Path = "", "", "", ""
	case Local:
		if err := CheckDirectory(e.Path); err != nil {
			return e, err
		}
		e.Host, e.User, e.Port = "", "", ""
		e.ProxyURL, e.NoProxy = strings.TrimSpace(e.ProxyURL), strings.TrimSpace(e.NoProxy)
		if err := ValidateProxy(e.ProxyURL, e.NoProxy); err != nil {
			return e, err
		}
	case Host:
		e.Path = ""
		e.IdentityFile = strings.TrimSpace(e.IdentityFile)
		if e.IdentityFile != "" && (strings.ContainsFunc(e.IdentityFile, unicode.IsControl) ||
			(!filepath.IsAbs(e.IdentityFile) && !strings.HasPrefix(e.IdentityFile, "~/"))) {
			return e, &ValidationError{Code: ErrIdentityFilePath, Field: "identityFile"}
		}
		e.ProxyJump = strings.TrimSpace(e.ProxyJump)
		if e.ProxyJump != "" && (strings.ContainsFunc(e.ProxyJump, unicode.IsControl) || strings.ContainsAny(e.ProxyJump, " \t")) {
			return e, &ValidationError{Code: ErrSSHProxyJumpInvalid, Field: "proxyJump"}
		}
		if e.ServerAliveInterval < 0 || e.ServerAliveInterval > 86400 {
			return e, &ValidationError{Code: ErrSSHKeepAliveInvalid, Field: "serverAliveInterval"}
		}
		e.PortForwards = strings.TrimSpace(e.PortForwards)
		if e.PortForwards != "" {
			for _, pf := range sshconfig.SplitPortForwards(e.PortForwards) {
				if _, _, ok := sshconfig.ParsePortForward(pf); !ok {
					return e, &ValidationError{Code: ErrSSHPortForwardInvalid, Field: "portForwards", Detail: pf}
				}
			}
		}
		e.ExtraSSHArgs = strings.TrimSpace(e.ExtraSSHArgs)
		if e.ExtraSSHArgs != "" {
			if _, err := sshconfig.ParseExtraArgs(e.ExtraSSHArgs); err != nil {
				return e, &ValidationError{Code: ErrSSHExtraArgsInvalid, Field: "extraSshArgs", Cause: err}
			}
		}
		e.Host = strings.TrimSpace(e.Host)
		if strings.HasPrefix(e.Host, "[") && strings.HasSuffix(e.Host, "]") && strings.Contains(e.Host, ":") {
			e.Host = e.Host[1 : len(e.Host)-1]
		}
		e.User, e.Port = strings.TrimSpace(e.User), strings.TrimSpace(e.Port)
		if !sshHost.MatchString(e.Host) {
			return e, &ValidationError{Code: ErrSSHHostInvalid, Field: "host"}
		}
		if e.User != "" && !sshUser.MatchString(e.User) {
			return e, &ValidationError{Code: ErrSSHUserInvalid, Field: "user"}
		}
		if e.Port != "" {
			port, err := strconv.ParseUint(e.Port, 10, 16)
			if err != nil || port == 0 {
				return e, &ValidationError{Code: ErrSSHPortInvalid, Field: "port"}
			}
			e.Port = strconv.FormatUint(port, 10)
		}
	default:
		return e, &ValidationError{Code: ErrUnknownEntryKind, Field: "kind"}
	}
	return e, nil
}

func ValidateProxy(address, bypass string) error {
	if address != "" && !validProxyURL(address) {
		return &ValidationError{Code: ErrLocalProxyURLInvalid, Field: "proxyUrl"}
	}
	if strings.ContainsFunc(bypass, unicode.IsControl) {
		return &ValidationError{Code: ErrLocalProxyBypassInvalid, Field: "noProxy"}
	}
	return nil
}

func validProxyURL(value string) bool {
	if strings.ContainsFunc(value, unicode.IsSpace) || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.ContainsAny(value, "?#") {
		return false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return false
		}
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func CheckDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return &ValidationError{Code: ErrDirNotAbs, Field: "path"}
	}
	info, err := os.Stat(path)
	if err != nil {
		return &ValidationError{Code: ErrDirAccess, Field: "path", Detail: path, Cause: err}
	}
	if !info.IsDir() {
		return &ValidationError{Code: ErrNotDirectory, Field: "path", Detail: path}
	}
	return nil
}

func (e Entry) sshConnSpec() sshconfig.ConnSpec {
	return sshconfig.ConnSpec{
		Host:                e.Host,
		User:                e.User,
		Port:                e.Port,
		IdentityFile:        e.IdentityFile,
		ProxyJump:           e.ProxyJump,
		ServerAliveInterval: e.ServerAliveInterval,
		PortForwards:        sshconfig.SplitPortForwards(e.PortForwards),
		ExtraArgs:           e.ExtraSSHArgs,
	}
}

func (e Entry) SSHCommand() []string {
	args, err := sshconfig.BuildSSHArgs(e.sshConnSpec(), e.StartupCommand)
	if err != nil {
		// Fallback without forwards/extra args if unvalidated entry is called directly.
		fallback := append([]string{sshconfig.SSHBinary(), "-tt"}, e.SSHConnectionArgs()...)
		if e.StartupCommand != "" {
			fallback = append(fallback, e.StartupCommand)
		}
		return fallback
	}
	return args
}

func (e Entry) SSHConnectionArgs() []string {
	args, _ := sshconfig.BuildConnectionArgs(e.sshConnSpec(), false)
	return args
}

func (e Entry) SFTPMasterCommand(socket string) []string {
	args, _ := sshconfig.BuildSFTPMasterArgs(e.sshConnSpec(), socket)
	return args
}

// ExportBackup marshals entries into a formatted JSON backup payload.
func ExportBackup(entries []Entry) ([]byte, error) {
	if _, err := NewTree(entries); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ImportBackup parses and validates a JSON backup payload of connection entries.
func ImportBackup(data []byte) ([]Entry, error) {
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	t, err := NewTree(entries)
	if err != nil {
		return nil, err
	}
	return t.Entries(), nil
}

type DropPosition uint8

const (
	MoveBefore DropPosition = iota
	MoveAfter
	MoveInside
)

type Drop struct {
	Source   string
	Target   string
	Position DropPosition
}

type Tree struct {
	entries   []Entry
	byID      map[string]Entry
	indexByID map[string]int
}

func NewTree(entries []Entry) (*Tree, error) {
	cloned := slices.Clone(entries)
	byID := make(map[string]Entry, len(cloned))
	indexByID := make(map[string]int, len(cloned))
	for i, e := range cloned {
		if e.ID == "" || byID[e.ID].ID != "" || (e.Kind != Category && e.Kind != Host && e.Kind != Local) {
			return nil, &ValidationError{Code: ErrTreeInvalidEntry}
		}
		byID[e.ID] = e
		indexByID[e.ID] = i
	}
	for _, e := range cloned {
		child := e.Kind
		for parent, depth := e.Parent, 0; parent != ""; depth++ {
			group := byID[parent]
			if !group.CanContain(child) || depth >= len(cloned) {
				return nil, &ValidationError{Code: ErrTreeInvalidGroup}
			}
			parent, child = group.Parent, group.Kind
		}
	}
	return &Tree{
		entries:   cloned,
		byID:      byID,
		indexByID: indexByID,
	}, nil
}

func LoadTree(path string) (*Tree, error) {
	entries, err := LoadEntries(path)
	if err != nil {
		return nil, err
	}
	return NewTree(entries)
}

func LoadEntries(path string) ([]Entry, error) {
	var entries []Entry
	if err := loadJSON(path, &entries); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	t, err := NewTree(entries)
	if err != nil {
		return nil, err
	}
	return t.Entries(), nil
}

func SaveEntries(path string, entries []Entry) error {
	return SaveJSON(path, entries)
}

func (t *Tree) rebuildIndex() {
	if t.byID == nil {
		t.byID = make(map[string]Entry, len(t.entries))
	} else {
		clear(t.byID)
	}
	if t.indexByID == nil {
		t.indexByID = make(map[string]int, len(t.entries))
	} else {
		clear(t.indexByID)
	}
	for i, e := range t.entries {
		t.byID[e.ID] = e
		t.indexByID[e.ID] = i
	}
}

func (t *Tree) Entries() []Entry {
	if t == nil {
		return nil
	}
	return slices.Clone(t.entries)
}

func (t *Tree) ByID(id string) (Entry, bool) {
	if t == nil || id == "" {
		return Entry{}, false
	}
	e, ok := t.byID[id]
	return e, ok
}

func (t *Tree) Index(id string) int {
	if t == nil || id == "" {
		return -1
	}
	idx, ok := t.indexByID[id]
	if !ok {
		return -1
	}
	return idx
}

func (t *Tree) HasChildren(id string) bool {
	if t == nil || id == "" {
		return false
	}
	for _, e := range t.entries {
		if e.Parent == id {
			return true
		}
	}
	return false
}

func (t *Tree) Upsert(e Entry) error {
	if e.ID == "" || (e.Kind != Category && e.Kind != Host && e.Kind != Local) {
		return &ValidationError{Code: ErrTreeInvalidEntry}
	}
	if idx, ok := t.indexByID[e.ID]; ok {
		t.entries[idx] = e
	} else {
		t.entries = append(t.entries, e)
	}
	t.rebuildIndex()
	return nil
}

func (t *Tree) Remove(id string) []string {
	if t == nil || id == "" {
		return nil
	}
	if _, ok := t.byID[id]; !ok {
		return nil
	}
	children := make(map[string][]string)
	for _, e := range t.entries {
		children[e.Parent] = append(children[e.Parent], e.ID)
	}
	removed := make(map[string]bool)
	var removedList []string
	var visit func(string)
	visit = func(cur string) {
		if removed[cur] {
			return
		}
		removed[cur] = true
		removedList = append(removedList, cur)
		for _, child := range children[cur] {
			visit(child)
		}
	}
	visit(id)
	t.entries = slices.DeleteFunc(t.entries, func(e Entry) bool { return removed[e.ID] })
	t.rebuildIndex()
	return removedList
}

func (e Entry) CanContain(kind EntryKind) bool {
	return e.Kind == Category || (e.Kind == Local && kind == Local)
}

// Destination gives the insertion index before removing the source.
func (t *Tree) Destination(drop Drop) (index int, parent string, ok bool) {
	if t == nil || drop.Source == "" || drop.Source == drop.Target || t.Index(drop.Source) < 0 {
		return 0, "", false
	}
	index = len(t.entries)
	if drop.Target != "" {
		target := t.Index(drop.Target)
		if target < 0 {
			return 0, "", false
		}
		e := t.entries[target]
		switch drop.Position {
		case MoveBefore:
			index, parent = target, e.Parent
		case MoveAfter:
			index, parent = target+1, e.Parent
		case MoveInside:
			parent = e.ID
		}
	}
	if parent != "" && !t.byID[parent].CanContain(t.byID[drop.Source].Kind) {
		return 0, "", false
	}
	for ancestor := parent; ancestor != ""; {
		if ancestor == drop.Source {
			return 0, "", false
		}
		e, found := t.ByID(ancestor)
		if !found {
			return 0, "", false
		}
		ancestor = e.Parent
	}
	return index, parent, true
}

func (t *Tree) Move(drop Drop) (parent string, changed bool) {
	index, parent, ok := t.Destination(drop)
	if !ok {
		return "", false
	}
	source := t.Index(drop.Source)
	next := slices.Clone(t.entries)
	moved := next[source]
	moved.Parent = parent
	next = slices.Delete(next, source, source+1)
	if source < index {
		index--
	}
	next = slices.Insert(next, index, moved)
	if slices.Equal(next, t.entries) {
		return parent, false
	}
	t.entries = next
	t.rebuildIndex()
	return parent, true
}
