package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"motty/internal/cloudsync"
	"motty/internal/i18n"
	"motty/internal/s3"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/webdav"
	"motty/internal/workbench/icons"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

type storageSettings struct {
	AgentRead         bool   `json:"agent_read,omitempty"`
	AgentSign         bool   `json:"agent_sign,omitempty"`
	ExternalEndpoint  string `json:"external_endpoint,omitempty"`
	Bucket            string `json:"bucket,omitempty"`
	Region            string `json:"region,omitempty"`
	Root              string `json:"root,omitempty"`
	VirtualHosted     bool   `json:"virtual_hosted,omitempty"`
	AllowInsecureHTTP bool   `json:"allow_insecure_http,omitempty"`
}

var storageS3Type = hostTypeSpec{
	kind: connectionS3, group: hostTypeGroupFilesWeb, tone: hostTypeToneWeb,
	icon: icons.FolderOpen,
	port: "HTTPS", aliases: "s3 bucket minio r2 object storage",
}

var storageWebDAVType = hostTypeSpec{
	kind: connectionWebDAV, group: hostTypeGroupFilesWeb, tone: hostTypeToneWeb,
	icon: icons.FolderOpen,
	port: "HTTPS", aliases: "webdav dav files",
}

func (state *State) hostTypeDescription(spec hostTypeSpec) string {
	switch spec.kind {
	case connectionS3:
		return state.messages.Storage.S3Description
	case connectionWebDAV:
		return state.messages.Storage.WebDAVDescription
	default:
		return spec.desc(state.messages.HostTypes)
	}
}

var (
	errStorageEndpoint = errors.New("storage: invalid endpoint URL")
	errStorageRoot     = errors.New("storage: invalid starting path")
	errStorageBucket   = errors.New("storage: invalid bucket")
	errStorageKeys     = errors.New("storage: missing access keys")
)

func storageErrorText(m i18n.StorageMessages, err error) string {
	switch {
	case errors.Is(err, errStorageEndpoint):
		return m.InvalidEndpoint
	case errors.Is(err, errStorageRoot):
		return m.InvalidRoot
	case errors.Is(err, errStorageBucket):
		return m.InvalidBucket
	case errors.Is(err, errStorageKeys):
		return m.MissingKeys
	case errors.Is(err, cloudsync.ErrInsecure):
		return m.HTTPSRequired
	case errors.Is(err, cloudsync.ErrUnauthorized):
		return m.AccessDenied
	default:
		return fmt.Sprintf("%s: %v", m.ConnectionFailed, err)
	}
}

func storageFileAction(id gfx.ID) bool {
	switch id {
	case hitSFTPChmod, hitSFTPChown, hitSFTPNewLink, hitSFTPExecute, hitSFTPCutFiles,
		hitSFTPCompress, hitSFTPExtract, hitSFTPCompressedSend, hitSFTPCompressedDownload,
		hitSFTPCompressedFile, hitSFTPCompressedFolder:
		return false
	default:
		return true
	}
}

func (protocol hostProtocol) storage() bool {
	return protocol == protocolS3 || protocol == protocolWebDAV
}

func (protocol hostProtocol) storageName() string {
	if protocol == protocolS3 {
		return "s3"
	}
	return "webdav"
}

func (host *Host) restoreStorage(transport savedTransport) bool {
	host.Protocol = protocolWebDAV
	if transport.Protocol == "s3" {
		host.Protocol = protocolS3
	}
	if transport.Storage != nil {
		host.Storage = *transport.Storage
	}
	return validStorageURL(host.Address) && validStorageRoot(host.Storage.Root)
}

func validStorageURL(value string) bool {
	address, err := url.Parse(strings.TrimSpace(value))
	return err == nil && address.Hostname() != "" && address.User == nil && address.RawQuery == "" &&
		address.Fragment == "" && (address.Scheme == "https" || address.Scheme == "http")
}

