package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/vivaui/viva/ui"
	"motty/internal/headscaleroute"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
)

type headscaleService struct {
	mu       sync.Mutex
	path     string
	profiles []headscaleroute.Profile
	nodes    *headscaleroute.Manager
	loadErr  error
}

var desktopHeadscale *headscaleService

func StartHeadscale(directory string) func() {
	if directory == "" || (runtime.GOOS != "windows" && runtime.GOOS != "darwin" && runtime.GOOS != "linux") {
		return func() {}
	}
	root := filepath.Join(directory, "headscale")
	h := &headscaleService{path: filepath.Join(root, "profiles.json"), nodes: headscaleroute.New(root)}
	content, err := os.ReadFile(h.path)
	if err == nil {
		h.loadErr = json.Unmarshal(content, &h.profiles)
	} else if !errors.Is(err, os.ErrNotExist) {
		h.loadErr = err
	}
	desktopHeadscale = h
	if h.loadErr == nil {
		for _, p := range h.profiles {
			if p.AutoStart {
				h.nodes.AutoConnect(p)
				break
			}
		}
	}
	return h.nodes.Close
}

func (h *headscaleService) list() []headscaleroute.Profile {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.profiles)
}

func (h *headscaleService) put(p headscaleroute.Profile, remove bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loadErr != nil {
		return errors.New("Headscale profiles could not be loaded")
	}
	profiles := slices.Clone(h.profiles)
	index := slices.IndexFunc(profiles, func(saved headscaleroute.Profile) bool { return saved.ID == p.ID })
	switch {
	case remove && index >= 0:
		profiles = slices.Delete(profiles, index, index+1)
	case remove:
		return nil
	case index >= 0:
		profiles[index] = p
	default:
		profiles = append(profiles, p)
	}
	if !remove && p.AutoStart {
		for i := range profiles {
			if profiles[i].ID != p.ID {
				profiles[i].AutoStart = false
			}
		}
	}
	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(h.path), "profiles-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(data)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), h.path); err != nil {
		return err
	}
	h.profiles = profiles
	return nil
}

func (h *headscaleService) dial(ctx context.Context, id, address string) (net.Conn, error) {
	for _, p := range h.list() {
		if p.ID == id {
			return h.nodes.Dial(ctx, p, address)
		}
	}
	return nil, errors.New("the selected Headscale network is unavailable")
}

func headscaleRoute(config *sshconn.Config, route *connectionRoute, host, proxyHost Host, env connectEnv, chain []Host) {
	id := host.HeadscaleID
	for _, hop := range chain {
		if hop.HeadscaleID != "" && id == "" {
			id = hop.HeadscaleID
		}
	}
	if id == "" {
		return
	}
	route.proxyKey = "headscale:" + id
	config.DialNetwork = func(ctx context.Context, address string) (net.Conn, error) {
		if env.HeadscaleDial == nil {
			return nil, errors.New("the selected Headscale network is unavailable in this Motty session")
		}
		if len(chain) > 0 || host.Protocol != protocolSSH && host.Protocol != protocolSFTP ||
			host.Terminal != terminalSSH || host.CatalogID != proxyHost.CatalogID ||
			config.Proxy != nil && config.Proxy.Kind != sshconn.ProxyNone {
			return nil, errors.New("the selected Headscale network requires a direct SSH or SFTP host without a jump or outbound proxy")
		}
		return env.HeadscaleDial(ctx, id, address)
	}
}

func (state *State) hsText(en, zh string) string {
	if state.language == i18n.Chinese || state.language == i18n.TraditionalChinese {
		return zh
	}
	return en
}

var headscaleHostname = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func headscaleKeyName(p headscaleroute.Profile) string {
	scope := sha256.Sum256([]byte(strings.TrimRight(p.Control, "/")))
	return "headscale:" + p.ID + ":" + hex.EncodeToString(scope[:])
}

func (state *State) headscaleSavedKey(p headscaleroute.Profile) (string, error) {
	if state.secrets.vault == nil {
		return "", nil
	}
	key, _, err := state.secrets.vault.Get(headscaleKeyName(p))
	return key, err
}

func (state *State) connectHeadscaleProfile(p headscaleroute.Profile) {
	key, err := state.headscaleSavedKey(p)
	if err != nil {
		state.showActionInfo("Headscale", state.hsText("The saved authorization key is unavailable.", "无法读取已保存的预授权密钥。"))
		return
	}
	desktopHeadscale.nodes.Connect(p, key)
	state.headscalePage.selectNetwork(p.ID)
}

