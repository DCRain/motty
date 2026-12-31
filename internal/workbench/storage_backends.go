package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"motty/internal/cloudsync"
	"motty/internal/s3"
	"motty/internal/sftpclient"
	"motty/internal/webdav"
)

type s3Storage struct {
	externalEndpoint string
	files            *s3.Files
	prefix           string
}

func (backend s3Storage) directory(name string) string {
	if name == "" {
		return backend.prefix
	}
	return backend.prefix + name + "/"
}

func (backend s3Storage) pages(ctx context.Context, prefix, delimiter string, visit func(s3.FilePage) error) error {
	seen := make(map[string]bool)
	token := ""
	for range 1000 {
		page, err := backend.files.ListPage(ctx, prefix, delimiter, token)
		if err != nil {
			return err
		}
		if err := visit(page); err != nil {
			return err
		}
		if !page.Truncated {
			return nil
		}
		if seen[page.NextToken] {
			return errors.New("s3: listing repeated a continuation token")
		}
		token = page.NextToken
		seen[token] = true
	}
	return errors.New("s3: listing exceeds the page limit")
}

func (backend s3Storage) List(ctx context.Context, name string) ([]sftpclient.StorageEntry, error) {
	prefix := backend.directory(name)
	var entries []sftpclient.StorageEntry
	seen := make(map[string]bool)
	err := backend.pages(ctx, prefix, "/", func(page s3.FilePage) error {
		for _, group := range page.Prefixes {
			if !strings.HasPrefix(group.Prefix, prefix) || !strings.HasSuffix(group.Prefix, "/") {
				return errors.New("s3: service returned an invalid directory prefix")
			}
			child := strings.TrimSuffix(strings.TrimPrefix(group.Prefix, prefix), "/")
			if child == "" || strings.Contains(child, "/") {
				return errors.New("s3: service returned a nested or empty directory name")
			}
			if !seen[group.Prefix] {
				entries = append(entries, sftpclient.StorageEntry{Base: child, Folder: true})
				seen[group.Prefix] = true
			}
		}
		for _, object := range page.Objects {
			if object.Key == prefix || seen[object.Key] {
				continue
			}
			child, ok := strings.CutPrefix(object.Key, prefix)
			if !ok || strings.Contains(child, "/") {
				return errors.New("s3: service returned an object outside the requested directory")
			}
			seen[object.Key] = true
			entries = append(entries, sftpclient.StorageEntry{Base: child, Bytes: object.Size, Modified: object.LastModified, ETag: object.ETag})
		}
		return nil
	})
	return entries, err
}

func (backend s3Storage) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	response, err := backend.files.Open(ctx, backend.prefix+name)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (backend s3Storage) Put(ctx context.Context, name string, source io.ReadSeeker, size int64, replace bool, progress func(int64)) error {
	hash := sha256.New()
	read, err := io.Copy(hash, &storageReader{ctx: ctx, reader: source})
	if err != nil {
		return err
	}
	if read != size {
		return errors.New("s3: local file size changed during upload")
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return err
	}
	err = backend.files.Put(ctx, backend.prefix+name, &storageReader{ctx: ctx, reader: source, progress: progress}, size, hex.EncodeToString(hash.Sum(nil)), replace)
	return storageWriteError(err, name)
}

func (backend s3Storage) Mkdir(ctx context.Context, name string) error {
	hash := sha256.Sum256(nil)
	return backend.files.Put(ctx, backend.directory(name), nil, 0, hex.EncodeToString(hash[:]), false)
}

func (backend s3Storage) Delete(ctx context.Context, name string, directory bool) error {
	if directory {
		return backend.files.Delete(ctx, backend.directory(name))
	}
	return backend.files.Delete(ctx, backend.prefix+name)
}

func (backend s3Storage) Move(ctx context.Context, source, destination string, directory bool) error {
	from, to := backend.prefix+source, backend.prefix+destination
	if !directory {
		if err := backend.files.Copy(ctx, from, to); err != nil {
			return err
		}
		if err := backend.files.Delete(ctx, from); err != nil {
			return fmt.Errorf("s3: copied to %q but source %q remains: %w", destination, source, err)
		}
		return nil
	}
	from, to = from+"/", to+"/"
	var keys []string
	seen := make(map[string]bool)
	if err := backend.pages(ctx, from, "", func(page s3.FilePage) error {
		for _, object := range page.Objects {
			if !strings.HasPrefix(object.Key, from) {
				return errors.New("s3: service returned an object outside the source prefix")
			}
			if !seen[object.Key] {
				keys = append(keys, object.Key)
				seen[object.Key] = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(keys) == 0 {
		return os.ErrNotExist
	}
	for index, key := range keys {
		if err := backend.files.Copy(ctx, key, to+strings.TrimPrefix(key, from)); err != nil {
			return fmt.Errorf("s3: copied %d of %d objects, source directory retained: %w", index, len(keys), err)
		}
	}
	for index, key := range keys {
		if err := backend.files.Delete(ctx, key); err != nil {
			return fmt.Errorf("s3: all objects copied, removed %d of %d source objects: %w", index, len(keys), err)
		}
	}
	return nil
}

type davStorage struct {
	files  *webdav.Files
	prefix string
}

func (backend davStorage) key(name string) string {
	if name == "" {
		return strings.TrimSuffix(backend.prefix, "/")
	}
	return backend.prefix + name
}

func (backend davStorage) List(ctx context.Context, name string) ([]sftpclient.StorageEntry, error) {
	items, err := backend.files.ReadDir(ctx, backend.key(name))
	if errors.Is(err, webdav.ErrNotFound) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	entries := make([]sftpclient.StorageEntry, 0, len(items))
	for _, item := range items {
		entries = append(entries, sftpclient.StorageEntry{Base: item.Name, Bytes: item.Size, Modified: item.Modified, Folder: item.Dir, ETag: item.ETag})
	}
	return entries, nil
}

func (backend davStorage) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	response, err := backend.files.Open(ctx, backend.key(name))
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (backend davStorage) Put(ctx context.Context, name string, source io.ReadSeeker, size int64, replace bool, progress func(int64)) error {
	err := backend.files.Put(ctx, backend.key(name), &storageReader{ctx: ctx, reader: source, progress: progress}, size, replace)
	return storageWriteError(err, name)
}

func storageWriteError(err error, name string) error {
	if errors.Is(err, cloudsync.ErrChanged) {
		return fmt.Errorf("%w: %s", sftpclient.ErrDestinationExists, name)
	}
	return err
}

func (backend davStorage) Mkdir(ctx context.Context, name string) error {
	return backend.files.Mkdir(ctx, backend.key(name)+"/")
}

func (backend davStorage) Delete(ctx context.Context, name string, directory bool) error {
	key := backend.key(name)
	if directory {
		key += "/"
	}
	return backend.files.Delete(ctx, key)
}

func (backend davStorage) Move(ctx context.Context, source, destination string, directory bool) error {
	from, to := backend.key(source), backend.key(destination)
	if directory {
		from, to = from+"/", to+"/"
	}
	return backend.files.Move(ctx, from, to, false)
}

type storageReader struct {
	ctx      context.Context
	reader   io.Reader
	progress func(int64)
	read     int64
}

func (reader *storageReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := reader.reader.Read(buffer)
	reader.read += int64(n)
	if reader.progress != nil && n > 0 {
		reader.progress(reader.read)
	}
	return n, err
}