func validStorageRoot(root string) bool {
	for _, name := range strings.Split(strings.Trim(root, "/"), "/") {
		if name == "." || name == ".." || strings.ContainsAny(name, "\\\x00\r\n") {
			return false
		}
	}
	return !strings.Contains(strings.Trim(root, "/"), "//")
}

type storageEditor struct {
	agentRead, agentSign                               bool
	external                                           text.Editor
	externalField                                      dialogField
	bucket, region, root                               text.Editor
	bucketField, regionField, rootField, passwordField dialogField
	virtualHosted, insecure                            bool
}

func (editor *storageEditor) load(settings storageSettings) {
	*editor = storageEditor{virtualHosted: settings.VirtualHosted, insecure: settings.AllowInsecureHTTP}
	editor.agentRead, editor.agentSign = settings.AgentRead, settings.AgentSign
	editor.bucket.Insert(settings.Bucket)
	editor.region.Insert(settings.Region)
	editor.root.Insert(settings.Root)
	editor.external.Insert(settings.ExternalEndpoint)
}

func (editor *storageEditor) settings() storageSettings {
	return storageSettings{
		AgentRead: editor.agentRead, AgentSign: editor.agentSign,
		ExternalEndpoint: strings.TrimSpace(editor.external.String()),
		Bucket:           strings.TrimSpace(editor.bucket.String()), Region: strings.TrimSpace(editor.region.String()),
		Root:          strings.Trim(strings.TrimSpace(editor.root.String()), "/"),
		VirtualHosted: editor.virtualHosted, AllowInsecureHTTP: editor.insecure,
	}
}

func (editor *hostEditor) validateStorage() error {
	host := editor.host(0)
	password := editor.password.String()
	if password == "" && editor.passwordSaved {
		password = "saved"
	}
	_, err := storageBackend(host, password)
	return err
}

var (
	hitStorageBucket = tree.ID(hostProtocolUiHits, "storage-bucket")
	hitStorageRegion = tree.ID(hostProtocolUiHits, "storage-region")
	hitStorageRoot   = tree.ID(hostProtocolUiHits, "storage-root")
)

func (state *State) declareStorageEndpoint(height float32) {
	editor := &state.editor
	form := &editor.form
	storage := &editor.storageForm
	slots := &form.body.endpointSlots
	m := state.messages.Storage
	slots.address = ui.Slot().Height(height)
	state.declareHostTextField(slots.address, &form.fieldAddress, hitDialogAddress, &editor.address, m.Endpoint, "https://", false, height)
	userLabel, passwordLabel, rootLabel := state.messages.FieldUser, state.messages.FieldPassword, m.StartDirectory
	if editor.protocol == protocolS3 {
		userLabel, passwordLabel, rootLabel = m.AccessKey, m.SecretKey, m.StartPrefix
	}
	ui.Row().Height(height).Gap(8).Children(func() {
		slots.second = ui.Slot().Grow(1)
		state.declareHostTextField(slots.second, &form.fieldUser, hitDialogUser, &editor.user, userLabel, "", false, height)
		slots.password = ui.Slot().Grow(1)
		state.declareHostTextField(slots.password, &storage.passwordField, hitDialogPassword, &editor.password, passwordLabel, "", true, height)
	})
	if editor.protocol == protocolS3 {
		ui.Row().Height(height).Gap(8).Children(func() {
			state.declareHostTextField(ui.Slot().Grow(1), &storage.bucketField, hitStorageBucket, &storage.bucket, m.Bucket, "", false, height)
			state.declareHostTextField(ui.Slot().Grow(1), &storage.regionField, hitStorageRegion, &storage.region, m.Region, "us-east-1", false, height)
		})
		state.declareHostTextField(ui.Slot().Height(height), &storage.externalField, hitStorageExternal, &storage.external, state.storagePropertyText().external, "https://", false, height)
	}
	state.declareHostTextField(ui.Slot().Height(height), &storage.rootField, hitStorageRoot, &storage.root, rootLabel, "", false, height)
	ui.Row().Height(height).Gap(12).Children(func() {
		if editor.protocol == protocolS3 {
			ui.Checkbox(&storage.virtualHosted, m.VirtualHosted).Grow(1)
		}
		ui.Checkbox(&storage.insecure, m.Insecure).Grow(1)
	})
	state.declareStorageAgentGrants(height)
}

