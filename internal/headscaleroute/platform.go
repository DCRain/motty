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

func systemClient(goos string) string {
	if goos == "windows" {
		programFiles := os.Getenv("ProgramW6432")
		if programFiles == "" {
			programFiles = os.Getenv("ProgramFiles")
		}
		if filepath.IsAbs(programFiles) {
			return filepath.Join(programFiles, "Tailscale", "tailscale.exe")
		}
		return ""
	}
	if binary, err := exec.LookPath("tailscale"); err == nil && filepath.IsAbs(binary) {
		return binary
	}
	candidates := []string{"/usr/bin/tailscale", "/usr/sbin/tailscale", "/usr/local/bin/tailscale"}
	if goos == "darwin" {
		candidates = []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale"}
	}
	for _, binary := range candidates {
		if info, err := os.Stat(binary); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return binary
		}
	}
	return ""
}

func (m *Manager) clientPath() string {
	if m.binary != "" {
		return m.binary
	}
	return systemClient(runtime.GOOS)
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
