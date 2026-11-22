package firewall

import (
	"io/fs"
	"os"
	"path/filepath"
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
	defer Stop(s)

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
	defer Stop(s)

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
	secret := Secret{Credential: config.Credential{
		Hosts: []string{"api.anthropic.com"}, Header: "Authorization", Format: "Bearer %s",
	}, Value: "sk-secret"}
	s, err := Start(t.Context(), podmanEngine(t), a, m, Policy{Secrets: []Secret{secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(s)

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

func podmanEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e, err := engine.Detect(t.Context(), engine.Podman)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
