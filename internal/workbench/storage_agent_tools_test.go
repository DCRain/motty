package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
)

func TestStorageAgentMCPReadsAuthorizedWebDAV(t *testing.T) {
	root := t.TempDir()
	for name, contents := range map[string]string{"file.txt": "storage sample", "large.txt": strings.Repeat("a", storageTextMax+1), "binary": "\x01\x02"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dav := httptest.NewServer(&webdav.Handler{FileSystem: webdav.Dir(root), LockSystem: webdav.NewMemLS()})
	defer dav.Close()
	state := newTestState(t, testOptions(t))
	state.hosts = []Host{{CatalogID: "dav-test", Label: "Allowed DAV", Address: dav.URL,
		Protocol: protocolWebDAV, Storage: storageSettings{AgentRead: true}},
		{CatalogID: "hidden", Label: "Private DAV", Address: dav.URL, Protocol: protocolWebDAV}}
	post := storageTestMCP(t, state, gate.ModeAllowAll)
	call := func(name, args, expected string, fail bool) {
		t.Helper()
		result := post(name, args)
		if result.IsError != fail || !strings.Contains(result.Text, expected) {
			t.Fatalf("%s: error=%v result=%q", name, result.IsError, result.Text)
		}
	}
	call(storageDiscover, `{}`, "dav-test", false)
	call(storageList, `{"connection_id":"dav-test","limit":1}`, "next_offset", false)
	call(storageRead, `{"connection_id":"dav-test","path":"file.txt"}`, "storage sample", false)
	call(storageStat, `{"connection_id":"dav-test","path":"file.txt"}`, "getetag", false)
	call(storageRead, `{"connection_id":"dav-test","path":"large.txt"}`, "64 KiB", true)
	call(storageRead, `{"connection_id":"dav-test","path":"binary"}`, "UTF-8 text", true)
	call(storageRead, `{"connection_id":"dav-test","path":"../file.txt"}`, "invalid", true)
	call(storageRead, `{"connection_id":"hidden","path":"file.txt"}`, "not authorized", true)
	call(storageSign, `{"connection_id":"dav-test","path":"file.txt"}`, "not authorized", true)
	state.hosts[0].Storage.AgentRead = false
	call(storageRead, `{"connection_id":"dav-test","path":"file.txt"}`, "not authorized", true)
}

func storageTestMCP(t *testing.T, state *State, mode gate.Mode) func(string, string) gate.Result {
	t.Helper()
	hub := &AIHub{windows: []*hubWindow{{id: 1, state: state}}, mode: mode, calls: t.Context()}
	token := strings.Repeat("x", mcp.MinTokenLen)
	endpoint, err := mcp.New(mcp.Config{Token: token, Tools: hub.catalog(hub.mode), Dispatch: hub.dispatch})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Shutdown(context.Background()) })
	server := httptest.NewServer(endpoint.Handler())
	t.Cleanup(server.Close)
	post := desktopHTTPPost(t, state, server.URL+"/mcp", token)
	initialized := post("", "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"storage","version":"1"}}`)
	return func(name, args string) gate.Result {
		result := post(initialized.sid, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args))
		return gate.Result{Text: result.text, IsError: result.isError}
	}
}

func TestStorageAgentMCPAgainstMinIO(t *testing.T) {
	endpoint := os.Getenv("MOTTY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MOTTY_TEST_S3_ENDPOINT to test against an isolated S3-compatible service")
	}
	state := newTestState(t, testOptions(t))
	host := Host{ID: 1, CatalogID: "minio", Label: "MinIO", Address: endpoint, User: os.Getenv("MOTTY_TEST_S3_ACCESS"),
		Protocol: protocolS3, Storage: storageSettings{Bucket: os.Getenv("MOTTY_TEST_S3_BUCKET"), AgentRead: true, AgentSign: true}}
	state.hosts = []Host{host}
	secret := os.Getenv("MOTTY_TEST_S3_SECRET")
	name, _ := hostPasswordSecretName(host)
	if err := state.secrets.vault.Set(name, secret); err != nil {
		t.Fatal(err)
	}
	backend, err := storageBackend(host, secret)
	if err != nil {
		t.Fatal(err)
	}
	const contents = "MinIO storage sample"
	key := fmt.Sprintf("motty-agent-%d.txt", time.Now().UnixNano())
	if err := backend.Put(t.Context(), key, strings.NewReader(contents), int64(len(contents)), false, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Delete(context.Background(), key, false) })
	args := fmt.Sprintf(`{"connection_id":"minio","path":%q}`, key)
	post := storageTestMCP(t, state, gate.ModeAllowAll)
	if result := post(storageRead, args); result.IsError || !strings.Contains(result.Text, contents) {
		t.Fatalf("cannot read stored text, error=%v", result.IsError)
	}
	result := post(storageSign, args)
	var signed struct{ URL string }
	if result.IsError || json.Unmarshal([]byte(result.Text), &signed) != nil || signed.URL == "" {
		t.Fatal("MCP did not return the signed download")
	}
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(signed.URL)
	if err != nil {
		t.Fatal("signed download request failed")
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(payload) != contents {
		t.Fatalf("signed download failed, status=%d", response.StatusCode)
	}
}

func TestStorageAgentLocallyDeliversSignatureWithoutModelURL(t *testing.T) {
	options := testOptions(t)
	var clipboard string
	options.SetClipboardText = func(value string) error { clipboard = value; return nil }
	state := newTestState(t, options)
	host := Host{ID: 1, CatalogID: "s3-test", Label: "S3", Address: "https://storage.example",
		User: "sample-access", Protocol: protocolS3, Storage: storageSettings{Bucket: "bucket", AgentSign: true}}
	state.hosts = []Host{host}
	name, _ := hostPasswordSecretName(host)
	if err := state.secrets.vault.Set(name, "sample-secret"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan gate.Result, 1)
	go func() {
		done <- state.runStorageAgentTool(ctx, storageSign, []byte(`{"connection_id":"s3-test","path":"test.txt"}`), true,
			func(context.Context, gate.Request) (bool, string, error) { return true, "", nil })
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case result := <-done:
			if result.IsError || strings.Contains(result.Text, "X-Amz-") || strings.Contains(string(result.Structured), "X-Amz-") ||
				!strings.Contains(result.Text, "copied_to_user_clipboard") || !strings.Contains(clipboard, "X-Amz-Signature=") {
				t.Fatalf("signature delivery failed: error=%v", result.IsError)
			}
			return
		case <-tick.C:
			state.drainAI()
		case <-ctx.Done():
			t.Fatal("storage tool did not finish")
		}
	}
}
