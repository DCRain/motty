package headscaleroute

import (
	"slices"
	"testing"
)

func TestSystemHeadscaleConnectPolicy(t *testing.T) {
	profile := Profile{Control: "https://headscale.example.test", Hostname: "motty"}
	same := preferences{ControlURL: profile.Control, CorpDNS: true, ForceDaemon: true}
	other := preferences{ControlURL: "https://other.example.test"}
	tests := []struct {
		name    string
		prefs   preferences
		state   string
		auto    bool
		command string
		phase   string
	}{
		{name: "reuse", prefs: same, state: "Running", phase: "connected"},
		{name: "reconnect", prefs: same, state: "Stopped", auto: true, command: "up", phase: "connected"},
		{name: "different running network", prefs: other, state: "Running", auto: true, phase: "conflict"},
		{name: "automatic first registration", prefs: other, state: "Stopped", auto: true, phase: "needs-login"},
		{name: "manual first registration", prefs: other, state: "Stopped", command: "login", phase: "connected"},
		{name: "manual recovery from no state", prefs: preferences{ControlURL: profile.Control}, state: "NoState", command: "login", phase: "connected"},
		{name: "restore DNS", prefs: preferences{ControlURL: profile.Control}, state: "Running", command: "set", phase: "connected"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args, phase := connectArgs(profile, tc.prefs, tc.state, tc.auto, true)
			if phase != tc.phase || tc.command == "" && len(args) != 0 ||
				tc.command != "" && (len(args) == 0 || args[0] != tc.command) {
				t.Fatalf("command = %v, phase = %q", args, phase)
			}
			if tc.command == "login" && !slices.Contains(args, "--login-server="+profile.Control) {
				t.Fatalf("missing custom control server: %v", args)
			}
			if tc.command != "" && tc.command != "up" && !slices.Contains(args, "--unattended=true") {
				t.Fatalf("missing unattended mode: %v", args)
			}
			if tc.command == "login" && slices.Contains(args, "--json") || tc.command == "up" && len(args) != 1 {
				t.Fatalf("unsupported Windows CLI arguments: %v", args)
			}
		})
	}
}
