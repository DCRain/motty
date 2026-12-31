package workbench

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"
	"motty/internal/i18n"
	"motty/internal/s3"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func TestStorageConnectionFormFollowsWorkbenchLanguage(t *testing.T) {
	for _, tc := range []struct {
		lang   i18n.Language
		bucket string
	}{
		{i18n.English, "Bucket"},
		{i18n.Chinese, "存储桶"},
		{i18n.TraditionalChinese, "儲存貯體"},
		{i18n.Russian, "Бакет"},
	} {
		t.Run(tc.lang.String(), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(tc.lang)
			state.openHostDialog()
			state.chooseHostConnection(connectionS3)
			canvas, _ := paintedTexts(state)
			hit, ok := hitByID(canvas, hitStorageBucket)
			if !ok || hit.Label != tc.bucket {
				t.Fatalf("bucket label=%q, want %q", hit.Label, tc.bucket)
			}
			m := state.messages.Storage
			if state.hostTypeDescription(hostTypeSpecFor(connectionS3)) != m.S3Description ||
				state.hostTypeDescription(hostTypeSpecFor(connectionWebDAV)) != m.WebDAVDescription {
				t.Fatal("connection chooser descriptions did not use the selected language")
			}
			if got := storageErrorText(m, errStorageBucket); got != m.InvalidBucket || got == "" {
				t.Fatalf("bucket validation text=%q", got)
			}
		})
	}
}

func TestStorageS3RenameReportsCopyAndDeleteFailures(t *testing.T) {
	for _, copyFails := range []bool{true, false} {
		t.Run(fmt.Sprintf("copy-fails-%t", copyFails), func(t *testing.T) {
			calls := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls <- r.Method
				if r.Method == http.MethodPut && copyFails {
					fmt.Fprint(w, "<Error><Code>CopyFailed</Code></Error>")
				} else if r.Method == http.MethodPut {
					fmt.Fprint(w, "<CopyObjectResult/>")
				} else {
					w.WriteHeader(http.StatusForbidden)
				}
			}))
			defer server.Close()
			files, err := s3.NewFiles(s3.Config{Endpoint: server.URL, Bucket: "bucket", AccessKey: "key", Secret: "secret", PathStyle: true}, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			err = (s3Storage{files: files}).Move(context.Background(), "before", "after", false)
			if err == nil || len(calls) == 0 || <-calls != http.MethodPut {
				t.Fatalf("unexpected rename outcome: %v", err)
			}
			if copyFails {
				if len(calls) != 0 {
					t.Fatal("rename deleted the source after the copy failed")
				}
			} else if len(calls) != 1 || <-calls != http.MethodDelete || !strings.Contains(err.Error(), "source \"before\" remains") {
				t.Fatalf("rename did not report the retained source: %v", err)
			}
		})
	}
}

func TestStorageHostFormPersistsSettingsAndSecret(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.chooseHostConnection(connectionS3)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitStorageBucket); !ok {
		t.Fatal("storage form did not show the bucket field")
	}
	state.editor.label.Insert("Object files")
	state.editor.address.Insert("https://storage.example.org")
	state.editor.user.Insert("test-access")
	state.editor.storageForm.bucket.Insert("my-bucket")
	state.editor.storageForm.region.Insert("auto")
	state.editor.storageForm.root.Insert("root/folder")
	state.editor.storageForm.external.Insert("https://public-storage.example.org")
	typeInto(state, hitDialogPassword, "test-secret")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("storage host not saved: %s", state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Protocol != protocolS3 || host.Storage.Bucket != "my-bucket" ||
		host.Storage.ExternalEndpoint != "https://public-storage.example.org" || !host.fileEndpoint() {
		t.Fatalf("unexpected saved host: %+v", host)
	}
	saved, _ := state.snapshotHosts(nil)
	reopened, _ := decodeHosts(saved, nil, 1)
	if len(reopened) == 0 || reopened[len(reopened)-1].Storage != host.Storage {
		t.Fatalf("settings did not survive reload: %+v", reopened)
	}
	name, _ := hostPasswordSecretName(host)
	if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "test-secret" {
		t.Fatalf("secret not in vault: found=%v err=%v", found, err)
	}
}

