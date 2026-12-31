package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
)

// StorageEntry is metadata for an item directly inside a storage directory.
type StorageEntry struct {
	ETag     string
	Base     string
	Bytes    int64
	Modified time.Time
	Folder   bool
}

func (entry StorageEntry) Name() string       { return entry.Base }
func (entry StorageEntry) Size() int64        { return entry.Bytes }
func (entry StorageEntry) ModTime() time.Time { return entry.Modified }
func (entry StorageEntry) IsDir() bool        { return entry.Folder }
func (entry StorageEntry) Sys() any           { return nil }
func (entry StorageEntry) Mode() os.FileMode {
	if entry.Folder {
		return os.ModeDir | 0o755
	}
	return 0o644
}

// StorageBackend implements operations on slash-separated paths relative to
// the connection root. The empty path denotes the root.
type StorageBackend interface {
	List(context.Context, string) ([]StorageEntry, error)
	Get(context.Context, string) (io.ReadCloser, error)
	Put(context.Context, string, io.ReadSeeker, int64, bool, func(int64)) error
	Mkdir(context.Context, string) error
	Delete(context.Context, string, bool) error
	Move(context.Context, string, string, bool) error
}

type storageRemote struct {
	backend StorageBackend
	ctx     context.Context
	cancel  context.CancelFunc
}

func OpenStorage(parent context.Context, backend StorageBackend) StreamRemote {
	ctx, cancel := context.WithCancel(parent)
	return &storageRemote{backend: backend, ctx: ctx, cancel: cancel}
}

func (remote *storageRemote) Getwd() (string, error) { return "/", remote.ctx.Err() }
func (remote *storageRemote) Close() error {
	remote.cancel()
	return nil
}

func storagePath(name string) (string, error) {
	if strings.ContainsAny(name, "\\\x00") {
		return "", ErrPathTraversal
	}
	return strings.TrimPrefix(path.Clean("/"+name), "/"), nil
}

func (remote *storageRemote) ReadDir(name string) ([]os.FileInfo, error) {
	key, err := storagePath(name)
	if err != nil {
		return nil, err
	}
	entries, err := remote.backend.List(remote.ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]os.FileInfo, 0, len(entries))
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !safeRemoteName(entry.Base) {
			return nil, fmt.Errorf("%w: %q", ErrPathTraversal, entry.Base)
		}
		if names[entry.Base] {
			return nil, fmt.Errorf("storage: file and directory share the name %q", entry.Base)
		}
		names[entry.Base] = true
		out = append(out, entry)
	}
	return out, nil
}

func (remote *storageRemote) Lstat(name string) (os.FileInfo, error) {
	key, err := storagePath(name)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return StorageEntry{Base: "/", Folder: true}, nil
	}
	entries, err := remote.ReadDir(path.Dir(key))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Name() == path.Base(key) {
			return entry, nil
		}
	}
	return nil, os.ErrNotExist
}

func (remote *storageRemote) Open(name string) (io.ReadCloser, error) {
	return remote.OpenStream(remote.ctx, name)
}

func (remote *storageRemote) OpenStream(ctx context.Context, name string) (io.ReadCloser, error) {
	key, err := storagePath(name)
	if err != nil || key == "" {
		return nil, errors.New("storage: a file path is required")
	}
	return remote.backend.Get(ctx, key)
}

func (remote *storageRemote) PutStream(ctx context.Context, name string, source io.ReadSeeker, bytes int64, replace bool, progress func(int64)) error {
	key, err := storagePath(name)
	if err != nil || key == "" {
		return errors.New("storage: a file path is required")
	}
	return remote.backend.Put(ctx, key, source, bytes, replace, progress)
}

func (remote *storageRemote) Mkdir(name string) error {
	return remote.EnsureDirectory(remote.ctx, name)
}

func (remote *storageRemote) EnsureDirectory(ctx context.Context, name string) error {
	key, err := storagePath(name)
	if err != nil || key == "" {
		return err
	}
	return remote.backend.Mkdir(ctx, key)
}

func (remote *storageRemote) CreateFile(name string) error {
	return remote.PutStream(remote.ctx, name, strings.NewReader(""), 0, false, nil)
}

func (remote *storageRemote) Remove(name string) error          { return remote.remove(name, false) }
func (remote *storageRemote) RemoveDirectory(name string) error { return remote.remove(name, true) }
func (remote *storageRemote) remove(name string, directory bool) error {
	key, err := storagePath(name)
	if err != nil || key == "" {
		return errors.New("storage: cannot remove the connection root")
	}
	info, err := remote.Lstat(name)
	if err != nil {
		return err
	}
	if info.IsDir() != directory {
		return errors.New("storage: the selected item changed type")
	}
	if directory {
		entries, err := remote.ReadDir(name)
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return errors.New("storage: the directory is not empty")
		}
	}
	return remote.backend.Delete(remote.ctx, key, directory)
}

func (remote *storageRemote) Rename(source, destination string) error {
	from, err := storagePath(source)
	if err != nil || from == "" {
		return errors.New("storage: cannot move the connection root")
	}
	to, err := storagePath(destination)
	if err != nil || to == "" || from == to || strings.HasPrefix(to, from+"/") || strings.HasPrefix(from, to+"/") {
		return errors.New("storage: invalid or overlapping destination")
	}
	if _, err := remote.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return &ConflictError{Path: destination}
	}
	info, err := remote.Lstat(source)
	if err != nil {
		return err
	}
	return remote.backend.Move(remote.ctx, from, to, info.IsDir())
}
