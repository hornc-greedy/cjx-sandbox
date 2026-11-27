// Package firewall runs the per-session Squid proxy that limits where the agent
// can reach on the network.
package firewall

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"

	"github.com/gofrs/flock"
)

// A Session owns one running firewall with its container, network, state
// directory and the lock that marks the owning cjx process as alive.
type Session struct {
	eng          *engine.Engine
	key          sessionKey
	container    string
	network      string // the session network, empty when Squid listens on loopback
	agentNetwork []string
	proxyURL     string
	dir          string
	lock         *flock.Flock
}

// A sessionKey tags a cjx instance with agent, mode and pid. Every name of the
// session derives from it.
type sessionKey string

func newSessionKey(a config.Agent, m config.Mode, pid int) sessionKey {
	return sessionKey(fmt.Sprintf("%s-%s-%d", a.Name, m.Name, pid))
}

// The names of a session's containers and network start with these.
const (
	SquidContainerPrefix = "cjx-firewall-"
	AgentContainerPrefix = "cjx-session-"
	NetworkPrefix        = "cjx-net-"
)

func (k sessionKey) container() string      { return SquidContainerPrefix + string(k) }
func (k sessionKey) agentContainer() string { return AgentContainerPrefix + string(k) }
func (k sessionKey) network() string        { return NetworkPrefix + string(k) }

func (k sessionKey) dir() string {
	return filepath.Join(config.CacheDir(), "firewall", string(k))
}

// AgentContainerName names the agent container so status can count it.
func AgentContainerName(a config.Agent, m config.Mode, pid int) string {
	return newSessionKey(a, m, pid).agentContainer()
}

// Start provisions the Squid container for one run and the way the agent
// reaches it. A mode with local model ports runs on loopback, every other one
// on a session network. A podman machine, as on macOS, reaches the user's
// loopback through its gateway.
func Start(
	ctx context.Context, e *engine.Engine, a config.Agent, m config.Mode, p Policy,
) (*Session, error) {
	return start(ctx, e, a, m, p, runtime.GOOS == "darwin")
}

func start(
	ctx context.Context, e *engine.Engine, a config.Agent, m config.Mode, p Policy,
	viaMachine bool,
) (*Session, error) {
	key := newSessionKey(a, m, os.Getpid())
	PruneDeadSessions(e)

	s := &Session{
		eng:       e,
		key:       key,
		container: key.container(),
		dir:       key.dir(),
	}

	// Bind-mounted, so it needs world-traverse.
	if err := os.MkdirAll(s.dir, 0o755); err != nil { //nolint:gosec
		return nil, err
	}
	if err := writeSessionAllowlist(s.dir, p.Hosts); err != nil {
		return nil, err
	}

	s.lock = flock.New(filepath.Join(s.dir, "owner.lock"))
	locked, err := s.lock.TryLock()
	if err != nil || !locked {
		s.Stop()
		return nil, fmt.Errorf("session %s already locked: %w", s.container, err)
	}

	if len(p.LocalPorts) > 0 {
		err = s.startOnLoopback(ctx, p, viaMachine)
	} else {
		s.network = key.network()
		err = s.startOnNetwork(ctx, p)
	}
	if err != nil {
		s.Stop()
		return nil, err
	}
	return s, nil
}

// startOnNetwork puts the agent and Squid on a session network of their own.
// Under a closed policy the agent has no other way out.
func (s *Session) startOnNetwork(ctx context.Context, p Policy) error {
	// Output keeps the engine's echo of the new network off the terminal.
	if out, err := s.eng.Output(ctx, s.eng.NetworkCreateArgs(s.network, !p.Open)...); err != nil {
		return fmt.Errorf("create network %s: %w\n%s", s.network, err, out)
	}
	// Squid also sits on the default network, where other containers could
	// reach it. It serves the session's subnets alone.
	subnets, err := s.eng.NetworkSubnets(ctx, s.network)
	if err != nil {
		return err
	}
	if err := s.writeConfig(squidConfig(p, clients{subnets: subnets}, DetectUpstreamProxy())); err != nil {
		return err
	}
	secrets, err := containerSecrets(p.Secrets)
	if err != nil {
		return err
	}
	// Squid reaches the upstream on the outbound network and the agent on the
	// session network.
	networks := []string{s.eng.DefaultNetwork(), s.network}
	if err := startFirewallContainer(ctx, s, networks, nil, secrets); err != nil {
		return err
	}
	ip, err := s.eng.InspectIP(ctx, s.container, s.network)
	if err != nil {
		return err
	}
	s.proxyURL = "http://" + net.JoinHostPort(ip, "8080")
	s.agentNetwork = []string{"--network", s.network}
	return nil
}

