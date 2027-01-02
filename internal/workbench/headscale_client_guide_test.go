package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/headscaleroute"
)

func TestHeadscaleClientGuideWithoutProfiles(t *testing.T) {
	previous := desktopHeadscale
	desktopHeadscale = &headscaleService{}
	t.Cleanup(func() { desktopHeadscale = previous })
	state := newTestState(t, testOptions(t))
	state.options.Post = nil
	state.Click(hitHeadscale)
	for _, test := range []struct {
		readiness headscaleroute.ClientReadiness
		title     string
		visible   bool
	}{
		{headscaleroute.ClientMissing, "Install Tailscale", true},
		{headscaleroute.ClientUnavailable, "Tailscale service unavailable", true},
		{headscaleroute.ClientReady, "", false},
	} {
		state.headscalePage.readiness = test.readiness
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1000, Height: 720})
		_, visible := hitByID(&canvas, hitHeadscaleInstallGuide)
		if visible != test.visible || test.visible && !canvasTextContains(&canvas, test.title) {
			t.Errorf("client readiness %s: expected guide visible = %v, got %v", test.readiness, test.visible, visible)
		}
	}
}

func TestHeadscaleClientInstallGuidePlatforms(t *testing.T) {
	for platform, suffix := range map[string]string{"windows": "windows", "darwin": "mac", "linux": "linux"} {
		want := "https://tailscale.com/docs/install/" + suffix
		if got := headscaleClientGuideURL(platform, headscaleroute.ClientMissing); got != want {
			t.Errorf("%s install guide = %s, want %s", platform, got, want)
		}
	}
}