func TestStorageWebDAVConnectionAndDirectoryTransfer(t *testing.T) {
	handler := &webdav.Handler{
		Prefix: "/dav", FileSystem: webdav.Dir(t.TempDir()), LockSystem: webdav.NewMemLS(),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if user != "user" || password != "test-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	assertStorageFileRoundTrip(t, Host{Protocol: protocolWebDAV, Address: server.URL + "/dav", User: "user"}, "test-secret")
}

func TestStorageS3CompatibleConnectionAndDirectoryTransfer(t *testing.T) {
	endpoint := os.Getenv("MOTTY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MOTTY_TEST_S3_ENDPOINT to run against an isolated S3-compatible service")
	}
	assertStorageFileRoundTrip(t, Host{Protocol: protocolS3, Address: endpoint, User: os.Getenv("MOTTY_TEST_S3_ACCESS"),
		Storage: storageSettings{Bucket: os.Getenv("MOTTY_TEST_S3_BUCKET"), Region: "us-east-1"}}, os.Getenv("MOTTY_TEST_S3_SECRET"))
}

func assertStorageFileRoundTrip(t *testing.T, host Host, password string) {
	t.Helper()
	conn := dialStorage(host, password, nil, nil)
	defer conn.Cancel()
	deadline := time.Now().Add(8 * time.Second)
	for conn.Status().Phase == sshconn.PhaseConnecting && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if status := conn.Status(); status.Phase != sshconn.PhaseConnected {
		t.Fatalf("storage connection failed: %v %v", status.Phase, status.Err)
	}
	worker := sftpclient.NewWorkerContext(func(context.Context) (sftpclient.Remote, error) {
		return conn.OpenSFTP()
	}, nil)
	defer worker.Close()
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	const filename = "文件 + data.txt"
	if err := os.WriteFile(filepath.Join(source, filename), []byte("streamed"), 0o600); err != nil {
		t.Fatal(err)
	}
	upload, ok := worker.QueueUpload(source, "/motty-check", true, sftpclient.ExistingFail)
	if !ok {
		t.Fatal("could not queue folder upload")
	}
	waitStorageTransfer(t, worker, upload)
	remote, err := conn.OpenSFTP()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	renamer := remote.(interface{ Rename(string, string) error })
	if err := renamer.Rename("/motty-check/"+filename, "/motty-check/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "download")
	download, ok := worker.QueueDownload("/motty-check", destination, true, sftpclient.ExistingFail)
	if !ok {
		t.Fatal("could not queue folder download")
	}
	waitStorageTransfer(t, worker, download)
	if got, err := os.ReadFile(filepath.Join(destination, "renamed.txt")); err != nil || string(got) != "streamed" {
		t.Fatalf("downloaded data=%q err=%v", got, err)
	}
	if info, err := os.Stat(filepath.Join(destination, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory was not preserved: %v", err)
	}
	remover := remote.(interface{ Remove(string) error })
	if err := remover.Remove("/motty-check/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	items, err := remote.ReadDir("/motty-check")
	if err != nil || len(items) != 1 || items[0].Name() != "empty" {
		t.Fatalf("listing after removal=%v err=%v", items, err)
	}
}

func waitStorageTransfer(t *testing.T, worker *sftpclient.Worker, id uint64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, transfer := range worker.Transfers(nil) {
			if transfer.ID != id {
				continue
			}
			switch transfer.State {
			case sftpclient.TransferCompleted:
				return
			case sftpclient.TransferFailed, sftpclient.TransferCanceled:
				t.Fatalf("transfer %d failed: %s", id, transfer.Error)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("transfer %d did not finish", id)
}