// startOnLoopback runs Squid in the pasta network mode with its port on the
// host's loopback. The agent gets no network of its own. pasta forwards only
// Squid's port and the model servers' ports from its loopback to the host's.
func (s *Session) startOnLoopback(ctx context.Context, p Policy, viaMachine bool) error {
	c := clients{}
	if viaMachine {
		c.machinePorts = p.LocalPorts
	}
	if err := s.writeConfig(squidConfig(p, c, DetectUpstreamProxy())); err != nil {
		return err
	}
	secrets, err := containerSecrets(p.Secrets)
	if err != nil {
		return err
	}
	password := rand.Text()
	secrets = append(secrets, "CJX_PROXY_AUTH=cjx:"+password)
	publish := []string{"-p", "127.0.0.1::8080"}
	for _, port := range c.machinePorts {
		publish = append(publish, "-p", fmt.Sprintf("127.0.0.1::%d", port))
	}
	if err := startFirewallContainer(ctx, s, []string{"pasta"}, publish, secrets); err != nil {
		return err
	}

	proxyPort, err := s.eng.PublishedPort(ctx, s.container, 8080)
	if err != nil {
		return err
	}
	// Always 127.0.0.1: localhost may resolve to ::1, where nothing listens.
	s.proxyURL = fmt.Sprintf("http://cjx:%s@127.0.0.1:%d", password, proxyPort)
	forwards := []string{"-T", strconv.Itoa(proxyPort)}
	for _, port := range p.LocalPorts {
		target := strconv.Itoa(port)
		if viaMachine {
			hostPort, err := s.eng.PublishedPort(ctx, s.container, port)
			if err != nil {
				return err
			}
			target = fmt.Sprintf("%d:%d", port, hostPort)
		}
		forwards = append(forwards, "-T", target)
	}
	// pasta forwards ::1 to the host's ::1, where a server bound to 127.0.0.1 does
	// not listen. Without IPv6, localhost can only mean 127.0.0.1.
	noIPv6 := "--sysctl=net.ipv6.conf.all.disable_ipv6=1"
	if p.Open {
		// With its tap device pasta would set IPv6 routes the sysctl forbids.
		forwards = append([]string{"-4"}, forwards...)
		s.agentNetwork = []string{"--network", "pasta:" + strings.Join(forwards, ","), noIPv6}
		return nil
	}
	// Without a tap device there is no route to a name server.
	forwards = append([]string{"--splice-only"}, forwards...)
	s.agentNetwork = []string{
		"--network", "pasta:" + strings.Join(forwards, ","), "--dns=none", noIPv6,
	}
	return nil
}

func (s *Session) writeConfig(conf string) error {
	// Bind-mounted for the firewall UID, so it must be world-readable.
	return os.WriteFile(filepath.Join(s.dir, "squid.conf"), []byte(conf), 0o644) //nolint:gosec
}

// Stop tears the session down without the run context, so a cancelled run
// still cleans up. It is best-effort and never masks the run's own error. The
// lock goes last, so no prune takes the session for dead while it stops.
func (s *Session) Stop() {
	s.key.remove(s.eng)
	_ = s.lock.Close()
}

// remove deletes the agent container, the Squid container and the network in
// that order, since the engine refuses to remove a network a container still
// uses.
//
// The state directory goes only when all three are gone, so the next prune
// retries a removal that failed. It reports whether the session is gone.
func (k sessionKey) remove(e *engine.Engine) bool {
	objects := []struct {
		kind engine.Object
		name string
	}{
		{engine.Container, k.agentContainer()},
		{engine.Container, k.container()},
		{engine.Network, k.network()},
	}
	for _, o := range objects {
		e.Remove(o.kind, o.name)
	}
	for _, o := range objects {
		if e.Exists(o.kind, o.name) {
			return false
		}
	}
	_ = os.RemoveAll(k.dir())
	return true
}

// PruneDeadSessions removes the containers, networks and state directories of
// sessions whose owner died. It returns the dead sessions it removed and those
// that kept a container or network.
func PruneDeadSessions(e *engine.Engine) (removed, kept []string) {
	for _, key := range sessionKeys(e) {
		switch {
		case key.ownerAlive():
		case key.remove(e):
			removed = append(removed, string(key))
		default:
			kept = append(kept, string(key))
		}
	}
	return removed, kept
}

// sessionKeys lists every session that left a state directory or an engine
// object behind. A session whose directory is gone still counts, so its
// containers and network do not stay forever.
func sessionKeys(e *engine.Engine) []sessionKey {
	seen := map[sessionKey]bool{}
	// Without the directory only the engine objects tell of sessions.
	entries, _ := os.ReadDir(filepath.Join(config.CacheDir(), "firewall"))
	for _, ent := range entries {
		if ent.IsDir() {
			seen[sessionKey(ent.Name())] = true
		}
	}
	for _, o := range []struct {
		kind   engine.Object
		prefix string
	}{
		{engine.Container, AgentContainerPrefix},
		{engine.Container, SquidContainerPrefix},
		{engine.Network, NetworkPrefix},
	} {
		for _, name := range e.Names(o.kind, o.prefix) {
			seen[sessionKey(strings.TrimPrefix(name, o.prefix))] = true
		}
	}
	return slices.Collect(maps.Keys(seen))
}

