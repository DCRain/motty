package workbench

import (
	"context"
	"net/url"
	"runtime"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
)

var hitHeadscale = tree.ID(shellHits, "headscale")

type headscalePageState struct {
	readiness      headscaleroute.ClientReadiness
	statuses       map[headscaleroute.Profile]headscaleroute.Status
	nodeNetwork    headscaleroute.Profile
	nodes          []headscaleroute.Node
	nodeError      error
	selected       string
	refreshing     bool
	nextRefresh    time.Time
	watchCancel    context.CancelFunc
	watchSession   uint64
	watchRetry     time.Time
	refreshPending bool
	probes         headscaleProbes
	probeSeconds   int
}

func (page *headscalePageState) selectNetwork(id string) {
	if page.selected != id {
		page.probes.stopAutomatic()
	}
	page.selected = id
	page.nextRefresh = time.Time{}
}

func (state *State) navPageAvailable(page navPage) bool {
	return page != navPageHeadscale || desktopHeadscale != nil && !state.elevated
}

func (state *State) clickHeadscale(id gfx.ID) bool {
	if id != hitHeadscale {
		return false
	}
	if state.navPageAvailable(navPageHeadscale) {
		state.clearBroadcast()
		state.headscalePage.nextRefresh = time.Time{}
		state.setActiveSection(sectionHeadscale)
	}
	return true
}

func headscaleConnected(phase string) bool {
	return phase == "connected" || phase == "dns-disabled" || phase == "unattended-disabled"
}

func (state *State) headscalePhaseLabel(phase string) string {
	if phase == "missing" || phase == "service-starting" || phase == "service-unavailable" || phase == "permission-denied" {
		return state.headscaleSystemMessage(phase)
	}
	labels := map[string]string{
		"":           state.hsText("Checking connection", "正在检查连接"),
		"connecting": state.hsText("Connecting", "连接中"), "connected": state.hsText("Connected", "已连接"),
		"authorizing": state.hsText("Authorization required", "需要授权"), "failed": state.hsText("Connection failed", "连接失败"),
		"disconnecting":       state.hsText("Disconnecting", "正在断开"),
		"disconnected":        state.hsText("Disconnected", "已断开"),
		"conflict":            state.hsText("Another system Tailscale network is active.", "系统已连接其他 Tailscale 网络。"),
		"dns-disabled":        state.hsText("Connected, but system DNS is disabled.", "已连接，但系统 DNS 未启用。"),
		"needs-login":         state.hsText("Connect to authorize this network.", "请连接此网络以完成授权。"),
		"busy":                state.hsText("Another network operation is running.", "正在处理其他网络连接。"),
		"unattended-disabled": state.hsText("Connected, but unattended mode is disabled.", "已连接，但无人值守模式未启用。"),
	}
	if label, ok := labels[phase]; ok {
		return label
	}
	return state.hsText("Status unavailable", "无法读取状态")
}

func headscaleCurrentNetwork(profiles []headscaleroute.Profile, statuses map[headscaleroute.Profile]headscaleroute.Status, selected string) headscaleroute.Profile {
	var active headscaleroute.Profile
	for _, p := range profiles {
		if p.ID == selected {
			return p
		}
		if active.ID == "" && headscaleConnected(statuses[p].Phase) {
			active = p
		}
	}
	if active.ID == "" && len(profiles) > 0 {
		return profiles[0]
	}
	return active
}

func (state *State) refreshHeadscalePage(h *headscaleService, profiles []headscaleroute.Profile) {
	page := &state.headscalePage
	if page.refreshing || time.Now().Before(page.nextRefresh) || state.options.Post == nil {
		return
	}
	page.refreshing = true
	selected := page.selected
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		readiness := h.nodes.Readiness(ctx)
		cancel()
		statuses := make(map[headscaleroute.Profile]headscaleroute.Status, len(profiles))
		for _, p := range profiles {
			if readiness != headscaleroute.ClientReady {
				statuses[p] = headscaleroute.Status{Phase: string(readiness)}
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			status := h.nodes.Status(ctx, p)
			cancel()
			statuses[p] = status
		}
		active := headscaleCurrentNetwork(profiles, statuses, selected)
		var nodes []headscaleroute.Node
		var err error
		if headscaleConnected(statuses[active].Phase) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			nodes, err = h.nodes.Nodes(ctx, active)
			cancel()
		}
		state.options.Post(func() {
			const interval = 3 * time.Second
			page.readiness = readiness
			page.statuses, page.nodeNetwork, page.nodes, page.nodeError = statuses, active, nodes, err
			page.refreshing = false
			page.nextRefresh = time.Now().Add(interval)
			if page.refreshPending || page.selected != selected {
				page.refreshPending = false
				page.nextRefresh = time.Time{}
			}
			state.invalidateWindow()
			if state.options.PostAfter != nil && state.activeSection == sectionHeadscale {
				state.options.PostAfter(interval, func() {
					if state.activeSection == sectionHeadscale {
						state.invalidateWindow()
					}
				})
			}
		})
	}()
}

