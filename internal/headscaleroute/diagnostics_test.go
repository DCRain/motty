package headscaleroute

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHeadscalePathAndPing(t *testing.T) {
	tests := []struct {
		peer peer
		want string
	}{
		{peer{Online: true, Relay: "hkg"}, "idle"},
		{peer{Active: true, Relay: "hkg"}, "derp"},
		{peer{Active: true, CurAddr: "192.0.2.1:42", Relay: "hkg"}, "direct"},
		{peer{Active: true, PeerRelay: "relay", Relay: "hkg"}, "peer-relay"},
	}
	for _, test := range tests {
		if got := test.peer.path().Kind; got != test.want {
			t.Errorf("path = %q, want %q", got, test.want)
		}
	}
	output := "pong from node (100.64.0.3) via DERP(hkg) in 108ms\npong from node (100.64.0.3) via [2001:db8::1]:42 in 24ms"
	result, ok := parseMeasurement(output)
	if !ok || result.Path.Kind != "direct" || result.Latency != 24*time.Millisecond {
		t.Fatalf("measurement = %+v, %v", result, ok)
	}
	if _, ok := parseMeasurement("timeout waiting for pong"); ok {
		t.Fatal("a timeout is not a measurement")
	}
}

func TestHeadscaleChangeNotifications(t *testing.T) {
	data := strings.NewReader(`{"Version":"v1"}
        {"PeersChanged":[{}]} {"PeersRemoved":[1]} {"PeerChangedPatch":[{}]} {"PeerState":{"node":{}}}`)
	count := 0
	readChanges(data, func() { count++ })
	if count != 4 {
		t.Fatalf("notifications = %d", count)
	}
}

func TestHeadscaleUnixFlags(t *testing.T) {
	profile := Profile{Control: "https://headscale.example.test", Hostname: "motty"}
	args, phase := connectArgs(profile, preferences{}, "NoState", false, false)
	if phase != "connected" || args[0] != "login" || !slices.Contains(args, "--accept-dns=true") || slices.Contains(args, "--unattended=true") {
		t.Fatalf("Unix login = %v, %s", args, phase)
	}
	args, phase = connectArgs(profile, preferences{ControlURL: profile.Control, CorpDNS: true}, "Running", true, false)
	if phase != "connected" || len(args) != 0 {
		t.Fatalf("Unix running = %v, %s", args, phase)
	}
}