func storageBackend(host Host, secret string) (sftpclient.StorageBackend, error) {
	if !validStorageURL(host.Address) {
		return nil, errStorageEndpoint
	}
	if !validStorageRoot(host.Storage.Root) {
		return nil, errStorageRoot
	}
	prefix := strings.Trim(host.Storage.Root, "/")
	if prefix != "" {
		prefix += "/"
	}
	if host.Protocol == protocolS3 {
		if address := host.Storage.ExternalEndpoint; address != "" {
			if !validStorageURL(address) {
				return nil, errStorageEndpoint
			}
			endpoint, _ := url.Parse(address)
			if err := cloudsync.CheckAddress(endpoint, host.Storage.AllowInsecureHTTP); err != nil {
				return nil, err
			}
		}
		if strings.TrimSpace(host.Storage.Bucket) == "" || strings.ContainsAny(host.Storage.Bucket, "/\\ \x00\r\n") {
			return nil, errStorageBucket
		}
		if host.User == "" || secret == "" {
			return nil, errStorageKeys
		}
		files, err := s3.NewFiles(s3.Config{
			Endpoint: host.Address, Bucket: host.Storage.Bucket, Region: host.Storage.Region,
			AccessKey: host.User, Secret: secret, PathStyle: !host.Storage.VirtualHosted,
			AllowInsecureHTTP: host.Storage.AllowInsecureHTTP,
		}, nil)
		if err != nil {
			return nil, err
		}
		return s3Storage{files: files, prefix: prefix, externalEndpoint: host.Storage.ExternalEndpoint}, nil
	}
	files, err := webdav.NewFiles(webdav.Config{URL: host.Address, User: host.User, Password: secret,
		AllowInsecureHTTP: host.Storage.AllowInsecureHTTP}, nil)
	if err != nil {
		return nil, err
	}
	return davStorage{files: files, prefix: prefix}, nil
}

type storageConn struct {
	streamConn
	context context.Context
	backend sftpclient.StorageBackend
}

func (state *State) newStorageConn(host Host, notify func()) *storageConn {
	var secret string
	var err error
	if name, ok := hostPasswordSecretName(host); ok && state.secrets.vault != nil && state.secrets.vault.Len() > 0 {
		secret, _, err = state.secrets.vault.Get(name)
	}
	return dialStorage(host, secret, err, notify)
}

func dialStorage(host Host, secret string, credentialErr error, notify func()) *storageConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &storageConn{context: ctx, streamConn: streamConn{cancel: cancel, notify: notify,
		status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting,
			Endpoint: sshconn.Endpoint{Host: host.Address, User: host.User}}}}
	go func() {
		backend, err := storageBackend(host, secret)
		if credentialErr != nil {
			err = credentialErr
		}
		if err == nil {
			check, stop := context.WithTimeout(ctx, 15*time.Second)
			_, err = backend.List(check, "")
			stop()
		}
		conn.mu.Lock()
		if ctx.Err() == nil {
			conn.status.Version++
			if err == nil {
				conn.backend = backend
				conn.status.Phase, conn.status.Method = sshconn.PhaseConnected, host.Protocol.storageName()
			} else {
				conn.status.Phase, conn.status.Err = sshconn.PhaseFailed, err
			}
		}
		conn.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	return conn
}

func (conn *storageConn) OpenSFTP() (sftpclient.Remote, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.backend == nil || conn.context.Err() != nil {
		return nil, errNoServer
	}
	return sftpclient.OpenStorage(conn.context, conn.backend), nil
}

func (state *State) startStorageHostTest() {
	test := &state.hostTest
	draft := state.editor.host(0)
	test.conn = dialStorage(draft, state.editor.password.String(), nil, state.options.Invalidate)
	test.outcome = hostTestRunning
	test.message = state.messages.HostTestRunning
	test.deadline = state.now() + hostTestLimit
}
