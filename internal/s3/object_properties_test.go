package s3

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStoragePresignAgainstMinIO(t *testing.T) {
	endpoint := os.Getenv("MOTTY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires isolated MinIO with MINIO_DOMAIN=localhost")
	}
	internal, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{Endpoint: endpoint, Bucket: os.Getenv("MOTTY_TEST_S3_BUCKET"),
		AccessKey: os.Getenv("MOTTY_TEST_S3_ACCESS"), Secret: os.Getenv("MOTTY_TEST_S3_SECRET"), PathStyle: true}
	files, err := NewFiles(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	const key, data = "prefix/文件 + data.txt", "presigned download test"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := files.Put(ctx, key, strings.NewReader(data), int64(len(data)), fmt.Sprintf("%x", sha256.Sum256([]byte(data))), false); err != nil {
		t.Fatal(err)
	}
	headers, err := files.Properties(ctx, key)
	if err != nil || headers.Get("ETag") == "" {
		t.Fatalf("metadata failed: %v", err)
	}
	page, err := files.ListPage(ctx, "prefix/", "/", "")
	if err != nil || len(page.Objects) != 1 || page.Objects[0].ETag != headers.Get("ETag") {
		t.Fatalf("listing does not preserve object ETag: %+v, err=%v", page, err)
	}
	dialer := &net.Dialer{}
	get := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, internal.Host)
		},
	}}
	defer get.CloseIdleConnections()
	external := internal.Scheme + "://" + net.JoinHostPort("localhost", internal.Port())
	for _, pathStyle := range []bool{true, false} {
		t.Run(fmt.Sprintf("path-style-%t", pathStyle), func(t *testing.T) {
			config.PathStyle = pathStyle
			signer, err := NewFiles(config, nil)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			link, expiry, err := signer.PresignDownload(key, external, 15*time.Minute, now)
			if err != nil || expiry.Sub(now.Truncate(time.Second)) != 15*time.Minute {
				t.Fatalf("signing or expiry failed: %v", err)
			}
			response, err := get.Get(link)
			if err != nil {
				t.Fatal("presigned download request failed")
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK || string(body) != data {
				t.Fatalf("presigned download returned %d", response.StatusCode)
			}
			expired, _, err := signer.PresignDownload(key, external, time.Second, now.Add(-time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			response, err = get.Get(expired)
			if err != nil {
				t.Fatal("expired download request failed")
			}
			response.Body.Close()
			if response.StatusCode != http.StatusForbidden {
				t.Fatalf("expired download was not refused: %d", response.StatusCode)
			}
		})
	}
}
