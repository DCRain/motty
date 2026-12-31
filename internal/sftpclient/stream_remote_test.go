package sftpclient

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type streamTestBackend struct {
	files map[string]string
	dirs  map[string]bool
	fail  string
	puts  map[string]int
}

func (backend *streamTestBackend) List(_ context.Context, parent string) ([]StorageEntry, error) {
	var entries []StorageEntry
	for name := range backend.dirs {
		if path.Dir(name) == path.Clean(parent) {
			entries = append(entries, StorageEntry{Base: path.Base(name), Folder: true})
		}
	}
	for name, body := range backend.files {
		if path.Dir(name) == path.Clean(parent) {
			entries = append(entries, StorageEntry{Base: path.Base(name), Bytes: int64(len(body))})
		}
	}
	return entries, nil
}

func (backend *streamTestBackend) Get(_ context.Context, name string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(backend.files[name])), nil
}

func (backend *streamTestBackend) Put(_ context.Context, name string, source io.ReadSeeker, _ int64, _ bool, notify func(int64)) error {
	backend.puts[name]++
	if name == backend.fail && backend.puts[name] == 1 {
		return errors.New("simulated write failure")
	}
	data, err := io.ReadAll(source)
	if err == nil {
		backend.files[name] = string(data)
		notify(int64(len(data)))
	}
	return err
}

func (backend *streamTestBackend) Mkdir(_ context.Context, name string) error {
	backend.dirs[name] = true
	return nil
}

func (backend *streamTestBackend) Delete(context.Context, string, bool) error { return ErrUnsupported }
func (backend *streamTestBackend) Move(context.Context, string, string, bool) error {
	return ErrUnsupported
}

func TestStreamFolderTransfersRetryOnlyFailedItems(t *testing.T) {
	backend := &streamTestBackend{
		files: make(map[string]string), dirs: make(map[string]bool),
		puts: make(map[string]int), fail: "tree/b.txt",
	}
	worker := NewWorkerContext(func(ctx context.Context) (Remote, error) {
		return OpenStorage(context.Background(), backend), nil
	}, nil)
	defer worker.Close()
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	upload, ok := worker.QueueUpload(source, "/tree", true, ExistingFail)
	if !ok {
		t.Fatal("upload was not queued")
	}
	failed := awaitStreamTransfer(t, worker, upload, TransferFailed)
	if failed.Files.Len() != 4 || !strings.Contains(failed.Error, "simulated write failure") {
		t.Fatalf("unexpected upload snapshot: %+v", failed)
	}
	if !worker.Retry(upload, ExistingResume) {
		t.Fatal("upload retry was not queued")
	}
	awaitStreamTransfer(t, worker, upload, TransferCompleted)
	if backend.puts["tree/a.txt"] != 1 || backend.puts["tree/b.txt"] != 2 || !backend.dirs["tree/empty"] {
		t.Fatalf("unexpected writes=%v, folders=%v", backend.puts, backend.dirs)
	}
	destination := filepath.Join(t.TempDir(), "download")
	download, ok := worker.QueueDownload("/tree", destination, true, ExistingFail)
	if !ok {
		t.Fatal("download was not queued")
	}
	awaitStreamTransfer(t, worker, download, TransferCompleted)
	if content, err := os.ReadFile(filepath.Join(destination, "b.txt")); err != nil || string(content) != "b.txt" {
		t.Fatalf("downloaded content %q, err=%v", content, err)
	}
	if info, err := os.Stat(filepath.Join(destination, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty folder missing: %v", err)
	}
}

func awaitStreamTransfer(t *testing.T, worker *Worker, id uint64, expected TransferState) TransferSnapshot {
	t.Helper()
	var last TransferSnapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, snapshot := range worker.Transfers(nil) {
			if snapshot.ID == id {
				last = snapshot
				if snapshot.State == expected {
					return snapshot
				}
				if snapshot.State == TransferFailed || snapshot.State == TransferCanceled {
					t.Fatalf("transfer %d reached %v: %s", id, snapshot.State, snapshot.Error)
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("transfer %d never reached %v: %+v", id, expected, last)
	return TransferSnapshot{}
}
