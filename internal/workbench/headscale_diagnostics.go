package workbench

import (
	"net/netip"
	"strings"

	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
)

type headscaleMeasurementKey struct {
	profile headscaleroute.Profile
	address netip.Addr
}

type headscaleMeasurement struct {
	result headscaleroute.Measurement
	failed bool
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
	measurement := state.headscalePage.probes.measurements[key]
	if measurement.result.At.IsZero() {
		label := state.hsText("Not measured", "未测速")
		if measurement.failed {
			label = state.hsText("No reply", "无响应")
		}
		ui.Text(label).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
		return
	}
	ui.Text(measurement.result.Latency.String()).Bold().Ellipsis()
	var details []string
	if measurement.result.Path != node.Path {
		details = append(details, state.headscalePathLabel(measurement.result.Path))
	}
	if measurement.failed {
		details = append(details, state.hsText("No reply", "本次无响应"))
	}
	if len(details) > 0 {
		ui.Text(strings.Join(details, " · ")).Color(state.pal.muted).Ellipsis().EllipsisTooltip(true)
	}
}
