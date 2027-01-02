//go:build !windows

package headscaleroute

import "os/exec"

func hideConsole(*exec.Cmd) {}
