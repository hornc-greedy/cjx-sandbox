package main

import (
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"

	"github.com/zalando/go-keyring"
)

func TestMain(m *testing.M) {
	// A test must never read or write the keyring of whoever runs it.
	keyring.MockInit()
	enginetest.Main(m)
}

// execute drives a command the way the shell would, so the wiring between
// cobra, the engine and the packages is exercised, not just the pieces.
func execute(t *testing.T, args ...string) error {
	t.Helper()
	root := newRoot()
	root.SetArgs(args)
	return root.ExecuteContext(t.Context())
}

// status reports one line per image, and says so when one is missing.
func TestStatusReportsEveryImage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c := enginetest.Fake(t, "image exists "+image.Base+"=>ok"+
		";image exists=>"+
		";volume ls=>cjx-home-claude-subscription"+
		";ps --format=>")
	if err := execute(t, "status"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{image.Tools, image.MCP, image.Firewall} {
		if !c.Got("image exists " + want) {
			t.Errorf("status ran %v, want it to ask about %s", c.All(), want)
		}
	}
}

// update rebuilds only agents whose image is already there, then reclaims what
// the rebuild superseded.
func TestUpdateSkipsAgentsNeverRun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "build=>ok;image exists=>;image prune=>Total reclaimed space: 0B")
	if err := execute(t, "update"); err != nil {
		t.Fatal(err)
	}
	var builds int
	for _, call := range c.All() {
		if strings.HasPrefix(call, "build") {
			builds++
		}
	}
	if builds != 2 {
		t.Errorf("want the base and firewall builds only, got %d: %v", builds, c.All())
	}
	if !c.Got("image prune") {
		t.Errorf("the superseded images were not reclaimed: %v", c.All())
	}
}

