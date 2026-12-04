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
	if info, statErr := src.Stat(srcName); statErr == nil && info.Mode().IsRegular() {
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
	_, copyErr := io.Copy(out, reader)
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
	if onProgress != nil {
		total = calcTreeSize(ctx, src, srcName)
		onProgress(0, total)
	}
	var done int64
	return copyDirectoryProgress(ctx, src, dst, srcName, dstName, &done, total, onProgress)
}

func calcTreeSize(ctx context.Context, loc Location, name string) int64 {
	if ctx.Err() != nil {
		return 0
	}
	info, err := loc.Stat(name)
	if err != nil {
		return 0
	}
	if info.Mode().IsRegular() {
		return info.Size()
	}
	if !info.IsDir() {
		return 0
	}
	items, err := loc.readRaw(name)
	if err != nil {
		return 0
	}
	sub := Location{Client: loc.Client, Dir: loc.Resolve(name)}
	var sum int64
	for _, item := range items {
		if ValidFileName(item.Name()) {
			sum += calcTreeSize(ctx, sub, item.Name())
		}
	}
	return sum
}

func copyDirectoryProgress(ctx context.Context, src, dst Location, srcName, dstName string, done *int64, total int64, onProgress ProgressFunc) error {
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
	items, err := src.readRaw(srcName)
	if err != nil {
		return err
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
			err = copyDirectoryProgress(ctx, subSrc, subDst, child, child, done, total, onProgress)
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
