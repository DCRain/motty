package workbench

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
)

var headscaleProbeIntervals = []int{0, 15, 30, 60, 300}
var hitHeadscaleProbeInterval = tree.ID(shellHits, "headscale-probe-interval")

// headscaleProbes is owned by the window thread. A canceled probe retains
// its slot until the CLI returns, so changing network cannot exceed the limit.
type headscaleProbes struct {
	measurements map[headscaleMeasurementKey]headscaleMeasurement
	running      map[headscaleMeasurementKey]context.CancelFunc
	automatic    []headscaleMeasurementKey
	profile      headscaleroute.Profile
	interval     time.Duration
	next         time.Time
}

func (h *headscaleService) probeInterval() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.probeSeconds
}

func (h *headscaleService) setProbeInterval(seconds int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loadErr != nil {
		return h.loadErr
	}
	if !slices.Contains(headscaleProbeIntervals, seconds) {
		return fmt.Errorf("unsupported Headscale probe interval: %d", seconds)
	}
	return h.saveSettings(h.profiles, seconds)
}

func (state *State) declareHeadscaleProbeInterval(h *headscaleService) {
	page := &state.headscalePage
	label := func(seconds int) string {
		switch seconds {
		case 15:
			return state.hsText("Every 15 seconds", "每 15 秒")
		case 30:
			return state.hsText("Every 30 seconds", "每 30 秒")
		case 60:
			return state.hsText("Every minute", "每 1 分钟")
		case 300:
			return state.hsText("Every 5 minutes", "每 5 分钟")
		default:
			return state.hsText("Off", "关闭")
		}
	}
	ui.Text(state.hsText("Auto latency test", "自动测速")).Color(state.pal.muted)
	if ui.Select(&page.probeSeconds, headscaleProbeIntervals, label, ui.WithID(hitHeadscaleProbeInterval)).Width(140).Changed() {
		seconds := page.probeSeconds
		ui.After(func() {
			if err := h.setProbeInterval(seconds); err != nil {
				state.showActionFailure(state.hsText("Auto latency test", "自动测速"), err, state.hsText("Could not save the interval.", "无法保存测速间隔。"))
			}
			state.invalidateWindow()
		})
	}
}

func (probes *headscaleProbes) stopAutomatic() {
	probes.profile = headscaleroute.Profile{}
	probes.interval = 0
	probes.next = time.Time{}
	probes.automatic = nil
	for _, cancel := range probes.running {
		cancel()
	}
}

func (probes *headscaleProbes) schedule(now time.Time, profile headscaleroute.Profile, interval time.Duration, nodes []headscaleroute.Node) bool {
	if profile != probes.profile || interval != probes.interval {
		probes.stopAutomatic()
		probes.profile, probes.interval = profile, interval
	}
	if profile.ID == "" || interval <= 0 || len(probes.automatic) == 0 && now.Before(probes.next) {
		return false
	}
	online := make(map[headscaleMeasurementKey]bool, len(nodes))
	for _, node := range nodes {
		if node.Online && len(node.Addresses) != 0 {
			online[headscaleMeasurementKey{profile: profile, address: node.Addresses[0]}] = true
		}
	}
	probes.automatic = slices.DeleteFunc(probes.automatic, func(key headscaleMeasurementKey) bool { return !online[key] })
	if now.Before(probes.next) || len(probes.automatic) != 0 {
		return false
	}
	for key := range probes.running {
		if key.profile == profile {
			return false
		}
	}
	// Keep the visible node order. Delete each key after use to handle duplicates.
	for _, node := range nodes {
		if len(node.Addresses) != 0 {
			key := headscaleMeasurementKey{profile: profile, address: node.Addresses[0]}
			if online[key] {
				probes.automatic = append(probes.automatic, key)
				delete(online, key)
			}
		}
	}
	probes.next = now.Add(interval)
	return true
}

func (probes *headscaleProbes) take() (headscaleMeasurementKey, bool) {
	if len(probes.running) >= headscaleroute.ProbeConcurrency || len(probes.automatic) == 0 {
		return headscaleMeasurementKey{}, false
	}
	key := probes.automatic[0]
	probes.automatic = probes.automatic[1:]
	return key, true
}

func (state *State) updateHeadscaleAutoProbes(current headscaleroute.Profile) {
	page := &state.headscalePage
	if state.options.Post == nil || desktopHeadscale.nodes == nil {
		return
	}
	if !headscaleConnected(page.statuses[current].Phase) || page.nodeNetwork != current || page.nodeError != nil {
		page.probes.stopAutomatic()
		return
	}
	interval := time.Duration(page.probeSeconds) * time.Second
	if page.probes.schedule(time.Now(), current, interval, page.nodes) && state.options.PostAfter != nil {
		next := page.probes.next
		state.options.PostAfter(time.Until(next), func() {
			if state.activeSection == sectionHeadscale && page.probes.next == next {
				state.invalidateWindow()
			}
		})
	}
	state.drainHeadscaleProbes()
}

func (state *State) drainHeadscaleProbes() {
	manager := desktopHeadscale.nodes
	probes := &state.headscalePage.probes
	for {
		key, ok := probes.take()
		if !ok {
			return
		}
		if probes.running == nil {
			probes.running = make(map[headscaleMeasurementKey]context.CancelFunc)
		}
		ctx, cancel := context.WithCancel(context.Background())
		probes.running[key] = cancel
		go func() {
			result, err := manager.Measure(ctx, key.profile, key.address)
			state.options.Post(func() {
				delete(probes.running, key)
				if ctx.Err() == nil {
					if probes.measurements == nil {
						probes.measurements = make(map[headscaleMeasurementKey]headscaleMeasurement)
					}
					previous := probes.measurements[key]
					previous.failed = err != nil
					if err == nil {
						previous.result = result
					}
					probes.measurements[key] = previous
				}
				cancel()
				if !state.closed {
					state.drainHeadscaleProbes()
					state.invalidateWindow()
				}
			})
		}()
	}
}
