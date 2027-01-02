package workbench

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/headscaleroute"
	"motty/internal/sshconn"
)

func TestHeadscaleHostRouteCannotFallBackToDirect(t *testing.T) {
	target := Host{CatalogID: "test", Protocol: protocolSSH, HeadscaleID: "private"}
	requests := 0
	env := connectEnv{HeadscaleDial: func(_ context.Context, id, address string) (net.Conn, error) {
		requests++
		if id != "private" || address != "example.invalid:22" {
			t.Fatalf("unexpected Headscale dial: %s %s", id, address)
		}
		return nil, nil
	}}
	tests := []struct {
		name  string
		host  Host
		env   connectEnv
		proxy *sshconn.Proxy
		hops  []Host
		deny  bool
	}{
		{name: "ssh", host: target, env: env},
		{name: "sftp", host: Host{CatalogID: "test", Protocol: protocolSFTP, HeadscaleID: "private"}, env: env},
		{name: "unavailable", host: target, deny: true},
		{name: "proxy", host: target, env: env, proxy: &sshconn.Proxy{Kind: sshconn.ProxySOCKS5}, deny: true},
		{name: "jump", host: target, env: env, hops: []Host{{CatalogID: "jump"}}, deny: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := requests
			config := sshconn.Config{Proxy: tc.proxy}
			var route connectionRoute
			headscaleRoute(&config, &route, tc.host, tc.host, tc.env, tc.hops)
			if config.DialNetwork == nil || route.proxyKey != "headscale:private" {
				t.Fatalf("selected network did not bind an exclusive route: %q", route.proxyKey)
			}
			_, err := config.DialNetwork(t.Context(), "example.invalid:22")
			if (err != nil) != tc.deny || (requests != before) == tc.deny {
				t.Fatalf("deny=%v, requests=%d, error=%v", tc.deny, requests-before, err)
			}
		})
	}
}

func TestHeadscaleProfileSettingsAndHostRoundTrip(t *testing.T) {
	dir := t.TempDir()
	service := &headscaleService{path: filepath.Join(dir, "headscale", "profiles.json"), nodes: headscaleroute.New(dir)}
	defer service.nodes.Close()
	profile := headscaleroute.Profile{ID: "network", Label: "Private", Control: "https://headscale.example.org", Hostname: "motty", AutoStart: true}
	if err := service.put(profile, false); err != nil {
		t.Fatal(err)
	}
	profile.AutoStart = false
	if err := service.put(profile, false); err != nil {
		t.Fatal(err)
	}
	if profiles := service.list(); len(profiles) != 1 || profiles[0] != profile {
		t.Fatalf("profile update did not replace the original: %+v", profiles)
	}
	for _, protocol := range []hostProtocol{protocolSSH, protocolSFTP} {
		host := Host{Protocol: protocol, HeadscaleID: profile.ID}
		data, err := json.Marshal(host.transport())
		if err != nil {
			t.Fatal(err)
		}
		var transport savedTransport
		var restored Host
		if err := json.Unmarshal(data, &transport); err != nil {
			t.Fatal(err)
		}
		if !restored.applyTransport(transport) || restored.Protocol != protocol || restored.HeadscaleID != profile.ID {
			t.Fatalf("route did not round-trip: %s", data)
		}
	}
	if err := service.put(profile, true); err != nil {
		t.Fatal(err)
	}
	if _, err := service.dial(t.Context(), profile.ID, "127.0.0.1:22"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("deleted network dial returned %v", err)
	}
}