func (state *State) declareHeadscalePage() {
	h := desktopHeadscale
	if h == nil || state.elevated {
		return
	}
	page := &state.headscalePage
	profiles := h.list()
	state.watchHeadscalePage(h, len(profiles) != 0 && page.readiness == headscaleroute.ClientReady)
	state.refreshHeadscalePage(h, profiles)
	current := headscaleCurrentNetwork(profiles, page.statuses, page.selected)
	page.probeSeconds = h.probeInterval()
	state.updateHeadscaleAutoProbes(current)
	width := state.catalogSectionBounds().Width
	listWidth := float32(200)
	if width < 850 {
		listWidth = 152
	}
	const padding, gap = 18, 14
	compactNodes := width-listWidth-2*padding-gap < 740

	ui.Column().Fill().Pad(padding).Gap(12).Children(func() {
		ui.Row().FillWidth().Gap(12).Items(ui.Center).Children(func() {
			ui.Text("Headscale").FontSize(18).Bold().Grow(1)
			state.declareHeadscaleProbeInterval(h)
		})
		state.declareHeadscaleClientGuide()
		if h.loadErr != nil {
			ui.Text(state.hsText("Could not load Headscale profiles.", "无法读取 Headscale 网络配置。"))
			return
		}
		ui.Row().Grow(1).MinHeight(0).FillWidth().Gap(gap).Items(ui.Stretch).Children(func() {
			ui.Column().Width(listWidth).Shrink(0).MinHeight(0).Gap(8).Children(func() {
				state.declareHeadscaleProfiles(profiles, current)
			})
			ui.Column().Grow(1).MinWidth(0).MinHeight(0).Gap(12).Children(func() {
				if current.ID == "" {
					ui.Text(state.hsText("Add a network to view its nodes.", "添加网络后可查看节点。")).Color(state.pal.muted)
					return
				}
				ui.Column().FillWidth().Pad(12).Radius(cornerPx(8)).Background(state.pal.surface).Border(1, state.pal.line).Children(func() {
					state.declareHeadscaleNetwork(h, current)
				})
				ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
					ui.Column().FillWidth().Gap(10).Children(func() {
						state.declareHeadscalePeers(current, compactNodes)
					})
				})
			})
		})
	})
}

var headscaleNetworkHits = tree.Sub(shellHits, tree.Name("headscale-network"))

func (state *State) declareHeadscaleProfiles(profiles []headscaleroute.Profile, current headscaleroute.Profile) {
	ui.Row().FillWidth().Gap(4).Items(ui.Center).Children(func() {
		ui.Text(state.hsText("Manage networks", "网络管理")).Bold().Grow(1).MinWidth(0).Ellipsis()
		label := state.hsText("Add network", "添加网络")
		if ui.Button(label).Icon(lucideIcons[iconPlus]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(label).Clicked() {
			ui.After(func() { state.openHeadscaleProfile(headscaleroute.Profile{}) })
		}
	})
	ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
		ui.Column().FillWidth().Gap(4).Children(func() {
			for _, p := range profiles {
				phase := state.headscalePage.statuses[p].Phase
				label := state.headscalePhaseLabel(phase)
				ink := state.pal.muted
				if headscaleConnected(phase) {
					label = state.hsText("Connected", "已连接")
					ink = state.pal.success
				}
				row := ui.Column().FillWidth().Gap(4).Pad(10).Radius(cornerPx(6)).
					Hover(ui.Look{}.Background(state.pal.surfaceSoft)).
					HitWith(tree.ID(headscaleNetworkHits, p.ID), p.Label+" · "+label, gfx.HitOptions{Role: gfx.RoleButton, Selected: current.ID == p.ID})
				if current.ID == p.ID {
					row.Background(state.pal.surfaceHot)
				}
				row.Children(func() {
					ui.Text(p.Label).Bold().Ellipsis().EllipsisTooltip(true)
					ui.Text(label).Color(ink).Ellipsis().EllipsisTooltip(true)
				})
				if row.Clicked() {
					ui.After(func() { state.headscalePage.selectNetwork(p.ID) })
				}
			}
		})
	})
}

