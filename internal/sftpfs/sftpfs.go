package sftpfs

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/pkg/sftp"
)

type ErrorCode string

const (
	ErrInvalidFileName     ErrorCode = "invalid_file_name"
	ErrUnsupportedFileType ErrorCode = "unsupported_file_type"
	ErrNotDirectory        ErrorCode = "not_directory"
	ErrSSHSessionExited    ErrorCode = "ssh_session_exited"
	ErrSFTPDisconnected    ErrorCode = "sftp_disconnected"
)

type Error struct {
	Code   ErrorCode
	Target string
	Err    error
}

func (e *Error) Error() string {
	switch e.Code {
	case ErrInvalidFileName:
		return fmt.Sprintf("invalid file name %q", e.Target)
	case ErrUnsupportedFileType:
		return fmt.Sprintf("unsupported file type: %s", e.Target)
	case ErrNotDirectory:
		return fmt.Sprintf("%s is not a directory", e.Target)
	case ErrSSHSessionExited:
		return "SSH session exited"
	case ErrSFTPDisconnected:
		return "SFTP connection closed"
	default:
		if e.Err != nil {
			return e.Err.Error()
		}
		return string(e.Code)
	}
}

func (e *Error) Unwrap() error {
	return e.Err
}

type Location struct {
	Client *sftp.Client
	Dir    string
}

func ValidFileName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, '/') &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func (l Location) Resolve(name string) string {
	if l.Client != nil {
		if path.IsAbs(name) {
			return path.Clean(name)
		}
		return path.Join(l.Dir, name)
	}
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(l.Dir, name)
}

func (l Location) ReadDir(dir string) (string, []os.FileInfo, error) {
	dir = l.Resolve(dir)
	var items []os.FileInfo
	var err error
	if l.Client != nil {
		dir, err = l.Client.RealPath(dir)
		if err == nil {
			items, err = l.Client.ReadDir(dir)
			items = slices.DeleteFunc(items, func(item os.FileInfo) bool {
				return !ValidFileName(item.Name())
			})
		}
	} else {
		dir, err = filepath.EvalSymlinks(dir)
		if err == nil {
			var entries []os.DirEntry
			entries, err = os.ReadDir(dir)
			for _, entry := range entries {
				if info, infoErr := entry.Info(); infoErr == nil {
					items = append(items, info)
				}
			}
		}
	}
	slices.SortFunc(items, func(a, b os.FileInfo) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return dir, items, err
}

func (l Location) readRaw(name string) ([]os.FileInfo, error) {
	target := l.Resolve(name)
	if l.Client != nil {
		return l.Client.ReadDir(target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	items := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		items = append(items, info)
	}
	return items, nil
}

func (l Location) Mkdir(name string) error {
	target := l.Resolve(name)
	if l.Client != nil {
		return l.Client.Mkdir(target)
	}
	return os.Mkdir(target, 0o755)
}

func (l Location) Rename(oldName, newName string) error {
	from, to := l.Resolve(oldName), l.Resolve(newName)
	stat := os.Lstat
	if l.Client != nil {
		stat = l.Client.Lstat
	}
	if _, err := stat(to); !os.IsNotExist(err) {
		if err == nil {
			return &os.PathError{Op: "rename", Path: to, Err: os.ErrExist}
		}
		return err
	}
	if l.Client != nil {
		return l.Client.Rename(from, to)
	}
	return os.Rename(from, to)
}

func (l Location) Remove(name string, directory bool) error {
	target := l.Resolve(name)
	if l.Client != nil {
		if directory {
			return l.Client.RemoveDirectory(target)
		}
		return l.Client.Remove(target)
	}
	return os.Remove(target)
}

func (l Location) Chmod(name string, mode os.FileMode) error {
	target := l.Resolve(name)
	if l.Client != nil {
		return l.Client.Chmod(target, mode)
	}
	return os.Chmod(target, mode)
}

type SortField uint8

const (
	SortName SortField = iota
	SortSize
	SortModTime
)

func SortEntries(items []os.FileInfo, field SortField, desc bool) {
	if len(items) < 2 {
		return
	}
	folded := make(map[string]string, len(items))
	for _, item := range items {
		name := item.Name()
		folded[name] = strings.ToLower(name)
	}
	slices.SortFunc(items, func(a, b os.FileInfo) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		var cmp int
		switch field {
		case SortSize:
			if a.Size() < b.Size() {
				cmp = -1
			} else if a.Size() > b.Size() {
				cmp = 1
			}
		case SortModTime:
			if a.ModTime().Before(b.ModTime()) {
				cmp = -1
			} else if a.ModTime().After(b.ModTime()) {
				cmp = 1
			}
		}
		if cmp == 0 {
			cmp = strings.Compare(folded[a.Name()], folded[b.Name()])
			if cmp == 0 {
				cmp = strings.Compare(a.Name(), b.Name())
			}
		}
		if desc {
			return -cmp
		}
		return cmp
	})
}

type FilterOptions struct {
	Query      string
	ShowHidden bool
}

func FilterEntries(items []os.FileInfo, opts FilterOptions) []os.FileInfo {
	q := strings.ToLower(strings.TrimSpace(opts.Query))
	if q == "" && opts.ShowHidden {
		return slices.Clone(items)
	}
	out := make([]os.FileInfo, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if !opts.ShowHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(name), q) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (l Location) Stat(name string) (os.FileInfo, error) {
	if l.Client != nil {
		return l.Client.Lstat(l.Resolve(name))
	}
	return os.Lstat(l.Resolve(name))
}

func (l Location) Open(name string) (io.ReadCloser, error) {
	target := l.Resolve(name)
	if l.Client != nil {
		return l.Client.Open(target)
	}
	return os.Open(target)
}

func (l Location) Create(name string) (io.WriteCloser, error) {
	target := l.Resolve(name)
	const flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if l.Client != nil {
		return l.Client.OpenFile(target, flags)
	}
	return os.OpenFile(target, flags, 0o644)
}

func (l Location) RemoveTree(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := l.Stat(name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		items, err := l.readRaw(name)
		if err != nil {
			return err
		}
		for _, item := range items {
			if !ValidFileName(item.Name()) {
				return &Error{Code: ErrInvalidFileName, Target: item.Name()}
			}
			child := filepath.Join(name, item.Name())
			if l.Client != nil {
				child = path.Join(name, item.Name())
			}
			if err := l.RemoveTree(ctx, child); err != nil {
				return err
			}
		}
	}
	return l.Remove(name, info.IsDir())
}