// Two agents that use the MCP layer share one update of it.
func TestUpdateRefreshesTheMCPLayerOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(config.Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "second"
binary = "second"
mcp = true

  [[agent.mode]]
  name = "default"
  volume = "second-default"
`
	if err := os.WriteFile(config.Path(config.LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists=>ok;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
	if err := execute(t, "update"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(c.All(), "\n"), "-t localhost/cjx-agent-second:latest") {
		t.Fatalf("update ran %v, want a build of the second agent", c.All())
	}
	tag := "tag " + image.Tools + " " + image.MCP
	if got := strings.Count(strings.Join(c.All(), "\n"), tag); got != 1 {
		t.Errorf("update ran %q %d times, want 1: %v", tag, got, c.All())
	}
}

// The MCP layer is updated only for an agent that uses it.
func TestUpdateRefreshesTheMCPLayer(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		want        bool
	}{
		{"agent with mcp", "claude", true},
		{"agent without mcp", "codex", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			c := enginetest.Fake(t, "image exists localhost/cjx-agent-"+tc.agent+":latest=>ok"+
				";image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
			if err := execute(t, "update"); err != nil {
				t.Fatal(err)
			}
			if got := c.Got("tag " + image.Tools + " " + image.MCP); got != tc.want {
				t.Errorf("update with only %s built ran %v, MCP layer refreshed = %t, want %t", tc.agent, c.All(), got, tc.want)
			}
		})
	}
}

// The layers are prepared from the bottom up, since each is the parent of the
// next.
func TestRunPreparesTheLayersInOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
	agent := config.Agent{Name: "x", Binary: "x", Mcp: true}
	if err := ensureImages(t.Context(), mustEngine(t), agent); err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, want := range []string{
		"-t localhost/cjx-base:latest", "tag localhost/cjx-base:latest localhost/cjx-tools:latest",
		"tag localhost/cjx-tools:latest localhost/cjx-mcp:latest",
		"-t localhost/cjx-agent-x:latest", "-t localhost/cjx-user-x:latest",
	} {
		at := slices.IndexFunc(c.All(), func(call string) bool { return strings.Contains(call, want) })
		if at <= last {
			t.Errorf("ensureImages ran %q at %d, want it after %d: %v", want, at, last, c.All())
		}
		last = at
	}
}

// A second run finds every label as the first one left it and builds nothing.
func TestRunRebuildsNothingUnchanged(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, name := range []string{"tools", "mcp-server"} {
		if err := os.MkdirAll(config.Path(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config.Path(name, "Containerfile"), []byte("RUN true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	agent := config.Agent{Name: "x", Binary: "x", Mcp: true}
	first := enginetest.Fake(t, "image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
	if err := ensureImages(t.Context(), mustEngine(t), agent); err != nil {
		t.Fatal(err)
	}
	second := enginetest.Fake(t, "image exists=>ok;image inspect --format {{.Id}}=>sha256:1"+labelRules(first))
	if err := ensureImages(t.Context(), mustEngine(t), agent); err != nil {
		t.Fatal(err)
	}
	if second.Got("build") || second.Got("tag") {
		t.Errorf("the second ensureImages ran %v, want no build and no tag", second.All())
	}
}

// A run mounts mcp.json, so a new server in it rebuilds no image.
func TestRunRebuildsNothingForANewMCPServer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(config.Path("mcp-server"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path("mcp-server", "Containerfile"), []byte("RUN true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := config.Agent{Name: "x", Binary: "x", Mcp: true}
	first := enginetest.Fake(t, "image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
	if err := ensureImages(t.Context(), mustEngine(t), agent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.MCPPath(), []byte(`{"mcpServers": {"x": {"command": "x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	second := enginetest.Fake(t, "image exists=>ok;image inspect --format {{.Id}}=>sha256:1"+labelRules(first))
	if err := ensureImages(t.Context(), mustEngine(t), agent); err != nil {
		t.Fatal(err)
	}
	if second.Got("build") {
		t.Errorf("ensureImages after a new MCP server ran %v, want no build", second.All())
	}
}

// labelRules returns the rules that answer with the drift hash each image in c
// was built with.
func labelRules(c *enginetest.Calls) string {
	var rules strings.Builder
	built := regexp.MustCompile(`--label cjx\.drift-hash=(\S+) -t (\S+)`)
	for _, m := range built.FindAllStringSubmatch(strings.Join(c.All(), "\n"), -1) {
		rules.WriteString(`;image inspect --format {{index .Config.Labels "cjx.drift-hash"}} ` + m[2] + "=>" + m[1])
	}
	return rules.String()
}

// update refreshes the tools before the layers on top of them.
func TestUpdateRefreshesTheTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := config.Path("tools")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte("RUN true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists localhost/cjx-agent-claude:latest=>ok"+
		";image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
	if err := execute(t, "update"); err != nil {
		t.Fatal(err)
	}
	tools := slices.IndexFunc(c.All(), func(call string) bool {
		return strings.Contains(call, "-t "+image.Tools) && strings.Contains(call, "--no-cache")
	})
	mcp := slices.Index(c.All(), "tag "+image.Tools+" "+image.MCP)
	agent := slices.IndexFunc(c.All(), func(call string) bool {
		return strings.Contains(call, "-t localhost/cjx-agent-claude:latest")
	})
	if tools < 0 || mcp < tools || agent < mcp {
		t.Errorf("update ran tools, MCP and agent at %d, %d and %d, want that order: %v", tools, mcp, agent, c.All())
	}
}

// A run prepares the MCP layer only for an agent that uses it.
func TestRunPreparesTheMCPLayer(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		want        bool
	}{
		{"agent with mcp", "claude", true},
		{"agent without mcp", "codex", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			c := enginetest.Fake(t, "image exists=>;image inspect=>sha256:1;build=>ok;image prune=>Total reclaimed space: 0B")
			agents, err := config.LoadAgents()
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(agents, func(a config.Agent) bool { return a.Name == tc.agent })
			if err := ensureImages(t.Context(), mustEngine(t), agents[i]); err != nil {
				t.Fatal(err)
			}
			if got := c.Got("tag " + image.Tools + " " + image.MCP); got != tc.want {
				t.Errorf("ensureImages for %s ran %v, MCP layer prepared = %t, want %t", tc.agent, c.All(), got, tc.want)
			}
			if got := c.Got("image inspect --format {{.Id}} " + image.MCP); got != tc.want {
				t.Errorf("ensureImages for %s ran %v, agent on the MCP layer = %t, want %t", tc.agent, c.All(), got, tc.want)
			}
		})
	}
}

// prune removes an agent image no agent maps to any more, and keeps one it
// does.
func TestPruneRemovesOnlyOrphans(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const listed = "localhost/cjx-agent-claude:latest|localhost/cjx-agent-gone:latest"
	c := enginetest.Fake(t, "image ls=>"+listed+";image exists=>ok;image rm=>ok"+
		";volume ls --filter label=cjx.project --format json=>[]")
	if err := execute(t, "prune"); err != nil {
		t.Fatal(err)
	}
	if !c.Got("image rm localhost/cjx-agent-gone:latest") {
		t.Errorf("the orphan was kept: %v", c.All())
	}
	if c.Got("image rm localhost/cjx-agent-claude:latest") {
		t.Errorf("an agent that is still configured was removed: %v", c.All())
	}
}

// prune removes the network a dead session left behind.
func TestPruneRemovesADeadSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	network := "cjx-net-claude-subscription-" + strconv.Itoa(exited.Process.Pid)
	c := enginetest.Fake(t, "network ls=>"+network+";network exists=>ok"+
		";volume ls --filter label=cjx.project --format json=>[]")
	if err := execute(t, "prune"); err != nil {
		t.Fatal(err)
	}
	if !c.Got("network rm " + network) {
		t.Errorf("the network of a dead session stayed: %v", c.All())
	}
}