func (state *State) declareHeadscaleNetwork(h *headscaleService, p headscaleroute.Profile) {
	page := &state.headscalePage
	status := page.statuses[p]
	ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(p.Label).Bold().Ellipsis().EllipsisTooltip(true)
			detail := state.headscalePhaseLabel(status.Phase)
			if status.Phase == string(headscaleroute.ClientMissing) || status.Phase == string(headscaleroute.ClientUnavailable) {
				detail = state.hsText("Disconnected", "未连接")
			}
			ink := state.pal.muted
			if status.Phase == "connected" {
				ink = state.pal.success
			}
			ui.Text(detail).Color(ink).Ellipsis().EllipsisTooltip(true)
		})
		switch {
		case headscaleConnected(status.Phase):
			if ui.Button(state.hsText("Disconnect", "断开")).Small().Shrink(0).Clicked() {
				ui.After(func() {
					h.nodes.Disconnect(p)
					page.selectNetwork(p.ID)
				})
			}
		case status.Phase == "authorizing":
			target, err := url.Parse(status.AuthURL)
			if err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil &&
				ui.Button(state.hsText("Open authorization page", "打开授权页面")).Small().Shrink(0).Clicked() {
				ui.After(func() {
					if state.options.OpenURL != nil {
						_ = state.options.OpenURL(target.String())
					}
				})
			}
		case status.Phase != "" && status.Phase != "connecting" && status.Phase != "disconnecting" && status.Phase != "conflict" && status.Phase != "missing" && status.Phase != "service-unavailable":
			if ui.Button(state.hsText("Connect", "连接")).Small().Shrink(0).Clicked() {
				ui.After(func() { state.connectHeadscaleProfile(p) })
			}
		}
		if ui.Button(state.hsText("Edit", "编辑")).Small().Shrink(0).Clicked() {
			ui.After(func() { state.openHeadscaleProfile(p) })
		}
	})
}

func (state *State) declareHeadscalePeers(current headscaleroute.Profile, compact bool) {
	page := &state.headscalePage
	ui.Text(state.hsText("Network nodes", "网络节点")).Bold()
	switch {
	case !headscaleConnected(page.statuses[current].Phase):
		ui.Text(state.hsText("Connect this network to view its nodes.", "连接此网络后可查看节点。")).Color(state.pal.muted)
	case page.nodeNetwork != current:
		ui.Text(state.hsText("Loading nodes", "正在读取节点"))
	case page.nodeError != nil:
		ui.Text(state.hsText("Could not load network nodes.", "无法读取网络节点。"))
	case len(page.nodes) == 0:
		ui.Text(state.hsText("No peers are visible on this network.", "此网络中没有可见的其他节点。"))
	default:
		state.declareHeadscaleNodeList(current, page.nodes, compact)
	}
}

const (
	headscaleNodeWidth    = 150
	headscalePathWidth    = 150
	headscaleLatencyWidth = 184
	headscaleColumnGap    = 12
)

func (state *State) declareHeadscaleNodeList(profile headscaleroute.Profile, nodes []headscaleroute.Node, compact bool) {
	ui.Column().FillWidth().Radius(cornerPx(8)).Border(1, state.pal.line).Clip().Children(func() {
		if !compact {
			ui.Row().FillWidth().Height(34).PadSides(0, 12, 0, 12).Gap(headscaleColumnGap).
				Items(ui.Center).Background(state.pal.surface).Children(func() {
				ui.Text(state.hsText("Node", "节点")).Width(headscaleNodeWidth).Shrink(0).Color(state.pal.muted)
				ui.Text(state.hsText("Addresses", "地址")).Grow(1).Color(state.pal.muted)
				ui.Text(state.hsText("Path", "连接路径")).Width(headscalePathWidth).Shrink(0).Color(state.pal.muted)
				ui.Text(state.hsText("Latency", "延迟")).Width(headscaleLatencyWidth).Shrink(0).Color(state.pal.muted)
			})
		}
		for index, node := range nodes {
			if index > 0 || !compact {
				ui.Divider().Background(state.pal.line)
			}
			if compact {
				ui.Column().FillWidth().Gap(6).Pad(12).Children(func() {
					ui.Row().FillWidth().Gap(12).Items(ui.Start).Children(func() {
						ui.Column().Grow(1).MinWidth(0).Gap(4).Children(func() {
							state.declareHeadscaleNodeName(node)
							state.declareHeadscaleNodePath(node)
						})
						ui.Column().Width(headscaleLatencyWidth).Shrink(0).Children(func() {
							state.declareHeadscaleMeasurement(profile, node)
						})
					})
					state.declareHeadscaleAddresses(node)
				})
				continue
			}
			ui.Row().FillWidth().PadSides(8, 12, 8, 12).Gap(headscaleColumnGap).Items(ui.Center).Children(func() {
				ui.Column().Width(headscaleNodeWidth).Shrink(0).Gap(4).Children(func() {
					state.declareHeadscaleNodeName(node)
				})
				ui.Column().Grow(1).MinWidth(0).Children(func() { state.declareHeadscaleAddresses(node) })
				ui.Column().Width(headscalePathWidth).Shrink(0).Children(func() { state.declareHeadscaleNodePath(node) })
				ui.Column().Width(headscaleLatencyWidth).Shrink(0).Children(func() {
					state.declareHeadscaleMeasurement(profile, node)
				})
			})
		}
	})
}

