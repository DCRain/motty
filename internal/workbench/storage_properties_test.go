package workbench

import (
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestStorageETagColumnDoesNotOptInAutomatically(t *testing.T) {
	prefs := defaultSFTPColumnPreferences().withDetails()
	if prefs.enabled(sftpColumnETag) {
		t.Fatal("ETag column enabled by default")
	}
	prefs.setEnabled(sftpColumnETag, true)
	if !restoreSFTPColumnPreferences(prefs.String()).enabled(sftpColumnETag) {
		t.Fatal("ETag selection did not survive persistence")
	}
	before := sftpclient.Entry{Name: "file", ETag: `"old"`}
	after := sftpclient.Entry{Name: "file", ETag: `"new"`}
	if sameSFTPEntry(before, after) || (&sftpRow{entry: after}).columnText(sftpColumnETag) != after.ETag {
		t.Fatal("ETag update is not reflected in list rendering")
	}
}

func TestStoragePropertiesCopyPresignedLink(t *testing.T) {
	const link = "https://storage.example/bucket/file?X-Amz-Signature=example"
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		t.Run(lang.String(), func(t *testing.T) {
			options := testOptions(t)
			var clipboard string
			options.SetClipboardText = func(value string) error { clipboard = value; return nil }
			state := newTestState(t, options)
			state.setLanguage(lang)
			properties := sftpFileProperties{
				entry: sftpclient.Entry{ETag: `"etag"`},
				storage: &storagePropertyPanel{validity: 15, sign: func(validity time.Duration, now time.Time) (string, time.Time, error) {
					if validity != 15*time.Minute {
						t.Fatalf("validity=%v", validity)
					}
					return link, now.Add(validity), nil
				}},
			}
			if !state.clickStorageProperties(&properties, hitStorageShare) || clipboard != link || properties.storage.status == "" {
				t.Fatal("share action did not copy the complete link and show its expiry")
			}
			if !state.clickStorageProperties(&properties, hitStorageCopyProperties) || clipboard != "ETag: \"etag\"\n" {
				t.Fatalf("copy metadata did not preserve the original ETag: %q", clipboard)
			}
		})
	}
}
