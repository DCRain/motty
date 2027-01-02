package workbench

import (
	"context"
	"net/netip"
	"time"

	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
)

type headscaleMeasurementKey struct {
	profile headscaleroute.Profile
	address netip.Addr
}

type headscaleMeasurement struct {
	result  headscaleroute.Measurement
	pending bool
	failed  bool
}

func (state *State) headscalePathLabel(path headscaleroute.Path) string {
	switch path.Kind {
	case "direct":
		return state.hsText("Direct", "直连")
	case "derp":
		label := state.hsText("DERP relay", "DERP 中转")
		if path.Relay != "" {
			label += " (" + path.Relay + ")"
		}
		return label
	case "peer-relay":
		return state.hsText("Peer relay", "节点中转")
	case "unknown":
		return state.hsText("Unknown path", "路径未知")
	default:
		return state.hsText("No active path", "尚未建立路径")
	}
}

func (state *State) declareHeadscaleMeasurement(profile headscaleroute.Profile, node headscaleroute.Node) {
	if len(node.Addresses) == 0 {
		return
	}
	key := headscaleMeasurementKey{profile: profile, address: node.Addresses[0]}
	measurement := state.headscalePage.measurements[key]
	ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(3).Children(func() {
			label := state.hsText("Not measured", "未测速")
			switch {
			case measurement.pending:
				label = state.hsText("Measuring…", "测速中…")
			case measurement.failed:
				label = state.hsText("No reply", "无响应")
			case !measurement.result.At.IsZero():
				ui.Text(measurement.result.Latency.String()).Bold().Ellipsis()
				detail := measurement.result.At.Format("15:04:05")
				if measurement.result.Path != node.Path {
					detail = state.headscalePathLabel(measurement.result.Path) + " · " + detail
				}
				ui.Text(detail).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
				return
			}
			ui.Text(label).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
		})
		if node.Online && !measurement.pending {
			label := state.hsText("Test latency", "测速")
			if ui.Button(label).Icon(lucideIcons[iconGauge]).XSmall().Shrink(0).Tooltip(label).Clicked() {
				ui.After(func() { state.measureHeadscaleNode(key) })
			}
		}
	})
}

func (state *State) measureHeadscaleNode(key headscaleMeasurementKey) {
	h := desktopHeadscale
	if h == nil || state.options.Post == nil {
		return
	}
	measurements := state.headscalePage.measurements
	if measurements == nil || len(measurements) >= 256 {
		measurements = make(map[headscaleMeasurementKey]headscaleMeasurement)
		state.headscalePage.measurements = measurements
	}
	if measurements[key].pending {
		return
	}
	measurements[key] = headscaleMeasurement{pending: true}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		result, err := h.nodes.Measure(ctx, key.profile, key.address)
		state.options.Post(func() {
			measurements[key] = headscaleMeasurement{result: result, failed: err != nil}
			state.headscalePage.nextRefresh = time.Time{}
			state.invalidateWindow()
		})
	}()
}
