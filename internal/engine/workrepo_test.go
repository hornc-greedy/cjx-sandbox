package engine

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// The bundle reaches the container on stdin, and the container has no network
// to send anything on.
func TestReceiveBundle(t *testing.T) {
	c := enginetest.Fake(t, "run --rm -i=>ok")
	err := ReceiveBundle(t.Context(), New(), "cjx-work-claude-x", "img", strings.NewReader("bundle"))
	if err != nil {
		t.Fatal(err)
	}
	call := c.All()[0]
	for _, want := range []string{
		"run --rm -i --network none", "--read-only", "cjx-work-claude-x:/work --entrypoint sh img -c",
	} {
		if !strings.Contains(call, want) {
			t.Errorf("missing %q in %s", want, call)
		}
	}
}

// Only branches cross, into refs the agent's own branches never share, and no
// tags come along.
func TestReceiveBundleScript(t *testing.T) {
	args := New().receiveBundleArgs("v", "img")
	script := args[len(args)-1]
	for _, want := range []string{
		"git init --quiet /work\n",
		"git -C /work fetch --quiet --no-tags --no-auto-maintenance /tmp/project.bundle '+refs/heads/*:refs/remotes/host/*'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q in %s", want, script)
		}
	}
	if !slices.Contains(args, "/tmp") {
		t.Errorf("no writable /tmp under the read-only root: %v", args)
	}
}

// A fetch reads the repository and nothing else: no network, no write access,
// and no pull that could print onto Git's protocol.
func TestUploadPack(t *testing.T) {
	c := enginetest.Fake(t, "run --rm -i --pull=never=>0000")
	var out strings.Builder
	err := UploadPack(t.Context(), New(), "cjx-work-claude-x", "img", strings.NewReader(""), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "0000") {
		t.Errorf("the service's output did not reach Git: %q", out.String())
	}
	call := c.All()[0]
	for _, want := range []string{
		"--network none", "-e GIT_PROTOCOL", "--read-only", "cjx-work-claude-x:/work:ro",
		"--entrypoint git-upload-pack img /work",
	} {
		if !strings.Contains(call, want) {
			t.Errorf("missing %q in %s", want, call)
		}
	}
}

// The volume names the project it clones, and a second start keeps it.
func TestCreateWorkVolume(t *testing.T) {
	c := enginetest.Fake(t, "volume create=>cjx-work-claude-x")
	if err := CreateWorkVolume(t.Context(), New(), "cjx-work-claude-x", "/home/u/x"); err != nil {
		t.Fatal(err)
	}
	if !c.Got("volume create --ignore --label cjx.project=/home/u/x cjx-work-claude-x") {
		t.Errorf("CreateWorkVolume(cjx-work-claude-x, /home/u/x) ran %v, want a labelled volume create", c.All())
	}
}

// Every work volume comes back with the project its label names.
func TestWorkVolumes(t *testing.T) {
	enginetest.Fake(t, `volume ls --filter label=cjx.project --format json=>[{"Name": "cjx-work-claude-a-1", "Driver": "local", "Labels": {"cjx.project": "/home/u/a"}}, {"Name": "cjx-work-codex-b-2", "Labels": {"cjx.project": "/home/u/my b", "other": "x"}}]`)
	got, err := New().WorkVolumes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []WorkVolume{{"cjx-work-claude-a-1", "/home/u/a"}, {"cjx-work-codex-b-2", "/home/u/my b"}}
	if !slices.Equal(got, want) {
		t.Errorf("WorkVolumes() = %v, want %v", got, want)
	}
}

// The branches are read with the volume mounted read-only and no network.
func TestBranches(t *testing.T) {
	c := enginetest.Fake(t, "run --rm --network none=>1111 main|2222 feat/x")
	got, err := Branches(t.Context(), New(), "cjx-work-claude-x", "img")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"main": "1111", "feat/x": "2222"}; !maps.Equal(got, want) {
		t.Errorf("Branches() = %v, want %v", got, want)
	}
	if call := c.All()[0]; !strings.Contains(call, "cjx-work-claude-x:/work:ro --entrypoint git img") {
		t.Errorf("Branches ran %s, want the volume read-only", call)
	}
}

