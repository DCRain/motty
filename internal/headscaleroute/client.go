package headscaleroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

type Profile struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Control   string `json:"control"`
	Hostname  string `json:"hostname"`
	AutoStart bool   `json:"auto_start,omitempty"`
}

type Status struct {
	Phase   string
	AuthURL string
}

type clientStatus struct {
	BackendState string
	AuthURL      string
	TailscaleIPs []netip.Addr
	Peer         map[string]peer
}

type peer struct {
	HostName     string
	DNSName      string
	TailscaleIPs []netip.Addr
	Online       bool
	Active       bool
	CurAddr      string
	Relay        string
	PeerRelay    string
}

type Node struct {
	Name      string       `json:"name"`
	DNSName   string       `json:"dns_name"`
	Addresses []netip.Addr `json:"addresses"`
	Online    bool         `json:"online"`
	Path      Path         `json:"path"`
}

type preferences struct {
	ControlURL  string
	LoggedOut   bool
	CorpDNS     bool
	WantRunning bool
	ForceDaemon bool
}

// Manager controls the single system Tailscale service. Joining and leaving
// that network affect the host as a whole, independently of Motty's lifetime.
type Manager struct {
	dir    string
	binary string
	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	pending      string
	last         map[string]Status
	closed       bool
	jobs         sync.WaitGroup
	measureSlots chan struct{}
}

func New(dir string) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{dir: dir, binary: systemClient(runtime.GOOS), ctx: ctx, cancel: cancel, last: make(map[string]Status), measureSlots: make(chan struct{}, ProbeConcurrency)}
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.jobs.Wait()
}

func (m *Manager) Connect(p Profile, authKey string) {
	m.start(p, authKey, false)
}

func (m *Manager) AutoConnect(p Profile) {
	m.start(p, "", true)
}

func (m *Manager) start(p Profile, authKey string, automatic bool) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if m.pending != "" {
		if m.pending != p.ID {
			m.last[p.ID] = Status{Phase: "busy"}
		}
		m.mu.Unlock()
		return
	}
	m.pending = p.ID
	m.last[p.ID] = Status{Phase: "connecting"}
	m.jobs.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.jobs.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
		defer cancel()
		phase := m.connect(ctx, p, authKey, automatic)
		m.mu.Lock()
		if phase == "failed" && m.last[p.ID].Phase == "authorizing" {
			phase = "needs-login"
		}
		m.last[p.ID] = Status{Phase: phase}
		m.pending = ""
		m.mu.Unlock()
	}()
}

func (m *Manager) command(ctx context.Context, arguments ...string) *exec.Cmd {
	binary := m.clientPath()
	if runtime.GOOS == "darwin" && binary == macBundledClient {
		arguments = append([]string{"--socket=" + macBundledSocket}, arguments...)
	}
	command := exec.CommandContext(ctx, binary, arguments...)
	if runtime.GOOS == "darwin" {
		command.Env = append(command.Environ(), "TAILSCALE_BE_CLI=1")
	}
	hideConsole(command)
	return command
}

