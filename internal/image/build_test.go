package image

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/container"
	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

func TestMain(m *testing.M) { enginetest.Main(m) }

func claude() config.Agent {
	return config.Agent{Name: "claude", Binary: "claude", Packages: []string{"jq"}}
}

// Podman finds a Containerfile on its own, Docker looks for a Dockerfile; the
// build must name the file either way.
func TestBuildBaseNamesTheContainerfile(t *testing.T) {
	c := enginetest.Fake(t, "build=>ok")
	if err := BuildBase(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	call := c.All()[0]
	if !strings.Contains(call, "-f ") || !strings.Contains(call, "Containerfile") {
		t.Errorf("build does not name the file: %s", call)
	}
	if !strings.Contains(call, "-t "+Base) {
		t.Errorf("build does not tag the base image: %s", call)
	}
}

// The firewall context is a subdirectory of the embedded tree, not its root.
func TestBuildFirewallUsesItsOwnContext(t *testing.T) {
	c := enginetest.Fake(t, "build=>ok")
	if err := BuildFirewall(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if call := c.All()[0]; !strings.Contains(call, "firewall/Containerfile") {
		t.Errorf("firewall build reads the wrong context: %s", call)
	}
}

// The agent layer carries the hash a later run compares against.
func TestBuildAgentStampsTheDriftHash(t *testing.T) {
	c := enginetest.Fake(t, "image inspect=>sha256:base;build=>ok")
	if err := BuildAgent(t.Context(), podmanEngine(t), claude()); err != nil {
		t.Fatal(err)
	}
	if !c.Got("build") {
		t.Fatalf("no build: %v", c.All())
	}
	for _, call := range c.All() {
		if strings.HasPrefix(call, "build") && !strings.Contains(call, "--label cjx.drift-hash=") {
			t.Errorf("agent build carries no drift hash: %s", call)
		}
	}
}

// Without a Containerfile of the user's the tools layer is the base image itself.
func TestEnsureToolsRetagsWhenThereIsNothingToStack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "tag=>ok")
	if err := EnsureTools(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if !c.Got("tag " + Base + " " + Tools) {
		t.Errorf("EnsureTools without a Containerfile ran %v, want a retag of %s", c.All(), Base)
	}
}

// The tools are built from the user's Containerfile.
func TestEnsureToolsBuildsTheContainerfile(t *testing.T) {
	writeContainerfile(t, "tools")
	c := enginetest.Fake(t, "image exists=>;image inspect=>sha256:base;build=>ok")
	if err := EnsureTools(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if calls := strings.Join(c.All(), "\n"); !strings.Contains(calls, "-t "+Tools) {
		t.Errorf("EnsureTools with a Containerfile ran %s, want a build of %s", calls, Tools)
	}
}

// Without a Containerfile of the user's the MCP layer is the tools layer itself.
func TestEnsureMCPRetagsWhenThereIsNothingToStack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := enginetest.Fake(t, "tag=>ok")
	if err := EnsureMCP(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if !c.Got("tag " + Tools + " " + MCP) {
		t.Errorf("EnsureMCP without a Containerfile ran %v, want a retag of %s", c.All(), Tools)
	}
}

// The MCP layer stays while neither its files nor the tools change, so a new
// release of an agent does not rebuild it.
func TestEnsureMCPSkipsWhenNothingDrifted(t *testing.T) {
	dir := writeContainerfile(t, "mcp-server")
	want, err := layerDriftHash(os.DirFS(dir), "sha256:tools")
	if err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{.Id}} "+Tools+"=>sha256:tools"+
		";image inspect --format {{index .Config.Labels=>"+want)
	if err := EnsureMCP(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if c.Got("build") {
		t.Errorf("EnsureMCP with a matching label ran %v, want no build", c.All())
	}
}

// Tools other than those the MCP layer was built on rebuild it.
func TestEnsureMCPRebuildsOnOtherTools(t *testing.T) {
	dir := writeContainerfile(t, "mcp-server")
	stale, err := layerDriftHash(os.DirFS(dir), "sha256:older")
	if err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{.Id}}=>sha256:tools"+
		";image inspect --format {{index .Config.Labels=>"+stale+
		";build=>ok")
	if err := EnsureMCP(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if calls := strings.Join(c.All(), "\n"); !strings.Contains(calls, "-t "+MCP) {
		t.Errorf("EnsureMCP on other tools ran %s, want a build of %s", calls, MCP)
	}
}