// export streams the volume's tar into a file, and import feeds that same
// archive back into the engine.
func TestExportImportRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "cjx-home-claude-subscription.tar.gz")
	c := enginetest.Fake(t, "volume ls=>cjx-home-claude-subscription"+
		";volume exists=>"+
		";build=>ok"+
		";run --rm=>tar-bytes")

	if err := execute(t, "export", "cjx-home-claude-subscription", "--file", file); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("the archive is not gzipped: %v", err)
	}
	packed, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(packed)) != "tar-bytes" {
		t.Errorf("the archive does not hold what tar wrote: %q", packed)
	}
	var pack string
	for _, call := range c.All() {
		if strings.Contains(call, "-cf") {
			pack = call
		}
	}
	if !strings.Contains(pack, "cjx-home-claude-subscription:/home/agent:ro") {
		t.Errorf("the volume was not read read-only: %v", c.All())
	}

	if err := execute(t, "import", file); err != nil {
		t.Fatal(err)
	}
	var unpack string
	for _, call := range c.All() {
		if strings.Contains(call, "-xf") {
			unpack = call
		}
	}
	if !strings.Contains(unpack, "cjx-home-claude-subscription:/home/agent") {
		t.Errorf("the archive was not unpacked into the volume it names: %v", c.All())
	}
}

// status measures the volumes in one container, and asks the engine for the
// image sizes rather than computing them.
func TestStatusReportsSizes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	c := enginetest.Fake(t, "image ls --format=>"+image.Base+"\t1.21GB"+
		";image exists=>ok"+
		";volume ls=>cjx-home-claude-subscription"+
		";run --rm=>11G\t/vols/cjx-home-claude-subscription"+
		";ps --format=>")
	if err := execute(t, "status"); err != nil {
		t.Fatal(err)
	}
	var du string
	for _, call := range c.All() {
		if strings.Contains(call, "du -sh") {
			du = call
		}
	}
	if !strings.Contains(du, "cjx-home-claude-subscription:/vols/cjx-home-claude-subscription:ro") {
		t.Errorf("the volume was not measured read-only: %v", c.All())
	}
}
