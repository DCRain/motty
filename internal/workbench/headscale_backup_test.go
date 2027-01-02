package workbench

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/backup"
	"motty/internal/headscaleroute"
)

func TestHeadscaleEncryptedBackupRestoresConfigurationAndKey(t *testing.T) {
	previous := desktopHeadscale
	t.Cleanup(func() { desktopHeadscale = previous })
	original := &headscaleService{path: filepath.Join(t.TempDir(), "profiles.json")}
	desktopHeadscale = original
	profile := headscaleroute.Profile{
		ID: "network", Label: "Private network", Control: "https://headscale.example.test", Hostname: "motty", AutoStart: true,
	}
	if err := original.restorePreferences(backup.HeadscalePreferences{Networks: []headscaleroute.Profile{profile}, ProbeSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	source := newTestState(t, freshOptions(t))
	const savedKey = "test-headscale-backup-credential"
	name := headscaleKeyName(profile)
	if err := source.secrets.vault.Set(name, savedKey); err != nil {
		t.Fatal(err)
	}
	document, err := source.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	const password = "headscale backup test password"
	sealed, err := backup.Seal(document, password)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(savedKey)) || bytes.Contains(sealed, []byte(profile.Control)) {
		t.Fatal("unencrypted Headscale data in the backup file")
	}
	restored, err := backup.Open(sealed, password)
	if err != nil {
		t.Fatal(err)
	}

	destination := &headscaleService{path: filepath.Join(t.TempDir(), "profiles.json")}
	desktopHeadscale = destination
	target := newTestState(t, freshOptions(t))
	if _, err := target.applyBackup(restored); err != nil {
		t.Fatal(err)
	}
	if profiles := destination.list(); !slices.Equal(profiles, []headscaleroute.Profile{profile}) {
		t.Fatalf("unexpected restored profiles: %+v", profiles)
	}
	if got, found, err := target.secrets.vault.Get(name); err != nil || !found || got != savedKey {
		t.Fatalf("restored key found=%v err=%v", found, err)
	}
	reopened := &headscaleService{path: destination.path}
	if err := reopened.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if reopened.probeInterval() != 15 || !slices.Equal(reopened.list(), []headscaleroute.Profile{profile}) {
		t.Fatal("restored settings did not survive reopening")
	}

	// Older backups omit the section. They must not clear existing settings.
	if _, err := target.applyBackup(backup.Document{Format: configFormat}); err != nil {
		t.Fatal(err)
	}
	if destination.probeInterval() != 15 || !slices.Equal(destination.list(), []headscaleroute.Profile{profile}) {
		t.Fatal("an older backup altered Headscale settings")
	}
}

func TestHeadscaleBackupSettingsLoadsLegacyConfiguration(t *testing.T) {
	dir := t.TempDir()
	service := &headscaleService{path: filepath.Join(dir, "profiles.json")}
	profiles := []headscaleroute.Profile{{ID: "legacy", Label: "Legacy", Control: "https://headscale.example.test", Hostname: "motty"}}
	data, err := json.Marshal(profiles)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(service.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probe-interval.json"), []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := service.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if service.probeInterval() != 0 || !slices.Equal(service.list(), profiles) {
		t.Fatal("legacy networks or disabled interval were lost")
	}
	if err := service.setProbeInterval(30); err != nil {
		t.Fatal(err)
	}
	if err := service.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if service.probeInterval() != 30 || !slices.Equal(service.list(), profiles) {
		t.Fatal("saving the interval discarded legacy networks")
	}
}
