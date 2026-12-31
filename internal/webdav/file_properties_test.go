package webdav

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	dav "golang.org/x/net/webdav"
)

func TestStorageDAVPropertiesRoundTrip(t *testing.T) {
	handler := &dav.Handler{Prefix: "/dav", FileSystem: dav.Dir(t.TempDir()), LockSystem: dav.NewMemLS()}
	server := httptest.NewServer(handler)
	defer server.Close()
	files, err := NewFiles(Config{URL: server.URL + "/dav"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := files.Put(ctx, "file.txt", http.NoBody, 0, false); err != nil {
		t.Fatal(err)
	}
	rows, err := files.ReadDir(ctx, "")
	if err != nil || len(rows) != 1 || rows[0].ETag == "" {
		t.Fatalf("listing ETag missing: %+v, err=%v", rows, err)
	}
	properties, err := files.Properties(ctx, "file.txt")
	if err != nil || properties["getetag"] != rows[0].ETag || properties["getcontentlength"] != "0" {
		t.Fatalf("properties=%v, err=%v", properties, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := files.Properties(canceled, "file.txt"); err == nil {
		t.Fatal("canceled request succeeded")
	}
}

func TestStorageDAVPropertiesPermissionDenied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<D:multistatus xmlns:D="DAV:"><D:response><D:href>/file</D:href><D:status>HTTP/1.1 403 Forbidden</D:status></D:response></D:multistatus>`)
	}))
	defer server.Close()
	files, err := NewFiles(Config{URL: server.URL}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.Properties(context.Background(), "file"); err != ErrUnauthorized {
		t.Fatalf("error=%v, want permission denied", err)
	}
}
