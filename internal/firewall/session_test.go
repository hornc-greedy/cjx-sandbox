package firewall

import (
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
		";logs=>Accepting HTTP connections"+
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
	if !strings.HasPrefix(s.Network(), "cjx-net-") {
		t.Errorf("network name: %q", s.Network())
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

func podmanEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e, err := engine.Detect(t.Context(), engine.Podman)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
