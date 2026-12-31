package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

type statRemoteFiles interface {
	Remote
	Lstat(string) (os.FileInfo, error)
}

// StreamRemote transfers complete files on services without seekable write handles.
type StreamRemote interface {
	statRemoteFiles
	OpenStream(context.Context, string) (io.ReadCloser, error)
	PutStream(context.Context, string, io.ReadSeeker, int64, bool, func(int64)) error
	EnsureDirectory(context.Context, string) error
}

type streamItem struct {
	local, remote, relative string
	size                    int64
	dir                     bool
}

func (worker *Worker) streamTransfer(ctx context.Context, remote StreamRemote, next request, generation uint64, result *Result) {
	if storage, ok := remote.(*storageRemote); ok {
		scoped, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(storage.ctx, cancel)
		defer stop()
		defer cancel()
		copy := *storage
		copy.ctx = scoped
		ctx, remote = scoped, &copy
	}
	if next.policy == ExistingKeepBoth {
		dir, base := path.Split(next.remote)
		for number := 1; number <= 1000; number++ {
			if ctx.Err() != nil {
				result.Err = ErrCanceled
				return
			}
			candidate := dir + NumberedCopyName(base, number)
			_, exists, err := remoteLstat(remote, candidate)
			if err != nil {
				result.Err = err
				return
			}
			if exists || !worker.reserveUploadCopy(next.id, candidate) {
				continue
			}
			next.remote, next.policy, result.Path = candidate, ExistingFail, candidate
			break
		}
		if next.policy == ExistingKeepBoth {
			result.Err = errors.New("storage: no free numbered destination")
			return
		}
	}
	items, err := worker.streamPlan(remote, next, generation)
	if err != nil {
		result.Err = err
		return
	}
	worker.mu.Lock()
	record := worker.transferLocked(next.id)
	var completed map[string]bool
	if record != nil {
		if record.streamed == nil {
			record.streamed = make(map[string]bool)
		}
		completed = record.streamed
	}
	worker.mu.Unlock()
	if completed == nil {
		result.Err = ErrCanceled
		return
	}
	var paths []string
	var total int64
	var totalFiles int
	for _, item := range items {
		if !completed[item.relative] {
			paths = append(paths, item.relative)
			total += item.size
			if !item.dir {
				totalFiles++
			}
		}
	}
	worker.setTotals(next.id, totalFiles, total)
	details := worker.beginTransferFiles(next.id, paths)
	var first error
	row := 0
	for _, item := range items {
		if completed[item.relative] {
			continue
		}
		if !worker.holdWhilePaused(generation, next.id) {
			result.Err = ErrCanceled
			return
		}
		details.start(row)
		written, skipped, err := worker.streamItem(ctx, remote, next, item, generation, result)
		if skipped {
			details.skip(row)
			result.Skipped.Files++
			result.Skipped.Bytes += item.size
		} else {
			err = worker.finishTransferFile(generation, next.id, details, row, err)
		}
		if err != nil {
			if first == nil || (!errors.Is(first, ErrDestinationExists) && errors.Is(err, ErrDestinationExists)) {
				first = err
			}
			if errors.Is(err, ErrCanceled) {
				result.Err = err
				return
			}
			if item.dir {
				// Children of an unavailable directory must not be moved.
				result.Err = err
				return
			}
		} else {
			completed[item.relative] = true
			if !item.dir {
				result.Files++
			}
			result.Bytes += written
		}
		row++
		worker.setProgress(next.id, result.Files, result.Bytes, 0)
	}
	result.Err = first
}

func (worker *Worker) streamPlan(remote StreamRemote, next request, generation uint64) ([]streamItem, error) {
	proceed := func() bool { return worker.holdWhilePaused(generation, next.id) }
	if next.operation == OperationUpload {
		if next.contentOpen != nil {
			return []streamItem{{remote: next.remote, relative: ".", size: next.contentInfo.Size()}}, nil
		}
		root, plan, err := planLocalChecked(next.local, next.recursive, proceed)
		if err != nil {
			return nil, err
		}
		items := make([]streamItem, 0, len(plan)+1)
		if root.IsDir() {
			items = append(items, streamItem{local: next.local, remote: next.remote, relative: ".", dir: true})
		}
		for _, entry := range plan {
			if entry.link != "" {
				return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, entry.local)
			}
			relative, err := worker.remoteRelative(entry.relative)
			if err != nil {
				return nil, err
			}
			destination, err := joinRemoteWithin(next.remote, relative)
			if err != nil {
				return nil, err
			}
			item := streamItem{local: entry.local, remote: destination, relative: entry.relative, dir: entry.directory}
			if !item.dir {
				item.size = entry.info.Size()
			}
			items = append(items, item)
		}
		return items, nil
	}
	plan, _, err := scanRemoteTree(remote, next.remote, next.recursive, 1, proceed)
	if err != nil {
		return nil, err
	}
	items := make([]streamItem, 0, len(plan))
	seen := make(map[string]bool, len(plan))
	for _, entry := range plan {
		if entry.link != "" || entry.followedLink {
			return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, entry.remote)
		}
		destination := next.local
		if entry.relative != "." {
			destination, err = joinLocalWithin(next.local, worker.localRelative(entry.relative))
			if err != nil {
				return nil, err
			}
		}
		localKey := destination
		if runtime.GOOS == "windows" {
			localKey = strings.ToLower(localKey)
		}
		if seen[localKey] {
			return nil, fmt.Errorf("multiple remote entries map to %q", destination)
		}
		seen[localKey] = true
		items = append(items, streamItem{local: destination, remote: entry.remote, relative: entry.relative, dir: entry.directory, size: entry.size})
	}
	return items, nil
}

