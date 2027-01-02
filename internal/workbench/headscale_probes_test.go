package workbench

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"motty/internal/headscaleroute"
)

func TestHeadscaleProbeIntervalPersistsOff(t *testing.T) {
	profilePath := filepath.Join(t.TempDir(), "profiles.json")
	service := &headscaleService{path: profilePath}
	if err := service.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if service.probeInterval() != 60 {
		t.Fatal("default interval must be 60 seconds")
	}
	if err := service.setProbeInterval(0); err != nil {
		t.Fatal(err)
	}
	reopened := &headscaleService{path: profilePath}
	if err := reopened.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if got := reopened.probeInterval(); got != 0 {
		t.Fatalf("reopened interval = %d, want off", got)
	}
	if err := reopened.setProbeInterval(15); err != nil {
		t.Fatal(err)
	}
	if err := service.loadSettings(); err != nil {
		t.Fatal(err)
	}
	if got := service.probeInterval(); got != 15 {
		t.Fatalf("updated interval = %d, want 15", got)
	}
}

func TestHeadscaleProbeRoundAndConcurrency(t *testing.T) {
	now := time.Unix(100, 0)
	first := headscaleroute.Profile{ID: "first"}
	second := headscaleroute.Profile{ID: "second"}
	nodes := []headscaleroute.Node{
		{Online: true, Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.1")}},
		{Online: true, Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.2")}},
		{Online: true, Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.3")}},
		{Online: true, Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.4")}},
		{Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.5")}},
	}
	var probes headscaleProbes
	if !probes.schedule(now, first, time.Minute, nodes) || len(probes.automatic) != 4 {
		t.Fatal("opening the network should queue only the four online nodes")
	}
	measured := headscaleMeasurementKey{profile: first, address: nodes[0].Addresses[0]}
	probes.running = make(map[headscaleMeasurementKey]context.CancelFunc)
	var automaticContext context.Context
	for i := range 3 {
		key, ok := probes.take()
		if !ok || key.address != nodes[i].Addresses[0] {
			t.Fatalf("slot %d did not take the expected probe", i)
		}
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		probes.running[key] = cancel
		automaticContext = ctx
	}
	if _, ok := probes.take(); ok {
		t.Fatal("background probes must share the three-slot limit")
	}
	if probes.schedule(now.Add(30*time.Second), first, time.Minute, nodes) {
		t.Fatal("a round should not repeat before the interval expires")
	}
	probes.measurements = map[headscaleMeasurementKey]headscaleMeasurement{measured: {result: headscaleroute.Measurement{At: now}}}
	if !probes.schedule(now.Add(31*time.Second), second, time.Minute, nodes) || len(probes.automatic) != 4 || probes.automatic[0].profile != second {
		t.Fatal("switching should replace the queued probes immediately")
	}
	if automaticContext.Err() == nil {
		t.Fatal("switching did not cancel the previous network's automatic probes")
	}
	if _, ok := probes.take(); ok {
		t.Fatal("canceled probes must retain their slots until the workers return")
	}
	probes.stopAutomatic()
	if len(probes.automatic) != 0 || probes.measurements[measured].result.At != now {
		t.Fatal("leaving should clear the automatic queue and keep prior results")
	}
	if probes.schedule(now, second, 0, nodes) {
		t.Fatal("off must avoid scheduling a round")
	}
}

func TestHeadscaleProbeFifteenSecondCadence(t *testing.T) {
	now := time.Unix(100, 0)
	profile := headscaleroute.Profile{ID: "network"}
	nodes := []headscaleroute.Node{{Online: true, Addresses: []netip.Addr{netip.MustParseAddr("100.64.0.1")}}}
	var probes headscaleProbes
	interval := 15 * time.Second
	if !probes.schedule(now, profile, interval, nodes) {
		t.Fatal("the first round should start immediately")
	}
	probes.take()
	if probes.schedule(now.Add(14*time.Second), profile, interval, nodes) || !probes.schedule(now.Add(interval), profile, interval, nodes) {
		t.Fatal("the second round should start after fifteen seconds")
	}
}