// writeContainerfile gives the test a home whose config directory holds a
// Containerfile in name, and returns its directory.
func writeContainerfile(t *testing.T, name string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := config.Path(name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte("RUN true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Only an agent with mcp = true builds on the MCP layer.
func TestAgentContainerfileParent(t *testing.T) {
	for _, tc := range []struct {
		name string
		mcp  bool
		want string
	}{
		{"with mcp", true, "FROM localhost/cjx-mcp:latest\n"},
		{"without mcp", false, "FROM localhost/cjx-tools:latest\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agentContainerfile(config.Agent{Name: "x", Mcp: tc.mcp})
			if !strings.HasPrefix(got, tc.want) {
				t.Errorf("agentContainerfile with mcp %t = %q, want prefix %q", tc.mcp, got, tc.want)
			}
		})
	}
}

// A present image whose label matches must not be rebuilt; that check is what
// keeps every run from rebuilding.
func TestEnsureAgentSkipsWhenNothingDrifted(t *testing.T) {
	a := claude()
	want := driftHash(a, "sha256:base", agentContainerfile(a))
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{.Id}}=>sha256:base"+
		";image inspect --format {{index .Config.Labels=>"+want)
	if err := EnsureAgent(t.Context(), podmanEngine(t), a); err != nil {
		t.Fatal(err)
	}
	if c.Got("build") {
		t.Errorf("rebuilt although the label matched: %v", c.All())
	}
}

// A missing image is built, and the caller is told, so it can reclaim the
// superseded images.
func TestEnsureUserReportsARebuild(t *testing.T) {
	c := enginetest.Fake(t, "image exists=>;image inspect=>sha256:agent;build=>ok")
	rebuilt, err := EnsureUser(t.Context(), podmanEngine(t), claude())
	if err != nil {
		t.Fatal(err)
	}
	if !rebuilt {
		t.Error("a build happened and EnsureUser reported none")
	}
	if calls := strings.Join(c.All(), "\n"); !strings.Contains(calls, "-t "+UserTag(claude())) {
		t.Errorf("EnsureUser without an image ran %s, want a build of %s", calls, UserTag(claude()))
	}
}

// The user image stays while neither its files nor the agent image change.
func TestEnsureUserSkipsWhenNothingDrifted(t *testing.T) {
	buildCtx, err := fs.Sub(container.UserFS, "user")
	if err != nil {
		t.Fatal(err)
	}
	want, err := layerDriftHash(buildCtx, "sha256:agent")
	if err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{.Id}} "+AgentTag(claude())+"=>sha256:agent"+
		";image inspect --format {{index .Config.Labels=>"+want)
	rebuilt, err := EnsureUser(t.Context(), podmanEngine(t), claude())
	if err != nil {
		t.Fatal(err)
	}
	if rebuilt || c.Got("build") {
		t.Errorf("EnsureUser with a matching label = %t and ran %v, want no build", rebuilt, c.All())
	}
}

// The files of a run stay out of the base image, so a change to them rebuilds
// only the last layer.
func TestBaseHoldsNoRunFiles(t *testing.T) {
	for _, name := range []string{"entrypoint.sh", "managed-settings.json"} {
		if _, err := fs.Stat(container.BaseFS, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("fs.Stat(BaseFS, %s) = %v, want fs.ErrNotExist", name, err)
		}
		if _, err := fs.Stat(container.UserFS, "user/"+name); err != nil {
			t.Errorf("fs.Stat(UserFS, user/%s) = %v, want the file", name, err)
		}
	}
}

// The user image must survive the agent rebuild: a session still running holds
// it, and EnsureUser replaces it right afterwards.
func TestEnsureAgentLeavesTheUserImageAlone(t *testing.T) {
	c := enginetest.Fake(t, "image exists=>;image inspect=>sha256:base;build=>ok")
	if err := EnsureAgent(t.Context(), podmanEngine(t), claude()); err != nil {
		t.Fatal(err)
	}
	if c.Got("image rm " + UserTag(claude())) {
		t.Errorf("the user image was dropped: %v", c.All())
	}
}

func TestPruneDanglingScopesToCjx(t *testing.T) {
	c := enginetest.Fake(t, "image prune=>Total reclaimed space: 1.2GB")
	PruneDangling(t.Context(), podmanEngine(t))
	if !c.Got("image prune -f --filter label=cjx.drift-hash") {
		t.Errorf("prune not scoped to cjx: %v", c.All())
	}
}

// A binary whose embedded sources changed must rebuild the base image rather
// than reuse the one it finds.
func TestEnsureBaseRebuildsOnChangedSources(t *testing.T) {
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{index .Config.Labels=>from-an-older-binary"+
		";build=>ok")
	if err := EnsureBase(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if !c.Got("build") {
		t.Errorf("stale sources were not rebuilt: %v", c.All())
	}
}

// The same binary must not rebuild on every run.
func TestEnsureBaseSkipsWhenTheSourcesMatch(t *testing.T) {
	want, err := embeddedDriftHash(container.BaseFS)
	if err != nil {
		t.Fatal(err)
	}
	c := enginetest.Fake(t, "image exists=>ok"+
		";image inspect --format {{index .Config.Labels=>"+want)
	if err := EnsureBase(t.Context(), podmanEngine(t)); err != nil {
		t.Fatal(err)
	}
	if c.Got("build") {
		t.Errorf("rebuilt although the sources match: %v", c.All())
	}
}

func podmanEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e := engine.New()
	return e
}