func (worker *Worker) streamItem(ctx context.Context, remote StreamRemote, next request, item streamItem, generation uint64, result *Result) (int64, bool, error) {
	replace := next.policy == ExistingReplace
	if next.operation == OperationUpload {
		info, exists, err := remoteLstat(remote, item.remote)
		if err != nil {
			return 0, false, err
		}
		if exists {
			if item.dir && info.IsDir() && (item.relative != "." || next.policy != ExistingFail) {
				return 0, false, nil
			}
			if item.dir != info.IsDir() || next.policy == ExistingFail || next.policy == ExistingResume {
				return 0, false, &ConflictError{Path: item.remote}
			}
			if next.policy == ExistingSkip {
				return 0, true, nil
			}
		}
		if item.dir {
			return 0, false, remote.EnsureDirectory(ctx, item.remote)
		}
		if next.contentParents && next.contentOpen != nil {
			if err := createDirectories(remote, path.Dir(item.remote)); err != nil {
				return 0, false, err
			}
		}
		source, err := openStreamSource(next, item)
		if err != nil {
			return 0, false, err
		}
		defer source.Close()
		filesBefore, bytesBefore := result.Files, result.Bytes
		if err := remote.PutStream(ctx, item.remote, source, item.size, replace && exists, func(bytes int64) {
			if worker.holdWhilePaused(generation, next.id) {
				worker.setProgress(next.id, filesBefore, bytesBefore+bytes, 0)
			}
		}); err != nil {
			return 0, false, err
		}
		return item.size, false, nil
	}
	return worker.downloadStreamItem(ctx, remote, next, item, generation, result)
}

func openStreamSource(next request, item streamItem) (interface {
	io.ReadSeeker
	io.Closer
}, error) {
	if next.contentOpen == nil {
		return os.Open(item.local)
	}
	source, err := next.contentOpen()
	if err != nil {
		return nil, err
	}
	if seekable, ok := source.(interface {
		io.ReadSeeker
		io.Closer
	}); ok {
		return seekable, nil
	}
	source.Close()
	return nil, errors.New("stream upload requires a seekable local source")
}

func (worker *Worker) downloadStreamItem(ctx context.Context, remote StreamRemote, next request, item streamItem, generation uint64, result *Result) (int64, bool, error) {
	parent := filepath.Dir(item.local)
	if err := safeStreamParent(parent); err != nil {
		return 0, false, err
	}
	current, exists, err := localLstat(item.local)
	if err != nil {
		return 0, false, err
	}
	if exists && (current.Mode()&os.ModeSymlink != 0 || !current.Mode().IsRegular() && !current.IsDir()) {
		return 0, false, fmt.Errorf("%w: %s", ErrSymbolicLink, item.local)
	}
	if item.dir {
		if exists && (!current.IsDir() || item.relative == "." && next.policy == ExistingFail) {
			return 0, false, &ConflictError{Path: item.local}
		}
		if exists {
			return 0, false, nil
		}
		return 0, false, os.Mkdir(item.local, 0o755)
	}
	target := next.downloadTarget
	if target != nil {
		if err := target.check(item.local, current); err != nil {
			return 0, false, err
		}
	} else {
		if exists && current.IsDir() {
			return 0, false, &ConflictError{Path: item.local}
		}
		if exists && next.policy == ExistingSkip {
			return 0, true, nil
		}
		if exists && next.policy != ExistingReplace {
			return 0, false, &ConflictError{Path: item.local}
		}
		target, err = CaptureDownloadTarget(item.local, current)
		if err != nil {
			return 0, false, err
		}
	}
	temp, err := os.CreateTemp(parent, ".motty-download-*")
	if err != nil {
		return 0, false, err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	source, err := remote.OpenStream(ctx, item.remote)
	if err != nil {
		return 0, false, err
	}
	defer source.Close()
	written, err := worker.copy(temp, source, generation, next.id, result.Files, result.Bytes, 0)
	if err != nil {
		return written, false, err
	}
	if err := temp.Sync(); err != nil {
		return written, false, err
	}
	if err := temp.Close(); err != nil {
		return written, false, err
	}
	if ctx.Err() != nil {
		return written, false, ErrCanceled
	}
	if err := safeStreamParent(parent); err != nil {
		return written, false, err
	}
	return written, false, target.commit(temp.Name(), item.local)
}

func safeStreamParent(parent string) error {
	absolute, err := filepath.Abs(parent)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return err
	}
	if !sameLocalStreamPath(absolute, resolved) {
		return fmt.Errorf("%w: %s", ErrPathTraversal, parent)
	}
	return nil
}

func sameLocalStreamPath(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}