func (state *State) openHeadscaleProfile(p headscaleroute.Profile) {
	h := desktopHeadscale
	if h == nil {
		return
	}
	form := state.openForm(formDialog{
		title: "Headscale", submit: state.hsText("Save", "保存"),
		checkLabel: state.hsText("Connect when Motty starts", "随 Motty 启动时连接"), checked: p.AutoStart,
		run: func(state *State, form *formDialog) string {
			p.Label, p.Control, p.Hostname = strings.TrimSpace(form.value(0)), strings.TrimRight(strings.TrimSpace(form.value(1)), "/"), strings.TrimSpace(form.value(2))
			server, err := url.Parse(p.Control)
			if err != nil || server.Scheme != "https" || server.Hostname() == "" || server.User != nil ||
				server.RawQuery != "" || server.ForceQuery || server.Fragment != "" || p.Label == "" || !headscaleHostname.MatchString(p.Hostname) {
				return state.hsText("Enter a name, an HTTPS control URL and a valid device hostname.", "请输入名称、HTTPS 控制服务器地址和有效的设备名。")
			}
			if p.ID == "" {
				var id [16]byte
				_, _ = rand.Read(id[:])
				p.ID = hex.EncodeToString(id[:])
			}
			p.AutoStart = form.checked
			key := strings.TrimSpace(form.value(3))
			if key != "" {
				if state.secrets.vault == nil || state.secrets.vault.Set(headscaleKeyName(p), key) != nil {
					return state.hsText("Could not save the authorization key in the local vault.", "无法将预授权密钥保存到本机凭据库。")
				}
			}
			if err := h.put(p, false); err != nil {
				return err.Error()
			}
			form.set(3, "")
			state.headscalePage.selectNetwork(p.ID)
			return ""
		},
	}, formField{label: state.hsText("Name", "名称")},
		formField{label: state.hsText("Control server", "控制服务器"), placeholder: "https://headscale.example.org"},
		formField{label: state.hsText("Device name", "设备名"), placeholder: "motty"},
		formField{label: state.hsText("Pre-authentication key", "预授权密钥"),
			placeholder: state.hsText("Leave blank to keep the saved key", "留空则保留已保存的密钥"), secure: true})
	form.set(0, p.Label)
	form.set(1, p.Control)
	form.set(2, p.Hostname)
	if p.ID != "" {
		form.backLabel = state.hsText("Remove network", "删除网络")
		form.back = func(state *State, _ *formDialog) {
			state.openForm(formDialog{
				title:       state.hsText("Remove Headscale network", "删除 Headscale 网络"),
				description: state.hsText("Hosts assigned to this network will require another network selection.", "使用此网络的主机需要重新选择网络。"),
				submit:      state.hsText("Remove", "删除"), danger: true,
				run: func(state *State, _ *formDialog) string {
					if err := h.put(p, true); err != nil {
						return err.Error()
					}
					if state.secrets.vault != nil {
						_ = state.secrets.vault.Delete(headscaleKeyName(p))
					}
					state.headscalePage.selectNetwork("")
					return ""
				},
			})
		}
	}
}

func (state *State) declareHeadscaleHostChoice() {
	h := desktopHeadscale
	if h == nil || state.elevated || state.editor.protocol != protocolSFTP &&
		(state.editor.protocol != protocolSSH || state.editor.terminal != terminalSSH) {
		return
	}
	profiles := h.list()
	if len(profiles) == 0 && state.editor.headscaleID == "" {
		return
	}
	label := "Headscale"
	for _, p := range profiles {
		if p.ID == state.editor.headscaleID {
			label = p.Label
			break
		}
	}
	if ui.Button(label).XSmall().Outline().Shrink(0).Clicked() {
		ui.After(func() { state.chooseHeadscaleHostProfile(profiles) })
	}
}

func (state *State) chooseHeadscaleHostProfile(profiles []headscaleroute.Profile) {
	previous := state.modal
	direct := state.hsText("Default network", "默认网络")
	choices := []string{direct}
	ids := map[string]string{direct: ""}
	selected := direct
	for _, p := range profiles {
		label := p.Label + " [" + p.Hostname + "]"
		if _, exists := ids[label]; exists {
			label += " " + p.ID
		}
		choices = append(choices, label)
		ids[label] = p.ID
		if p.ID == state.editor.headscaleID {
			selected = label
		}
	}
	form := state.openForm(formDialog{
		title: "Headscale", submit: state.hsText("Select", "选用"),
		cancel: func(state *State) { state.modal = previous },
		run: func(state *State, form *formDialog) string {
			id, ok := ids[form.value(0)]
			if !ok {
				return state.hsText("Select a network from the list.", "请从列表中选择一个网络。")
			}
			state.editor.headscaleID = id
			state.modal = previous
			return ""
		},
	}, formField{label: state.hsText("Network", "网络"), choices: choices})
	form.set(0, selected)
}