func (state *State) declareHeadscaleNodeName(node headscaleroute.Node) {
	ui.Text(node.Name).Bold().Ellipsis().EllipsisTooltip(true)
	online, ink := state.hsText("Offline", "离线"), state.pal.muted
	if node.Online {
		online, ink = state.hsText("Online", "在线"), state.pal.success
	}
	ui.Text(online).Color(ink)
}

func (state *State) declareHeadscaleNodePath(node headscaleroute.Node) {
	ink := state.pal.muted
	switch node.Path.Kind {
	case "direct":
		ink = state.pal.success
	case "derp", "peer-relay":
		ink = state.pal.text
	}
	ui.Text(state.headscalePathLabel(node.Path)).Color(ink).Ellipsis().EllipsisTooltip(true)
}

func (state *State) declareHeadscaleAddresses(node headscaleroute.Node) {
	if node.DNSName != "" {
		state.declareHeadscaleCopyRow(node.DNSName, state.hsText("Copy MagicDNS", "复制域名"))
	}
	for _, address := range node.Addresses {
		state.declareHeadscaleCopyRow(address.String(), state.hsText("Copy IP", "复制 IP"))
	}
}

func (state *State) declareHeadscaleCopyRow(value, label string) {
	ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
		ui.Text(value).MinWidth(0).Shrink(1).Ellipsis().EllipsisTooltip(true)
		if ui.Button(label).Icon(lucideIcons[iconCopy]).IconOnly().Ghost().Size(24, 24).Shrink(0).
			Tooltip(label).AccessibleName(label + " " + value).Clicked() {
			ui.After(func() {
				state.writeClipboardText(value, nil, func(err error) {
					state.showActionFailure(label, err, state.hsText("Could not copy to clipboard.", "无法复制到剪贴板。"))
				})
			})
		}
	})
}

func (state *State) headscaleSystemMessage(phase string) string {
	switch phase {
	case "missing":
		if runtime.GOOS == "windows" {
			return state.hsText("Tailscale component missing. Run the Motty installer.", "系统联网组件未安装，请运行 Motty 安装器。")
		}
		return state.hsText("Install the official Tailscale client first.", "请先安装官方 Tailscale 客户端。")
	case "permission-denied":
		if runtime.GOOS == "linux" {
			return state.hsText("Tailscale operator permission is required.", "需要当前用户的 Tailscale 操作员权限。")
		}
		return state.hsText("The current user cannot manage the Tailscale connection.", "当前用户没有管理 Tailscale 连接的权限。")
	default:
		if runtime.GOOS == "darwin" {
			return state.hsText("Open Tailscale and approve its VPN configuration if prompted.", "请打开 Tailscale，并在系统提示时批准 VPN 配置。")
		}
		return state.hsText("The Tailscale service is not ready. Check that it is running and accessible.", "Tailscale 服务尚未就绪，请检查服务是否已启动且当前用户可访问。")
	}
}

func (state *State) leaveHeadscalePage() {
	page := &state.headscalePage
	page.probes.stopAutomatic()
	if page.watchCancel != nil {
		page.watchCancel()
		page.watchCancel = nil
	}
	page.watchSession++
	page.watchRetry = time.Time{}
}

func (state *State) watchHeadscalePage(h *headscaleService, hasProfiles bool) {
	page := &state.headscalePage
	if !hasProfiles {
		if page.watchCancel != nil {
			state.leaveHeadscalePage()
		}
		return
	}
	if page.watchCancel != nil || state.options.Post == nil || time.Now().Before(page.watchRetry) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	page.watchCancel = cancel
	page.watchSession++
	session := page.watchSession
	events := make(chan struct{}, 1)
	go func() {
		h.nodes.WatchChanges(ctx, func() {
			select {
			case events <- struct{}{}:
			default:
			}
		})
		close(events)
	}()
	go func() {
		defer state.options.Post(func() {
			if page.watchSession == session {
				page.watchCancel = nil
				page.watchRetry = time.Now().Add(15 * time.Second)
			}
		})
		for {
			select {
			case <-ctx.Done():
				return
			case _, open := <-events:
				if !open {
					return
				}
			}
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			state.options.Post(func() {
				if page.watchSession != session || state.activeSection != sectionHeadscale {
					return
				}
				if page.refreshing {
					page.refreshPending = true
				} else {
					page.nextRefresh = time.Time{}
					state.invalidateWindow()
				}
			})
		}
	}()
}
