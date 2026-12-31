package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFilesDirectoryAndStreamingRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			t.Error("missing configured credentials")
		}
		switch {
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/start/":
			if r.Header.Get("Depth") != "1" {
				t.Error("directory listing did not request depth one")
			}
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(w, `<D:multistatus xmlns:D="DAV:">
			  <D:response><D:href>/dav/start/</D:href></D:response>
			  <D:response><D:href>/dav/start/a%20b</D:href><D:propstat><D:prop><D:getcontentlength>3</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>
			  <D:response><D:href>/dav/other</D:href></D:response>
			</D:multistatus>`)
		case r.Method == http.MethodPut && r.URL.Path == "/dav/start/a b":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "abc" || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("unexpected upload %q, err=%v", body, err)
			}
		case r.Method == http.MethodDelete && r.URL.Path == "/dav/start/a b":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	files, err := NewFiles(Config{URL: server.URL + "/dav", User: "user", Password: "pass"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	items, err := files.ReadDir(ctx, "start")
	if err != nil || len(items) != 1 || items[0].Name != "a b" || items[0].Size != 3 {
		t.Fatalf("listing=%+v, err=%v", items, err)
	}
	if err := files.Put(ctx, "start/a b", strings.NewReader("abc"), 3, false); err != nil {
		t.Fatal(err)
	}
	if err := files.Delete(ctx, "start/a b"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("delete error=%v", err)
	}
	if _, err := files.Open(ctx, "../outside"); err == nil {
		t.Fatal("accepted a path outside the configured root")
	}
}
