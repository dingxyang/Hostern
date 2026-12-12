package sftpfs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"
)

// ProgressFunc reports cumulative bytes transferred and total bytes (0 if unknown).
type ProgressFunc func(done, total int64)

func CopyFile(ctx context.Context, src, dst Location, srcName, dstName string, overwrite bool) error {
	return CopyFileWithProgress(ctx, src, dst, srcName, dstName, overwrite, nil)
}

func CopyFileWithProgress(ctx context.Context, src, dst Location, srcName, dstName string, overwrite bool, onProgress ProgressFunc) (err error) {
	if !ValidFileName(srcName) {
		return &Error{Code: ErrInvalidFileName, Target: srcName}
	}
	if !ValidFileName(dstName) {
		return &Error{Code: ErrInvalidFileName, Target: dstName}
	}
	var total int64
	if info, statErr := src.Stat(srcName); statErr == nil {
		if !info.Mode().IsRegular() {
			return &Error{Code: ErrUnsupportedFileType, Target: src.Resolve(srcName)}
		}
		total = info.Size()
	}
	in, err := src.Open(srcName)
	if err != nil {
		return err
	}
	defer in.Close()

	target := dstName
	// Stage before overwriting or publishing through a hard link.
	stage := overwrite || dst.Client == nil
	if !stage {
		_, stage = dst.Client.HasExtension("hardlink@openssh.com")
	}
	if stage {
		target = ".hostern-transfer-" + rand.Text()
	}
	out, err := dst.Create(target)
	if err != nil {
		return err
	}
	defer func() {
		if stage || err != nil {
			err = errors.Join(err, dst.Remove(target, false))
		}
	}()
	reader := &cancelFileRead{ctx: ctx, reader: in, total: total, onProgress: onProgress}
	if onProgress != nil {
		onProgress(0, total)
	}
	var copyErr error
	if remote, ok := out.(*sftp.File); ok && total > 32<<10 {
		_, copyErr = remote.ReadFromWithConcurrency(reader, 0)
	} else if remote, ok := in.(*sftp.File); ok {
		_, copyErr = remote.WriteTo(&progressWriter{ctx: ctx, out: out, total: total, report: onProgress})
	} else {
		_, copyErr = io.Copy(out, reader)
	}
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !stage {
		return nil
	}
	from, to := dst.Resolve(target), dst.Resolve(dstName)
	if overwrite {
		info, err := dst.Stat(dstName)
		if err == nil {
			if !info.Mode().IsRegular() {
				return &os.PathError{Op: "overwrite", Path: to, Err: os.ErrExist}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if dst.Client != nil {
			if _, ok := dst.Client.HasExtension("posix-rename@openssh.com"); ok {
				err = dst.Client.PosixRename(from, to)
			} else {
				err = dst.Client.Rename(from, to)
			}
		} else {
			err = os.Rename(from, to)
		}
		if err == nil {
			stage = false
		}
		return err
	}
	if dst.Client != nil {
		err = dst.Client.Link(from, to)
		if err != nil {
			if _, statErr := dst.Stat(dstName); statErr == nil {
				return &os.PathError{Op: "link", Path: to, Err: os.ErrExist}
			}
		}
		return err
	}
	return os.Link(from, to)
}

func CopyDirectory(ctx context.Context, src, dst Location, srcName, dstName string) error {
	return CopyDirectoryWithProgress(ctx, src, dst, srcName, dstName, nil)
}

func CopyDirectoryWithProgress(ctx context.Context, src, dst Location, srcName, dstName string, onProgress ProgressFunc) error {
	var total int64
	var listings map[string][]os.FileInfo
	if onProgress != nil {
		listings = make(map[string][]os.FileInfo)
		var err error
		total, err = scanDirectory(ctx, src, srcName, listings)
		if err != nil {
			return err
		}
		onProgress(0, total)
	}
	var done int64
	return copyDirectoryProgress(ctx, src, dst, srcName, dstName, &done, total, onProgress, listings)
}

// Capture each directory listing once, before creating destination entries.
func scanDirectory(ctx context.Context, loc Location, name string, listings map[string][]os.FileInfo) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	info, err := loc.Stat(name)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, &Error{Code: ErrNotDirectory, Target: loc.Resolve(name), Err: os.ErrInvalid}
	}
	items, err := loc.readRaw(name)
	if err != nil {
		return 0, err
	}
	sub := Location{Client: loc.Client, Dir: loc.Resolve(name)}
	listings[sub.Dir] = items
	var total int64
	for _, item := range items {
		if !ValidFileName(item.Name()) {
			return 0, &Error{Code: ErrInvalidFileName, Target: item.Name()}
		}
		switch {
		case item.IsDir():
			n, err := scanDirectory(ctx, sub, item.Name(), listings)
			if err != nil {
				return 0, err
			}
			total += n
		case item.Mode().IsRegular():
			total += item.Size()
		default:
			return 0, &Error{Code: ErrUnsupportedFileType, Target: sub.Resolve(item.Name())}
		}
	}
	return total, nil
}

func copyDirectoryProgress(ctx context.Context, src, dst Location, srcName, dstName string, done *int64, total int64, onProgress ProgressFunc, listings map[string][]os.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := src.Stat(srcName)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &Error{Code: ErrNotDirectory, Target: src.Resolve(srcName), Err: os.ErrInvalid}
	}
	items := listings[src.Resolve(srcName)]
	if listings == nil {
		items, err = src.readRaw(srcName)
		if err != nil {
			return err
		}
	}
	if err := dst.Mkdir(dstName); err != nil {
		return err
	}
	subSrc := Location{Client: src.Client, Dir: src.Resolve(srcName)}
	subDst := Location{Client: dst.Client, Dir: dst.Resolve(dstName)}
	for _, item := range items {
		child := item.Name()
		if !ValidFileName(child) {
			return &Error{Code: ErrInvalidFileName, Target: child}
		}
		switch {
		case item.IsDir():
			err = copyDirectoryProgress(ctx, subSrc, subDst, child, child, done, total, onProgress, listings)
		case item.Mode().IsRegular():
			base := *done
			var fileProgress ProgressFunc
			if onProgress != nil {
				fileProgress = func(d, _ int64) {
					*done = base + d
					onProgress(*done, total)
				}
			}
			err = CopyFileWithProgress(ctx, subSrc, subDst, child, child, false, fileProgress)
			if err == nil && onProgress == nil {
				*done += item.Size()
			}
		default:
			err = &Error{Code: ErrUnsupportedFileType, Target: subSrc.Resolve(child)}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func UniqueName(ctx context.Context, target Location, name string, isDir bool) (string, error) {
	ext := ""
	if !isDir {
		ext = path.Ext(name)
		if ext == name {
			ext = ""
		}
	}
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		_, err := target.Stat(candidate)
		if os.IsNotExist(err) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
}

type cancelFileRead struct {
	ctx        context.Context
	reader     io.Reader
	done       int64
	total      int64
	onProgress ProgressFunc
}

func (r *cancelFileRead) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if n > 0 && r.onProgress != nil {
		r.done += int64(n)
		r.onProgress(r.done, r.total)
	}
	return n, err
}

type progressWriter struct {
	ctx         context.Context
	out         io.Writer
	total, done int64
	report      ProgressFunc
}

func (w *progressWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.out.Write(b)
	w.done += int64(n)
	if n > 0 && w.report != nil {
		w.report(w.done, w.total)
	}
	return n, err
}
