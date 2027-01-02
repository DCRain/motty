package headscaleroute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type Path struct {
	Kind  string `json:"kind"`
	Relay string `json:"relay,omitempty"`
}

func (p peer) path() Path {
	if !p.Active {
		return Path{Kind: "idle"}
	}
	switch {
	case p.PeerRelay != "":
		return Path{Kind: "peer-relay"}
	case p.CurAddr != "":
		return Path{Kind: "direct"}
	case p.Relay != "":
		return Path{Kind: "derp", Relay: p.Relay}
	default:
		return Path{Kind: "unknown"}
	}
}

type Measurement struct {
	Latency time.Duration
	Path    Path
	At      time.Time
}

// ProbeConcurrency bounds real CLI probes across all Motty windows.
const ProbeConcurrency = 3

func (m *Manager) Measure(ctx context.Context, p Profile, address netip.Addr) (Measurement, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	select {
	case m.measureSlots <- struct{}{}:
		defer func() { <-m.measureSlots }()
	case <-ctx.Done():
		return Measurement{}, ctx.Err()
	}
	ctx, timeout := context.WithTimeout(ctx, 10*time.Second)
	defer timeout()
	nodes, err := m.Nodes(ctx, p)
	if err != nil {
		return Measurement{}, err
	}
	for _, node := range nodes {
		if node.Online && slices.Contains(node.Addresses, address) {
			out, err := m.command(ctx, "ping", "--c=3", "--timeout=2s", address.String()).Output()
			if result, ok := parseMeasurement(string(out)); ok {
				result.At = time.Now()
				return result, nil
			}
			if err != nil {
				return Measurement{}, err
			}
			return Measurement{}, errors.New("no usable Tailscale ping reply")
		}
	}
	return Measurement{}, errors.New("the selected address is not an online peer in this network")
}

func parseMeasurement(output string) (Measurement, bool) {
	var result Measurement
	found := false
	for line := range strings.SplitSeq(output, "\n") {
		if !strings.HasPrefix(line, "pong from ") {
			continue
		}
		_, response, ok := strings.Cut(line, ") via ")
		if !ok {
			continue
		}
		route, duration, ok := strings.Cut(response, " in ")
		if !ok {
			continue
		}
		latency, err := time.ParseDuration(strings.TrimSpace(duration))
		if err != nil || latency < 0 {
			continue
		}
		path := Path{Kind: "unknown"}
		if region, ok := strings.CutPrefix(route, "DERP("); ok {
			path = Path{Kind: "derp", Relay: strings.TrimSuffix(region, ")")}
		} else if strings.HasPrefix(route, "peer-relay(") {
			path.Kind = "peer-relay"
		} else if _, err := netip.ParseAddrPort(route); err == nil {
			path.Kind = "direct"
		}
		result = Measurement{Latency: latency, Path: path}
		found = true
	}
	return result, found
}

// WatchChanges streams the system client's IPN notifications until the caller
// leaves the page, Motty closes, or the CLI exits. No payload is retained.
func (m *Manager) WatchChanges(ctx context.Context, changed func()) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()

	command := m.command(ctx, "debug", "watch-ipn", "--initial")
	stdout, err := command.StdoutPipe()
	if err != nil || command.Start() != nil {
		return
	}
	readChanges(stdout, changed)
	cancel()
	_ = stdout.Close()
	_ = command.Wait()
}

func readChanges(reader io.Reader, changed func()) {
	decoder := json.NewDecoder(reader)
	for {
		var event struct {
			State, Prefs, NetMap, PeersChanged, PeersRemoved, PeerChangedPatch, PeerState, BrowseToURL json.RawMessage
		}
		if decoder.Decode(&event) != nil {
			return
		}
		if len(event.State)+len(event.Prefs)+len(event.NetMap)+len(event.PeersChanged)+
			len(event.PeersRemoved)+len(event.PeerChangedPatch)+len(event.PeerState)+len(event.BrowseToURL) > 0 {
			changed()
		}
	}
}
