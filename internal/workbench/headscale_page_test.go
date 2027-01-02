package workbench

import (
	"net/netip"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/headscaleroute"
)

func TestHeadscaleSidebarAndConnectedPage(t *testing.T) {
	active := headscaleroute.Profile{ID: "active", Label: "Private tailnet"}
	inactive := headscaleroute.Profile{ID: "inactive", Label: "Second network", Control: "https://private.example.test"}
	previous := desktopHeadscale
	desktopHeadscale = &headscaleService{profiles: []headscaleroute.Profile{active, inactive}}
	t.Cleanup(func() { desktopHeadscale = previous })

	state := newTestState(t, testOptions(t))
	state.options.Post = nil
	state.headscalePage.statuses = map[headscaleroute.Profile]headscaleroute.Status{active: {Phase: "connected"}, inactive: {Phase: "conflict"}}
	state.headscalePage.nodeNetwork = active
	state.headscalePage.nodes = []headscaleroute.Node{{
		Name: "server", Online: true, DNSName: "server.example.test",
		Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.3"), netip.MustParseAddr("fd7a:115c:a1e0::3")},
	}}

	measuredAt := time.Date(2027, 1, 2, 13, 42, 57, 0, time.UTC)
	key := headscaleMeasurementKey{profile: active, address: state.headscalePage.nodes[0].Addresses[0]}
	state.headscalePage.probes.measurements = map[headscaleMeasurementKey]headscaleMeasurement{
		key: {result: headscaleroute.Measurement{Latency: 17 * time.Millisecond, At: measuredAt}},
	}

	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	forwards, hasForwards := hitByID(&canvas, hitPortForwarding)
	headscale, hasHeadscale := hitByID(&canvas, hitHeadscale)
	known, hasKnown := hitByID(&canvas, hitKnownHosts)
	if !hasForwards || !hasHeadscale || !hasKnown || headscale.Bounds.Y <= forwards.Bounds.Y || headscale.Bounds.Y >= known.Bounds.Y {
		t.Fatal("Headscale should appear between Port Forwarding and Known Hosts")
	}

	state.Click(hitHeadscale)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if state.activeSection != sectionHeadscale || state.paintsHostsPage() {
		t.Fatal("the sidebar did not open the independent Headscale page")
	}
	for _, width := range []float32{1440, MinimumWindowWidth} {
		canvas = gfx.Canvas{}
		state.Paint(&canvas, gfx.Size{Width: width, Height: 800})
		for _, label := range []string{"Private tailnet", "server.example.test", "100.64.0.3", "fd7a:115c:a1e0::3", "Disconnect", "Manage networks"} {
			if !canvasTextContains(&canvas, label) {
				t.Errorf("width %g is missing %q", width, label)
			}
		}
		if !canvasTextContains(&canvas, "17ms") || canvasTextContains(&canvas, measuredAt.Format("15:04:05")) {
			t.Errorf("width %g: expected latency without a measurement timestamp", width)
		}
		if got, want := canvasTextContains(&canvas, "Addresses"), width == 1440; got != want {
			t.Errorf("width %g: table heading visible = %v, want %v", width, got, want)
		}
		var addressBounds, leftBounds gfx.Rect
		for _, text := range canvas.Texts() {
			switch text.Value {
			case "server.example.test":
				addressBounds = text.Bounds
			case "Second network":
				leftBounds = text.Bounds
			}
		}
		if leftBounds.Width == 0 || addressBounds.X <= leftBounds.X+leftBounds.Width || canvasTextContains(&canvas, inactive.Control) {
			t.Errorf("width %g: expected network names on the left and addresses on the right", width)
		}
		copyVisible := false
		for _, hit := range canvas.Hits() {
			if hit.Label != "Copy MagicDNS server.example.test" {
				continue
			}
			copyVisible = true
			if hit.Bounds.X-addressBounds.X > 185 || hit.Bounds.Y >= addressBounds.Y+addressBounds.Height || hit.Bounds.Y+hit.Bounds.Height <= addressBounds.Y {
				t.Errorf("width %g: copy button is not beside the address: %+v and %+v", width, hit.Bounds, addressBounds)
			}
		}
		if !copyVisible {
			t.Errorf("width %g is missing the MagicDNS copy button", width)
		}
	}
	state.headscalePage.selectNetwork(inactive.ID)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if canvasTextContains(&canvas, "server.example.test") || !canvasTextContains(&canvas, "Connect this network to view its nodes.") {
		t.Fatal("the right pane still shows nodes belonging to the previously selected network")
	}

}
