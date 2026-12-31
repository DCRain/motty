package s3

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFilesListAndStreamWithinOneBucket(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("missing request signature")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			if r.URL.Path != "/bucket/" || r.URL.Query().Get("prefix") != "prefix/" {
				t.Errorf("unexpected listing URL: %s", r.URL)
			}
			if r.URL.Query().Get("continuation-token") == "" {
				fmt.Fprint(w, "<ListBucketResult><EncodingType>url</EncodingType><Contents><Key>prefix%2Fa%2B+b</Key><Size>3</Size></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>next+=</NextContinuationToken></ListBucketResult>")
				return
			}
			if r.URL.Query().Get("continuation-token") != "next+=" {
				t.Errorf("unexpected continuation token: %s", r.URL)
			}
			fmt.Fprint(w, "<ListBucketResult><CommonPrefixes><Prefix>prefix/folder/</Prefix></CommonPrefixes></ListBucketResult>")
		case r.Method == http.MethodPut && r.URL.Path == "/bucket/prefix/a+b":
			content, err := io.ReadAll(r.Body)
			if err != nil || string(content) != "new" || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("upload body=%q, err=%v", content, err)
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	files, err := NewFiles(Config{Endpoint: server.URL, Bucket: "bucket", AccessKey: "key", Secret: "secret", PathStyle: true}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := files.ListPage(ctx, "prefix/", "/", "")
	if err != nil || len(page.Objects) != 1 || page.Objects[0].Key != "prefix/a+ b" || !page.Truncated {
		t.Fatalf("first page=%+v, err=%v", page, err)
	}
	page, err = files.ListPage(ctx, "prefix/", "/", page.NextToken)
	if err != nil || len(page.Prefixes) != 1 || page.Prefixes[0].Prefix != "prefix/folder/" || page.Truncated {
		t.Fatalf("second page=%+v, err=%v", page, err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("new")))
	if err := files.Put(ctx, "prefix/a+b", strings.NewReader("new"), 3, hash, false); err != nil {
		t.Fatal(err)
	}
}
