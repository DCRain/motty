package workbench

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"motty/internal/backup"
	"motty/internal/headscaleroute"
)

func (h *headscaleService) settingsPath() string {
	return filepath.Join(filepath.Dir(h.path), "settings.json")
}

// loadSettings falls back to the two files used before portable backups.
func (h *headscaleService) loadSettings() error {
	h.probeSeconds = 60
	data, err := os.ReadFile(h.settingsPath())
	if err == nil {
		var settings backup.HeadscalePreferences
		if err := json.Unmarshal(data, &settings); err != nil {
			return err
		}
		if !validHeadscalePreferences(settings) {
			return errors.New("invalid Headscale settings")
		}
		h.profiles, h.probeSeconds = settings.Networks, settings.ProbeSeconds
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err = os.ReadFile(h.path)
	if err == nil {
		if err := json.Unmarshal(data, &h.profiles); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err = os.ReadFile(filepath.Join(filepath.Dir(h.path), "probe-interval.json"))
	var seconds *int
	if err == nil && json.Unmarshal(data, &seconds) == nil && seconds != nil && slices.Contains(headscaleProbeIntervals, *seconds) {
		h.probeSeconds = *seconds
	}
	return nil
}

func validHeadscalePreferences(settings backup.HeadscalePreferences) bool {
	if !slices.Contains(headscaleProbeIntervals, settings.ProbeSeconds) {
		return false
	}
	ids := make(map[string]bool, len(settings.Networks))
	for _, p := range settings.Networks {
		if p.ID == "" || ids[p.ID] || !validHeadscaleProfile(p) {
			return false
		}
		ids[p.ID] = true
	}
	return true
}

// saveSettings replaces profiles and the interval together. The caller holds mu.
func (h *headscaleService) saveSettings(profiles []headscaleroute.Profile, seconds int) error {
	settings := backup.HeadscalePreferences{Networks: profiles, ProbeSeconds: seconds}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := writeHeadscaleConfig(h.settingsPath(), data); err != nil {
		return err
	}
	h.profiles, h.probeSeconds = profiles, seconds
	h.loadErr = nil
	return nil
}

func (h *headscaleService) backupPreferences() (*backup.HeadscalePreferences, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loadErr != nil {
		return nil, h.loadErr
	}
	return &backup.HeadscalePreferences{Networks: slices.Clone(h.profiles), ProbeSeconds: h.probeSeconds}, nil
}

func (h *headscaleService) restorePreferences(settings backup.HeadscalePreferences) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.saveSettings(slices.Clone(settings.Networks), settings.ProbeSeconds)
}