func (m *Manager) query(ctx context.Context, result any, args ...string) error {
	data, err := m.command(ctx, args...).Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func sameControl(left, right string) bool {
	return strings.TrimRight(left, "/") == strings.TrimRight(right, "/")
}

func connectArgs(p Profile, current preferences, state string, automatic, unattended bool) ([]string, string) {
	same := sameControl(current.ControlURL, p.Control)
	if !same && (state == "Running" || current.WantRunning && state == "Starting") {
		return nil, "conflict"
	}
	if automatic && (!same || current.LoggedOut) {
		return nil, "needs-login"
	}
	if same && state == "Running" {
		if current.CorpDNS && (!unattended || current.ForceDaemon) {
			return nil, "connected"
		}
		return connectionFlags([]string{"set"}, unattended), "connected"
	}
	if same && !current.LoggedOut && state != "NeedsLogin" &&
		(state != "NoState" || unattended && current.ForceDaemon) {
		return []string{"up"}, "connected"
	}
	return connectionFlags([]string{"login", "--login-server=" + p.Control, "--hostname=" + p.Hostname}, unattended), "connected"
}

func (m *Manager) connect(ctx context.Context, p Profile, authKey string, automatic bool) string {
	if info, err := os.Stat(m.clientPath()); err != nil || info.IsDir() {
		return "missing"
	}
	var prefs preferences
	var status clientStatus
	if m.query(ctx, &prefs, "debug", "prefs") != nil || m.query(ctx, &status, "status", "--json") != nil {
		return "service-unavailable"
	}
	if authKey == "" && sameControl(prefs.ControlURL, p.Control) && authURL(status.AuthURL) != "" {
		return "needs-login"
	}
	args, phase := connectArgs(p, prefs, status.BackendState, automatic, runtime.GOOS == "windows")
	if len(args) == 0 {
		return phase
	}
	if authKey != "" && args[0] == "login" {
		file, cleanup, err := m.keyFile(authKey)
		if err != nil {
			return "failed"
		}
		defer cleanup()
		args = append(args, "--auth-key=file:"+file)
	}
	if args[0] == "set" {
		if err := m.runConnectionCommand(ctx, args); err != nil {
			return connectionErrorPhase(err)
		}
		return phase
	}
	return m.waitForConnection(ctx, p, args, authKey == "" && !automatic && args[0] == "login")
}

func (m *Manager) waitForConnection(ctx context.Context, p Profile, args []string, retryLogin bool) string {
	commandCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := func() <-chan error {
		result := make(chan error, 1)
		go func() { result <- m.runConnectionCommand(commandCtx, args) }()
		return result
	}
	done := start()
	var retryAfter time.Time
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	state := ""
	for {
		select {
		case err := <-done:
			done = nil
			if err != nil {
				return connectionErrorPhase(err)
			}
			retryAfter = time.Now().Add(8 * time.Second)
		case <-ctx.Done():
			if state == "NoState" || state == "Starting" {
				return "service-starting"
			}
			return "failed"
		case <-tick.C:
			var status clientStatus
			query, stop := context.WithTimeout(ctx, 3*time.Second)
			err := m.query(query, &status, "status", "--json")
			stop()
			if err != nil {
				continue
			}
			state = status.BackendState
			if state == "Running" && done == nil {
				var prefs preferences
				if m.query(ctx, &prefs, "debug", "prefs") != nil || !sameControl(prefs.ControlURL, p.Control) {
					return "conflict"
				}
				if !prefs.CorpDNS || runtime.GOOS == "windows" && !prefs.ForceDaemon {
					if err := m.runConnectionCommand(ctx, connectionFlags([]string{"set"}, runtime.GOOS == "windows")); err != nil {
						return connectionErrorPhase(err)
					}
				}
				return "connected"
			}
			if link := authURL(status.AuthURL); link != "" {
				m.mu.Lock()
				m.last[p.ID] = Status{Phase: "authorizing", AuthURL: link}
				m.mu.Unlock()
				retryLogin = false
			} else if retryLogin && done == nil && state == "NoState" && time.Now().After(retryAfter) {
				// Some clean installations accept the first command before
				// the user frontend finishes attaching to the service.
				done = start()
				retryLogin = false
			}
		}
	}
}

func authURL(value string) string {
	link, err := url.Parse(value)
	if err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil {
		return link.String()
	}
	return ""
}

func (m *Manager) keyFile(key string) (string, func(), error) {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", nil, err
	}
	file, err := os.CreateTemp(m.dir, ".registration-key-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(file.Name()) }
	_, err = file.WriteString(key)
	if err := errors.Join(err, file.Close()); err != nil {
		cleanup()
		return "", nil, err
	}
	return file.Name(), cleanup, nil
}

func (m *Manager) Disconnect(p Profile) {
	m.mu.Lock()
	if m.closed || m.pending != "" {
		m.mu.Unlock()
		return
	}
	m.pending = p.ID
	m.last[p.ID] = Status{Phase: "disconnecting"}
	m.jobs.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.jobs.Done()
		ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
		defer cancel()
		var prefs preferences
		result := "disconnected"
		if m.query(ctx, &prefs, "debug", "prefs") != nil {
			result = "failed"
		} else if sameControl(prefs.ControlURL, p.Control) {
			if err := m.runConnectionCommand(ctx, []string{"down"}); err != nil {
				result = connectionErrorPhase(err)
			}
		}
		m.mu.Lock()
		m.last[p.ID] = Status{Phase: result}
		m.pending = ""
		m.mu.Unlock()
	}()
}

