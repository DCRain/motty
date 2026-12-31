package workbench

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

func storageETag(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

var (
	hitStorageExternal       = tree.ID(hostProtocolUiHits, "storage-external-endpoint")
	hitStorageCopyProperties = tree.ID(filePropertiesHits, "copy-storage-properties")
	hitStorageShare          = tree.ID(filePropertiesHits, "share-storage-file")
)

type storagePropertyLabels struct {
	external, metadata, loading, unavailable, copyMetadata, share string
	expires, copied, failed, minutes                              string
}

func (state *State) storagePropertyText() storagePropertyLabels {
	switch state.language {
	case i18n.Chinese:
		return storagePropertyLabels{"外网 S3 API 地址", "元数据", "正在加载…", "未提供", "复制元数据", "生成并复制下载链接", "有效期", "已复制，到期时间：%s", "操作失败", "%d 分钟"}
	case i18n.TraditionalChinese:
		return storagePropertyLabels{"外網 S3 API 位址", "中繼資料", "正在載入…", "未提供", "複製中繼資料", "產生並複製下載連結", "有效期限", "已複製，到期時間：%s", "操作失敗", "%d 分鐘"}
	case i18n.Russian:
		return storagePropertyLabels{"Внешний адрес API S3", "Метаданные", "Загрузка…", "Нет данных", "Копировать метаданные", "Создать и скопировать ссылку", "Срок действия", "Скопировано. Ссылка действует до %s", "Ошибка", "%d мин"}
	default:
		return storagePropertyLabels{"External S3 API endpoint", "Metadata", "Loading…", "Not provided", "Copy metadata", "Generate and copy download link", "Validity", "Copied. Expires at %s", "Operation failed", "%d minutes"}
	}
}

type storagePropertyResult struct {
	values map[string]string
	err    error
}

type storagePropertyPanel struct {
	cancel   context.CancelFunc
	pending  <-chan storagePropertyResult
	result   storagePropertyResult
	sign     func(time.Duration, time.Time) (string, time.Time, error)
	validity int
	status   string
}

func (properties *sftpFileProperties) loadStorage(conn Connection, invalidate func()) {
	storage, ok := conn.(*storageConn)
	if !ok || properties.selection.items != 0 || !properties.entry.Mode.IsRegular() {
		return
	}
	storage.mu.Lock()
	backend := storage.backend
	storage.mu.Unlock()
	key := strings.TrimPrefix(path.Join(properties.folder, properties.entry.Name), "/")
	var read func(context.Context) (map[string]string, error)
	panel := &storagePropertyPanel{validity: 15}
	switch files := backend.(type) {
	case s3Storage:
		read = func(ctx context.Context) (map[string]string, error) {
			headers, err := files.files.Properties(ctx, files.prefix+key)
			if err != nil {
				return nil, err
			}
			return storageObjectHeaders(headers), nil
		}
		panel.sign = func(validity time.Duration, now time.Time) (string, time.Time, error) {
			return files.files.PresignDownload(files.prefix+key, files.externalEndpoint, validity, now)
		}
	case davStorage:
		read = func(ctx context.Context) (map[string]string, error) {
			return files.files.Properties(ctx, files.key(key))
		}
	default:
		return
	}
	ctx, cancel := context.WithTimeout(storage.context, 15*time.Second)
	results := make(chan storagePropertyResult, 1)
	panel.cancel, panel.pending = cancel, results
	properties.storage = panel
	go func() {
		defer cancel()
		values, err := read(ctx)
		results <- storagePropertyResult{values: values, err: err}
		if invalidate != nil {
			invalidate()
		}
	}()
}

func storageObjectHeaders(headers http.Header) map[string]string {
	result := make(map[string]string)
	for key, values := range headers {
		switch strings.ToLower(key) {
		case "etag", "content-type", "content-length", "content-disposition", "content-encoding", "cache-control", "last-modified", "expires", "x-amz-storage-class", "x-amz-version-id":
			result[key] = strings.Join(values, ", ")
		default:
			if strings.HasPrefix(strings.ToLower(key), "x-amz-meta-") {
				result[key] = strings.Join(values, ", ")
			}
		}
	}
	return result
}

func (panel *storagePropertyPanel) collect() {
	if panel.pending != nil {
		select {
		case panel.result = <-panel.pending:
			panel.pending = nil
		default:
		}
	}
}

func (properties *sftpFileProperties) storageRows(m storagePropertyLabels) []sftpPropertyRow {
	panel := properties.storage
	panel.collect()
	tag := properties.entry.ETag
	keys := make([]string, 0, len(panel.result.values))
	for key, value := range panel.result.values {
		if strings.EqualFold(key, "etag") || strings.EqualFold(key, "getetag") {
			tag = value
		} else {
			keys = append(keys, key)
		}
	}
	if tag == "" {
		tag = m.unavailable
	}
	rows := []sftpPropertyRow{{label: "ETag", value: tag}}
	switch {
	case panel.pending != nil:
		return append(rows, sftpPropertyRow{label: m.metadata, value: m.loading})
	case panel.result.err != nil:
		return append(rows, sftpPropertyRow{label: m.metadata, value: m.failed + ": " + panel.result.err.Error()})
	}
	slices.Sort(keys)
	for _, key := range keys {
		rows = append(rows, sftpPropertyRow{label: key, value: panel.result.values[key]})
	}
	return rows
}

func (state *State) storagePropertyControls(panel *storagePropertyPanel) {
	m := state.storagePropertyText()
	if panel.sign != nil {
		ui.Select(&panel.validity, []int{5, 15, 60, 1440}, func(value int) string {
			return fmt.Sprintf(m.minutes, value)
		}).Label(m.expires).FillWidth()
	}
	if panel.status != "" {
		ui.Text(panel.status).FillWidth().Ellipsis()
	}
}

func (state *State) storagePropertyActions(panel *storagePropertyPanel) []components.ButtonAction {
	m := state.storagePropertyText()
	actions := []components.ButtonAction{{ID: hitStorageCopyProperties, Label: m.copyMetadata, Variant: components.ButtonSecondary}}
	if panel.sign != nil {
		actions = append(actions, components.ButtonAction{ID: hitStorageShare, Label: m.share, Variant: components.ButtonPrimary})
	}
	return actions
}

func (state *State) clickStorageProperties(properties *sftpFileProperties, id gfx.ID) bool {
	panel := properties.storage
	if panel == nil {
		return false
	}
	m := state.storagePropertyText()
	switch id {
	case hitStorageCopyProperties:
		var text strings.Builder
		for _, row := range properties.storageRows(m) {
			fmt.Fprintf(&text, "%s: %s\n", row.label, row.value)
		}
		if err := state.copySFTPText(text.String()); err != nil {
			panel.status = m.failed
		}
		return true
	case hitStorageShare:
		if panel.sign != nil {
			link, expiry, err := panel.sign(time.Duration(panel.validity)*time.Minute, time.Now())
			if err != nil || state.copySFTPText(link) != nil {
				panel.status = m.failed
			} else {
				panel.status = fmt.Sprintf(m.copied, expiry.Local().Format("2006-01-02 15:04:05 MST"))
			}
		}
		return true
	default:
		return false
	}
}
