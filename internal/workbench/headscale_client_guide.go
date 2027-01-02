package workbench

import (
	"runtime"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
)

var hitHeadscaleInstallGuide = tree.ID(shellHits, "headscale-install-guide")

func headscaleClientGuideURL(goos string, readiness headscaleroute.ClientReadiness) string {
	if readiness == headscaleroute.ClientUnavailable && goos != "darwin" {
		return "https://tailscale.com/docs/reference/tailscaled"
	}
	switch goos {
	case "windows":
		return "https://tailscale.com/docs/install/windows"
	case "darwin":
		return "https://tailscale.com/docs/install/mac"
	default:
		return "https://tailscale.com/docs/install/linux"
	}
}

func (state *State) declareHeadscaleClientGuide() {
	page := &state.headscalePage
	if page.readiness != headscaleroute.ClientMissing && page.readiness != headscaleroute.ClientUnavailable {
		return
	}

	title := state.hsText("Install Tailscale", "安装 Tailscale")
	action := state.hsText("Installation guide", "安装指南")
	var instruction string
	if page.readiness == headscaleroute.ClientMissing {
		switch runtime.GOOS {
		case "windows":
			instruction = state.hsText("Run the Motty installer again to install the system component, or install Tailscale from its official guide.", "重新运行 Motty 安装包可补装系统组件，也可以按官方指南安装 Tailscale。")
		case "darwin":
			instruction = state.hsText("Install the official Tailscale app, open it once and approve its VPN configuration if prompted.", "安装官方 Tailscale 应用，打开一次并按系统提示批准 VPN 配置。")
		case "linux":
			instruction = state.hsText("Follow the official instructions for your Linux distribution, then start the tailscaled service.", "按官方指南为当前 Linux 发行版安装 Tailscale，然后启动 tailscaled 服务。")
		}
	} else {
		title = state.hsText("Tailscale service unavailable", "Tailscale 服务不可用")
		action = state.hsText("Setup help", "查看配置帮助")
		switch runtime.GOOS {
		case "windows":
			instruction = state.hsText("Check that the Tailscale service is running in Windows Services.", "在 Windows「服务」中确认 Tailscale 服务已启动。")
		case "darwin":
			instruction = state.hsText("Open Tailscale and approve its VPN configuration if macOS prompts you.", "打开 Tailscale，并在 macOS 提示时批准 VPN 配置。")
		case "linux":
			instruction = state.hsText("Check that tailscaled is running and that your user can access it.", "确认 tailscaled 服务已启动，且当前用户可以访问。")
		}
	}
	url := headscaleClientGuideURL(runtime.GOOS, page.readiness)
	ui.Column().FillWidth().Pad(12).Gap(8).Radius(cornerPx(8)).Background(state.pal.surface).
		Border(1, state.pal.line).Children(func() {
		ui.Text(title).Bold()
		ui.Paragraph(instruction, 0).Color(state.pal.muted).LineHeight(18)
		ui.Row().Gap(8).Items(ui.Center).Children(func() {
			if ui.Button(action).Small().HitWith(hitHeadscaleInstallGuide, action, gfx.HitOptions{Role: gfx.RoleButton}).Clicked() {
				ui.After(func() {
					if state.options.OpenURL != nil {
						if err := state.options.OpenURL(url); err != nil {
							state.showActionFailure(action, err, state.hsText("Could not open the Tailscale guide.", "无法打开 Tailscale 指南。"))
						}
					}
				})
			}
			if ui.Button(state.hsText("Check again", "重新检查")).Small().Disabled(page.refreshing).Clicked() {
				ui.After(func() {
					page.nextRefresh = time.Time{}
					page.watchRetry = time.Time{}
					state.invalidateWindow()
				})
			}
		})
	})
}