func (m *Manager) Status(ctx context.Context, p Profile) Status {
	m.mu.Lock()
	last, pending := m.last[p.ID], m.pending
	m.mu.Unlock()
	if pending == p.ID {
		return last
	}
	if info, err := os.Stat(m.clientPath()); err != nil || info.IsDir() {
		return Status{Phase: "missing"}
	}
	var prefs preferences
	var status clientStatus
	if m.query(ctx, &prefs, "debug", "prefs") != nil || m.query(ctx, &status, "status", "--json") != nil {
		return Status{Phase: "service-unavailable"}
	}
	if !sameControl(prefs.ControlURL, p.Control) {
		if status.BackendState == "Running" {
			return Status{Phase: "conflict"}
		}
		return Status{Phase: "disconnected"}
	}
	if status.BackendState == "Running" && prefs.CorpDNS && (runtime.GOOS != "windows" || prefs.ForceDaemon) {
		return Status{Phase: "connected"}
	}
	if status.BackendState == "Running" {
		if prefs.CorpDNS {
			return Status{Phase: "unattended-disabled"}
		}
		return Status{Phase: "dns-disabled"}
	}
	if link := authURL(status.AuthURL); link != "" {
		return Status{Phase: "authorizing", AuthURL: link}
	}
	if last.Phase == "failed" || last.Phase == "needs-login" || last.Phase == "service-starting" || last.Phase == "frontend-failed" || last.Phase == "permission-denied" {
		return last
	}
	switch status.BackendState {
	case "Starting":
		return Status{Phase: "connecting"}
	case "NeedsLogin", "NeedsMachineAuth":
		return Status{Phase: "needs-login"}
	default:
		return Status{Phase: "disconnected"}
	}
}

func (m *Manager) Nodes(ctx context.Context, p Profile) ([]Node, error) {
	var prefs preferences
	var status clientStatus
	if m.query(ctx, &prefs, "debug", "prefs") != nil || m.query(ctx, &status, "status", "--json") != nil ||
		!sameControl(prefs.ControlURL, p.Control) || status.BackendState != "Running" {
		return nil, errors.New("the selected Headscale network is not connected")
	}
	nodes := make([]Node, 0, len(status.Peer))
	for _, item := range status.Peer {
		nodes = append(nodes, Node{Name: item.HostName, DNSName: strings.TrimSuffix(item.DNSName, "."),
			Addresses: item.TailscaleIPs, Online: item.Online, Path: item.path()})
	}
	slices.SortFunc(nodes, func(a, b Node) int {
		if order := strings.Compare(a.DNSName, b.DNSName); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return nodes, nil
}

func (m *Manager) Dial(ctx context.Context, p Profile, address string) (net.Conn, error) {
	var prefs preferences
	var status clientStatus
	if m.query(ctx, &prefs, "debug", "prefs") != nil || m.query(ctx, &status, "status", "--json") != nil ||
		!sameControl(prefs.ControlURL, p.Control) || status.BackendState != "Running" || !prefs.CorpDNS {
		return nil, errors.New("the selected system Headscale network is not connected with DNS enabled")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, address := range addresses {
		for _, peer := range status.Peer {
			for _, candidate := range peer.TailscaleIPs {
				if candidate == address.Unmap() {
					for _, local := range status.TailscaleIPs {
						if local.Is4() == candidate.Is4() {
							dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(local.AsSlice())}}
							return dialer.DialContext(ctx, "tcp", net.JoinHostPort(candidate.String(), port))
						}
					}
				}
			}
		}
	}
	return nil, fmt.Errorf("%q does not resolve to a peer on the selected Headscale network", host)
}
