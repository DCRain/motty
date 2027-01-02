package headscaleroute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type ClientReadiness string

const (
	ClientMissing     ClientReadiness = "missing"
	ClientUnavailable ClientReadiness = "service-unavailable"
	ClientReady       ClientReadiness = "ready"
)

const macBundledClient = "/Library/PrivilegedHelperTools/dev.motty.tailscale/tailscale"
const macBundledSocket = "/var/run/dev.motty.tailscaled.sock"

func macBundledServicePresent() bool {
	info, err := os.Stat(macBundledSocket)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func systemClient(goos string) string {
	name := "tailscale"
	candidates := []string{"/usr/bin/tailscale", "/usr/sbin/tailscale", "/usr/local/bin/tailscale"}
	switch goos {
	case "windows":
		name = "tailscale.exe"
		candidates = nil
		for _, key := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(key); filepath.IsAbs(dir) {
				candidates = append(candidates, filepath.Join(dir, "Tailscale", name))
			}
		}
	case "darwin":
		if macBundledServicePresent() && usableClient(macBundledClient, goos) {
			return macBundledClient
		}
		const appCLI = "Tailscale.app/Contents/MacOS/Tailscale"
		candidates = append([]string{filepath.Join("/Applications", appCLI), "/opt/homebrew/bin/tailscale"}, candidates...)
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			candidates = append(candidates, filepath.Join(home, "Applications", appCLI))
		}
	}
	for _, binary := range candidates {
		if usableClient(binary, goos) {
			return binary
		}
	}
	if binary, err := exec.LookPath(name); err == nil && usableClient(binary, goos) {
		return binary
	}
	if goos == "darwin" && usableClient(macBundledClient, goos) {
		return macBundledClient
	}
	return ""
}

func usableClient(binary, goos string) bool {
	if !filepath.IsAbs(binary) {
		return false
	}
	info, err := os.Stat(binary)
	return err == nil && info.Mode().IsRegular() && (goos == "windows" || info.Mode().Perm()&0111 != 0)
}

func (m *Manager) clientPath() string {
	if runtime.GOOS != "darwin" && usableClient(m.binary, runtime.GOOS) {
		return m.binary
	}
	return systemClient(runtime.GOOS)
}

// Readiness checks the local service without logging in or changing settings.
func (m *Manager) Readiness(ctx context.Context) ClientReadiness {
	if m.clientPath() == "" {
		return ClientMissing
	}
	var status clientStatus
	if err := m.query(ctx, &status, "status", "--json"); err != nil || status.BackendState == "" {
		return ClientUnavailable
	}
	return ClientReady
}

func connectionFlags(args []string, unattended bool) []string {
	args = append(args, "--accept-dns=true")
	if unattended {
		args = append(args, "--unattended=true")
	}
	return args
}

var errOperatorPermission = errors.New("system Tailscale operator permission required")

func (m *Manager) runConnectionCommand(ctx context.Context, args []string) error {
	output, err := m.command(ctx, args...).CombinedOutput()
	if err != nil {
		message := strings.ToLower(string(output))
		if strings.Contains(message, "permission denied") || strings.Contains(message, "access denied") || strings.Contains(message, "--operator") {
			return errOperatorPermission
		}
	}
	return err
}

func connectionErrorPhase(err error) string {
	if errors.Is(err, errOperatorPermission) {
		return "permission-denied"
	}
	return "failed"
}