// ownerAlive reports whether the cjx process that started the session still
// runs. A lock cjx can take means the owner is gone. Without a state directory
// there is no lock, so the process id in the key decides. A reused id keeps
// the session until that process ends too.
func (k sessionKey) ownerAlive() bool {
	if _, err := os.Stat(k.dir()); errors.Is(err, fs.ErrNotExist) {
		return k.pidRunning()
	}
	l := flock.New(filepath.Join(k.dir(), "owner.lock"))
	defer func() { _ = l.Close() }()
	locked, err := l.TryLock()
	return err != nil || !locked
}

// pidRunning reports whether a process with the id at the end of the key
// exists. Signal 0 checks that without sending anything. EPERM means the
// process exists under another user. A key without an id counts as running,
// since nothing proves its owner dead.
func (k sessionKey) pidRunning() bool {
	i := strings.LastIndexByte(string(k), '-')
	pid, err := strconv.Atoi(string(k)[i+1:])
	if err != nil {
		return true
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// writeSessionAllowlist writes the deduplicated Squid dstdomain list.
func writeSessionAllowlist(dir string, hosts []string) error {
	seen := map[string]bool{}
	var lines []string
	add := func(raw []byte) {
		for ln := range strings.SplitSeq(string(raw), "\n") {
			entry := squidEntry(ln)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			lines = append(lines, entry)
		}
	}
	add([]byte(strings.Join(hosts, "\n")))
	if user, err := os.ReadFile(config.AllowlistPath()); err == nil {
		add(user)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	body := strings.Join(lines, "\n") + "\n"
	// Bind-mounted for the firewall UID, so it must be world-readable.
	return os.WriteFile(filepath.Join(dir, "allowlist"), []byte(body), 0o644) //nolint:gosec
}

// squidEntry converts a line to Squid's dstdomain format, or "" if it names no
// host.
func squidEntry(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	if strings.ContainsRune(line, ':') {
		return ""
	}
	if rest, ok := strings.CutPrefix(line, "*."); ok {
		return "." + rest
	}
	return line
}

// DetectUpstreamProxy returns "host:port" from http(s)_proxy, "" if unset or
// unreachable within a second. The probe rejects a stale .zshrc entry.
func DetectUpstreamProxy() string {
	var raw string
	for _, name := range []string{"https_proxy", "http_proxy", "HTTPS_PROXY", "HTTP_PROXY"} {
		if v := os.Getenv(name); v != "" {
			raw = v
			break
		}
	}
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "8080"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	hostPort := net.JoinHostPort(u.Hostname(), port)
	conn, err := net.DialTimeout("tcp", hostPort, 1*time.Second)
	if err != nil {
		return ""
	}
	_ = conn.Close()
	return hostPort
}

// containerSecrets returns the firewall container's environment, the CA it signs
// host certificates with and the credential lines. Without credentials it
// returns nothing and the firewall opens no tunnel.
func containerSecrets(secrets []Secret) ([]string, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	cert, key, err := EnsureCA()
	if err != nil {
		return nil, fmt.Errorf("firewall CA: %w", err)
	}
	return []string{
		"CJX_CA=" + string(cert) + string(key),
		"CJX_CREDENTIALS=" + credentialLines(secrets),
	}, nil
}

// Squid reports a plain and a TLS-opening port with different words before these.
const squidReady = "HTTP Socket connections at"

// startFirewallContainer blocks until Squid accepts connections, so the agent
// never starts too early.
func startFirewallContainer(
	ctx context.Context, s *Session, networks, publish, secrets []string,
) error {
	args := []string{
		"--tmpfs", "/var/spool/squid",
		"--tmpfs", "/var/log/squid",
		"--tmpfs", "/run:rw,mode=1777",
		"--memory=256m", "--pids-limit=64",
		"-v", s.eng.BindMount(s.dir, "/etc/cjx", "ro"),
	}
	args = append(args, s.eng.SecurityArgs()...)
	args = append(args, s.eng.NoProxyInjectArgs()...)
	args = append(args, publish...)
	args = append(args, image.Firewall)
	if err := s.eng.RunDetached(ctx, s.container, networks, args, secrets); err != nil {
		return err
	}

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for waitCtx.Err() == nil {
		out := s.eng.Logs(waitCtx, s.container, 50)
		if bytes.Contains(out, []byte(squidReady)) {
			return nil
		}
		if !s.eng.IsRunning(s.container) {
			return fmt.Errorf("firewall container exited:\n%s", out)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("firewall not ready within timeout:\n%s", s.eng.Logs(ctx, s.container, 50))
}

// ProxyURL is the address the agent container must send its traffic to.
func (s *Session) ProxyURL() string { return s.proxyURL }

// AgentNetworkArgs are the run flags that give the agent container its way to
// the proxy.
func (s *Session) AgentNetworkArgs() []string { return s.agentNetwork }
