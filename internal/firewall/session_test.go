package firewall

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

func TestMain(m *testing.M) { enginetest.Main(m) }

// Start provisions the private network, the Squid container and the state
// directory, and waits for Squid to say it is listening.
func TestStart(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "network create=>ok"+
		";network inspect=>10.89.0.0/24 "+
		";run -d=>ok"+
		";logs=>Accepting HTTP Socket connections at conn13 local=[::]:8080"+
		";inspect --format=>10.89.0.7")
	a, m := config.Agent{Name: "claude"}, config.Mode{Name: "sub"}
	s, err := Start(t.Context(), podmanEngine(t), a, m, Policy{Hosts: []string{"api.anthropic.com"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	if s.ProxyURL() != "http://10.89.0.7:8080" {
		t.Errorf("proxy address: %q", s.ProxyURL())
	}
	if args := s.AgentNetworkArgs(); len(args) != 2 || !strings.HasPrefix(args[1], "cjx-net-") {
		t.Errorf("agent network: %q", args)
	}
	if !c.Got("network create --internal --disable-dns cjx-net-") {
		t.Errorf("session network not sealed: %v", c.All())
	}
	for _, call := range c.All() {
		if strings.HasPrefix(call, "run -d") && !strings.Contains(call, "--network podman") {
			t.Errorf("Squid cannot reach the upstream: %s", call)
		}
	}
}

// A Squid that dies during startup must be reported with its log, not waited
// out until the timeout.
func TestStartReportsAnExitedFirewall(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	enginetest.Fake(t, "network create=>ok"+
		";network inspect=>10.89.0.0/24"+
		";run -d=>ok"+
		";logs=>squid: ERROR: bad allowlist"+
		";ps -q=>|"+
		";network exists=>ok;network rm=>ok;container exists=>|")
	a, m := config.Agent{Name: "claude"}, config.Mode{Name: "sub"}
	_, err := Start(t.Context(), podmanEngine(t), a, m, Policy{})
	if err == nil {
		t.Fatal("a firewall that exited was accepted")
	}
	if !strings.Contains(err.Error(), "bad allowlist") {
		t.Errorf("the log is missing from the error: %v", err)
	}
}

// An open policy gives the session a network of its own with a route out, so
// the agent reaches the internet directly and Squid still serves it alone.
func TestStartOpen(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "network create=>ok"+
		";network inspect=>10.89.3.0/24 fd00::/64"+
		";run -d=>ok"+
		";logs=>Accepting HTTP Socket connections at conn13"+
		";inspect --format=>10.89.3.2")
	a, m := config.Agent{Name: "claude"}, config.Mode{Name: "sub"}
	s, err := Start(t.Context(), podmanEngine(t), a, m, Policy{Open: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	if !c.Got("network create cjx-net-") {
		t.Errorf("open session network is sealed or missing: %v", c.All())
	}
	conf, err := os.ReadFile(filepath.Join(s.dir, "squid.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "acl session src 10.89.3.0/24 fd00::/64\n") {
		t.Errorf("Squid serves more than the session network:\n%s", conf)
	}
}

// A credential reaches Squid through the environment only. Neither the command
// line nor the session directory, which other users can read, holds it.
func TestStartKeepsSecretsOffDisk(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "network create=>ok"+
		";network inspect=>10.89.0.0/24"+
		";run -d=>ok"+
		";logs=>Accepting SSL bumped HTTP Socket connections at conn13"+
		";inspect --format=>10.89.0.7")
	a, m := config.Agent{Name: "claude"}, config.Mode{Name: "sub"}
	secret := Secret{
		Hosts: []string{"api.anthropic.com"}, Header: "Authorization", Format: "Bearer %s", Value: "sk-secret",
	}
	s, err := Start(t.Context(), podmanEngine(t), a, m, Policy{Secrets: []Secret{secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	if !c.Got("run -d") {
		t.Fatalf("no firewall started: %v", c.All())
	}
	for _, call := range c.All() {
		if strings.Contains(call, "sk-secret") || strings.Contains(call, "PRIVATE KEY") {
			t.Errorf("a secret reached the command line: %s", call)
		}
		if strings.HasPrefix(call, "run -d") &&
			(!strings.Contains(call, "-e CJX_CA") || !strings.Contains(call, "-e CJX_CREDENTIALS")) {
			t.Errorf("the firewall gets no CA or credentials: %s", call)
		}
	}
	err = filepath.WalkDir(s.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && (strings.Contains(string(b), "sk-secret") ||
			strings.Contains(string(b), "PRIVATE KEY")) {
			t.Errorf("%s holds a secret", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// With local model ports Squid listens on loopback, and the agent has no network
// of its own. pasta forwards only Squid's port and the model server's.
func TestStartOnLoopback(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "run -d=>ok"+
		";logs=>Accepting HTTP Socket connections at conn13"+
		";port=>127.0.0.1:41929")
	a, m := config.Agent{Name: "opencode"}, config.Mode{Name: "Local"}
	s, err := start(t.Context(), podmanEngine(t), a, m, Policy{LocalPorts: []int{11434}}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	want := []string{
		"--network", "pasta:--splice-only,-T,41929,-T,11434", "--dns=none",
		"--sysctl=net.ipv6.conf.all.disable_ipv6=1",
	}
	if got := s.AgentNetworkArgs(); !slices.Equal(got, want) {
		t.Errorf("agent network = %q, want %q", got, want)
	}
	if !strings.HasPrefix(s.ProxyURL(), "http://cjx:") ||
		!strings.HasSuffix(s.ProxyURL(), "@127.0.0.1:41929") {
		t.Errorf("proxy URL: %q", s.ProxyURL())
	}
	if c.Got("network create") {
		t.Errorf("a loopback session made a network: %v", c.All())
	}
	for _, call := range c.All() {
		if strings.HasPrefix(call, "run -d") &&
			(!strings.Contains(call, "--network pasta") ||
				!strings.Contains(call, "-p 127.0.0.1::8080") ||
				!strings.Contains(call, "-e CJX_PROXY_AUTH ")) {
			t.Errorf("Squid not on pasta with a loopback port and a password: %s", call)
		}
	}
}

// In a podman machine the model server sits on the user's loopback outside the
// VM, so Squid passes it on and the agent's port leads to Squid.
func TestStartOnLoopbackViaMachine(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "run -d=>ok"+
		";logs=>Accepting HTTP Socket connections at conn13"+
		";port cjx-firewall-opencode-Local-"+strconv.Itoa(os.Getpid())+
		" 11434/tcp=>127.0.0.1:40001"+
		";port=>127.0.0.1:41929")
	a, m := config.Agent{Name: "opencode"}, config.Mode{Name: "Local"}
	p := Policy{LocalPorts: []int{11434}, Open: true}
	s, err := start(t.Context(), podmanEngine(t), a, m, p, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	want := []string{
		"--network", "pasta:-4,-T,41929,-T,11434:40001", "--sysctl=net.ipv6.conf.all.disable_ipv6=1",
	}
	if got := s.AgentNetworkArgs(); !slices.Equal(got, want) {
		t.Errorf("agent network = %q, want %q", got, want)
	}
	if !c.Got("run -d") || !slices.ContainsFunc(c.All(), func(call string) bool {
		return strings.Contains(call, "-p 127.0.0.1::11434")
	}) {
		t.Errorf("the model port is not published: %v", c.All())
	}
	conf, err := os.ReadFile(filepath.Join(s.dir, "squid.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "cache_peer host.containers.internal parent 11434") {
		t.Errorf("Squid does not pass the model server on:\n%s", conf)
	}
}

// The engine refuses to remove a network a container still uses, so a dead
// session goes agent container first and network last.
func TestPruneRemovesTheContainersBeforeTheNetwork(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c := enginetest.Fake(t, "container exists=>ok;network exists=>ok")
	if err := os.MkdirAll(sessionKey("claude-subscription-43").dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	PruneDeadSessions(podmanEngine(t))

	var removals []string
	for _, call := range c.All() {
		if strings.Contains(call, " rm ") {
			removals = append(removals, call)
		}
	}
	want := []string{
		"container rm -f -t 1 cjx-session-claude-subscription-43",
		"container rm -f -t 1 cjx-firewall-claude-subscription-43",
		"network rm cjx-net-claude-subscription-43",
	}
	if !slices.Equal(removals, want) {
		t.Errorf("removals = %q, want %q", removals, want)
	}
}

// A network the engine kept keeps the state directory too, so the next prune
// finds the session again and retries.
func TestPruneKeepsTheDirectoryOfAFailedRemoval(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	enginetest.Fake(t, "container exists=>;network exists=>ok;network rm=>")
	dir := sessionKey("claude-subscription-43").dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	removed, kept := PruneDeadSessions(podmanEngine(t))
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the session directory went away while its network stayed: %v", err)
	}
	if len(removed) != 0 || !slices.Equal(kept, []string{"claude-subscription-43"}) {
		t.Errorf("removed = %q, kept = %q, want the session kept", removed, kept)
	}
}

// Once every object of a dead session is gone, its state directory goes too.
func TestPruneDeletesTheDirectoryWhenAllIsGone(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	enginetest.Fake(t, "container exists=>;network exists=>")
	dir := sessionKey("claude-subscription-43").dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	PruneDeadSessions(podmanEngine(t))
	if _, err := os.Stat(dir); err == nil {
		t.Error("the directory of a removed session was left behind")
	}
}

// A network whose state directory is already gone still belongs to a dead
// session once no process has the id in its name.
func TestPruneRemovesANetworkWithoutADirectory(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	network := "cjx-net-claude-subscription-" + strconv.Itoa(exited.Process.Pid)
	c := enginetest.Fake(t, "network ls=>"+network+";container exists=>;network exists=>ok")
	PruneDeadSessions(podmanEngine(t))
	if !c.Got("network rm " + network) {
		t.Errorf("the network of a dead session stayed: %v", c.All())
	}
}

// Without a state directory a running process with the id in the name keeps the
// session, since its owner may keep state elsewhere.
func TestPruneKeepsANetworkOfARunningProcess(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	network := "cjx-net-claude-subscription-" + strconv.Itoa(os.Getpid())
	c := enginetest.Fake(t, "network ls=>"+network)
	PruneDeadSessions(podmanEngine(t))
	if c.Got("network rm") {
		t.Errorf("a session whose process runs was removed: %v", c.All())
	}
}

func podmanEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e := engine.New()
	return e
}
