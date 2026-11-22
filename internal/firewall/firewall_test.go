package firewall

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
)

func TestSquidEntry(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"# comment", ""},
		{"  # indented", ""},
		{"example.com", "example.com"},
		{"*.example.com", ".example.com"},
		{"  api.example.com  ", "api.example.com"},
		{"host:8080", ""},
		{"::1", ""},
	}
	for _, c := range cases {
		if got := squidEntry(c.in); got != c.want {
			t.Errorf("squidEntry(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDetectUpstreamProxy(t *testing.T) {
	for _, name := range []string{"https_proxy", "http_proxy", "HTTPS_PROXY", "HTTP_PROXY"} {
		t.Setenv(name, "")
	}

	if got := DetectUpstreamProxy(); got != "" {
		t.Errorf("no env set: got %q, want empty", got)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	t.Setenv("http_proxy", "http://"+addr)
	if got := DetectUpstreamProxy(); got != addr {
		t.Errorf("reachable: got %q, want %q", got, addr)
	}

	t.Setenv("https_proxy", "http://"+addr)
	if got := DetectUpstreamProxy(); got != addr {
		t.Errorf("https_proxy reachable: got %q, want %q", got, addr)
	}

	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := DetectUpstreamProxy(); got != "" {
		t.Errorf("unreachable: got %q, want empty", got)
	}
}

func TestWriteSessionAllowlist(t *testing.T) {
	t.Run("hosts only, strips comments/blanks/ports, converts wildcard", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("HOME", t.TempDir())

		hosts := []string{"*.foo.com", "bar.com", "", "# skipped", "host:8080"}
		if err := writeSessionAllowlist(dir, hosts); err != nil {
			t.Fatalf("writeSessionAllowlist: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "allowlist"))
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		want := ".foo.com\nbar.com\n"
		if string(got) != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("user file is merged and deduplicated", func(t *testing.T) {
		dir := t.TempDir()
		home := t.TempDir()
		t.Setenv("HOME", home)

		configDir := filepath.Join(home, ".config", "cjx")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		userContent := []byte("# user list\nextra.com\nbar.com\n")
		userPath := filepath.Join(configDir, "allowlist")
		if err := os.WriteFile(userPath, userContent, 0o600); err != nil {
			t.Fatalf("write user: %v", err)
		}

		if err := writeSessionAllowlist(dir, []string{"*.foo.com", "bar.com"}); err != nil {
			t.Fatalf("writeSessionAllowlist: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "allowlist"))
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		want := ".foo.com\nbar.com\nextra.com\n"
		if string(got) != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// Every name of a session carries agent, mode and pid, so two sessions never
// share a container, network or state directory.
func TestSessionNamesCarryTheSession(t *testing.T) {
	a := config.Agent{Name: "claude"}
	m := config.Mode{Name: "subscription"}
	key := newSessionKey(a, m, 42)
	for _, got := range []string{key.container(), key.agentContainer(), key.network(), key.dir()} {
		if !strings.Contains(got, "claude-subscription-42") {
			t.Errorf("%q does not carry agent, mode and pid", got)
		}
	}
}

// A session whose owner died leaves its directory behind, and the next start
// reclaims it.
func TestPruneDeadSessionsReclaimsAStaleSession(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	stale := filepath.Join(config.CacheDir(), "firewall", "claude-subscription-43")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	pruneDeadSessions(engine.New())
	if _, err := os.Stat(stale); err == nil {
		t.Error("a stale session was left behind")
	}
}