// Path and branches reach the script as arguments, never as script text, and
// the volume is mounted where the session has it.
func TestCheckOut(t *testing.T) {
	c := enginetest.Fake(t, "run --rm --network none=>ok")
	checkout := Checkout{Project: "/work/x-1", HostBranch: "main", Branch: "retry"}
	if err := CheckOut(t.Context(), New(), "v", "img", checkout); err != nil {
		t.Fatal(err)
	}
	call := strings.Join(c.All(), "\n")
	if want := "sh main retry /work/x-1/.worktrees/retry"; !strings.HasSuffix(call, want) {
		t.Errorf("CheckOut(%+v) ran %s, want it to end with %s", checkout, call, want)
	}
	if want := "-v v:/work/x-1 -w /work/x-1 --entrypoint sh img"; !strings.Contains(call, want) {
		t.Errorf("CheckOut(%+v) ran %s, want it to contain %s", checkout, call, want)
	}
}

// A first session on a branch of its own gets its worktree, and the clone holds
// the host's branch with nothing to commit.
func TestCheckOutScriptOnAFreshClone(t *testing.T) {
	clone := newClone(t)
	runCheckOutScript(t, clone, "retry")
	if got := gitIn(t, clone, "status", "--short", "--branch"); got != "## main" {
		t.Errorf("git status in the clone = %q, want %q", got, "## main")
	}
	worktree := filepath.Join(clone, ".worktrees", "retry")
	if got := gitIn(t, worktree, "branch", "--show-current"); got != "retry" {
		t.Errorf("branch in %s = %q, want retry", worktree, got)
	}
}

// A later start leaves the branch the agent switched to.
func TestCheckOutScriptLeavesTheAgentsBranch(t *testing.T) {
	clone := newClone(t)
	runCheckOutScript(t, clone, "")
	gitIn(t, clone, "switch", "--quiet", "-c", "feat")
	runCheckOutScript(t, clone, "")
	if got := gitIn(t, clone, "branch", "--show-current"); got != "feat" {
		t.Errorf("branch after the second start = %q, want feat", got)
	}
}

// A later start keeps the worktree of the branch and what the agent left in it.
func TestCheckOutScriptKeepsTheWorktree(t *testing.T) {
	clone := newClone(t)
	runCheckOutScript(t, clone, "retry")
	worktree := filepath.Join(clone, ".worktrees", "retry")
	if err := os.WriteFile(filepath.Join(worktree, "draft"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	runCheckOutScript(t, clone, "retry")
	if got := gitIn(t, worktree, "status", "--short"); got != "?? draft" {
		t.Errorf("git status after the second start = %q, want %q", got, "?? draft")
	}
}

// newClone returns a repository that has fetched the host's main and checked
// nothing out.
func newClone(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	host, clone := t.TempDir(), t.TempDir()
	gitIn(t, host, "init", "--quiet", "--initial-branch=main")
	gitIn(t, host, "-c", "user.name=Ada", "-c", "user.email=ada@example.com", "-c", "commit.gpgsign=false",
		"commit", "--quiet", "--allow-empty", "-m", "one")
	gitIn(t, clone, "init", "--quiet", "--initial-branch=main")
	gitIn(t, clone, "fetch", "--quiet", host, "+refs/heads/*:refs/remotes/host/*")
	return clone
}

// runCheckOutScript runs the script of CheckOut in clone, for a host on main.
func runCheckOutScript(t *testing.T, clone, branch string) {
	t.Helper()
	c := Checkout{Project: clone, HostBranch: "main", Branch: branch}
	cmd := exec.Command("sh", "-c", checkOutScript, "sh", c.HostBranch, c.Branch, c.Dir())
	cmd.Dir = clone
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("check out %s: %v\n%s", c.Dir(), err, out)
	}
}

// gitIn runs Git in dir and returns its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}
