package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/headscaleroute"
)

const (
	headscaleNetworks   = "headscale_networks"
	headscaleStatusTool = "headscale_status"
	headscaleNodesTool  = "headscale_nodes"
	headscaleConnect    = "headscale_connect"
	headscaleDisconnect = "headscale_disconnect"
)

func headscaleTools(write bool) []tools.Spec {
	if desktopHeadscale == nil {
		return nil
	}
	const empty = `{"type":"object","additionalProperties":false}`
	const target = `{"type":"object","properties":{"network_id":{"type":"string"}},"required":["network_id"],"additionalProperties":false}`
	result := []tools.Spec{
		{Name: headscaleNetworks, Kind: tools.Read, Schema: json.RawMessage(empty), Description: "List saved Headscale networks and their IDs."},
		{Name: headscaleStatusTool, Kind: tools.Read, Schema: json.RawMessage(target), Description: "Read system Headscale connection status, without authorization credentials."},
		{Name: headscaleNodesTool, Kind: tools.Read, Schema: json.RawMessage(target), Description: "List peer names, addresses, DNS names and online status on a connected network."},
	}
	if write {
		result = append(result,
			tools.Spec{Name: headscaleConnect, Kind: tools.Write, Schema: json.RawMessage(target), Description: "Request connection to a saved Headscale network using saved authorization. Affects system networking."},
			tools.Spec{Name: headscaleDisconnect, Kind: tools.Write, Schema: json.RawMessage(target), Description: "Request disconnection of the selected system Headscale network. Affects system networking."})
	}
	return result
}

func isHeadscaleTool(name string) bool {
	switch name {
	case headscaleNetworks, headscaleStatusTool, headscaleNodesTool, headscaleConnect, headscaleDisconnect:
		return true
	}
	return false
}

func (hub *AIHub) runHeadscaleTool(ctx context.Context, name string, raw []byte) gate.Result {
	window, _, err := hub.resolve(ctx, "")
	if err != nil {
		return gate.Result{Text: "No Motty window is available", IsError: true}
	}
	hub.mu.Lock()
	write := hub.mode == gate.ModeAllowAll
	hub.mu.Unlock()
	return window.state.runHeadscaleTool(ctx, name, raw, write, nil)
}

func (state *State) runHeadscaleTool(ctx context.Context, name string, raw []byte, write bool, approve gate.Approver) gate.Result {
	h := desktopHeadscale
	denied := gate.Result{Text: "Headscale tool is unavailable or not authorized", IsError: true, Denied: true}
	if h == nil || !isHeadscaleTool(name) {
		return denied
	}
	var args struct {
		ID string `json:"network_id"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil || decoder.Decode(new(any)) != io.EOF || name != headscaleNetworks && args.ID == "" {
		return gate.Result{Text: "Invalid Headscale tool arguments", IsError: true}
	}
	profiles, err := aiCall(state, ctx, func() ([]headscaleroute.Profile, error) {
		if state.elevated || state.appAccessBlocked() {
			return nil, errors.New("Headscale profile unavailable")
		}
		return h.list(), nil
	})
	if err != nil {
		return denied
	}
	if name == headscaleNetworks {
		networks := make([]map[string]string, 0, len(profiles))
		for _, p := range profiles {
			networks = append(networks, map[string]string{"network_id": p.ID, "name": p.Label})
		}
		return storageAgentJSON(map[string]any{"networks": networks})
	}
	for _, p := range profiles {
		if p.ID != args.ID {
			continue
		}
		switch name {
		case headscaleStatusTool:
			return storageAgentJSON(map[string]string{"status": h.nodes.Status(ctx, p).Phase})
		case headscaleNodesTool:
			nodes, err := h.nodes.Nodes(ctx, p)
			if err != nil {
				return gate.Result{Text: "The selected Headscale network is not connected", IsError: true}
			}
			if len(nodes) > 100 {
				return storageAgentJSON(map[string]any{"nodes": nodes[:100], "truncated": true, "total": len(nodes)})
			}
			return storageAgentJSON(map[string]any{"nodes": nodes})
		default:
			if !write {
				return denied
			}
			if approve != nil {
				ok, _, err := approve(ctx, gate.Request{Tool: name, Kind: tools.Write, SessionLabel: p.Label,
					Summary: "Change the system Headscale network", Assessment: risk.Assessment{Level: risk.High}})
				if err != nil || !ok {
					return denied
				}
			}
			_, err := aiCall(state, ctx, func() (bool, error) {
				for _, current := range h.list() {
					if current.ID != p.ID || current.Control != p.Control {
						continue
					}
					if name == headscaleDisconnect {
						h.nodes.Disconnect(current)
						return true, nil
					}
					var key string
					if state.secrets.vault != nil {
						key, _, _ = state.secrets.vault.GetIfKeyLoaded(headscaleKeyName(current))
					}
					h.nodes.Connect(current, key)
					return true, nil
				}
				return false, errors.New("Headscale configuration changed")
			})
			if err != nil {
				return denied
			}
			return storageAgentJSON(map[string]string{"status": "requested"})
		}
	}
	return denied
}
