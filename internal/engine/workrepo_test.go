package engine

import (
	"maps"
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
		"git init --quiet --bare /work/repo.git",
		"fetch --quiet --no-tags /tmp/project.bundle '+refs/heads/*:refs/remotes/host/*'",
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
		"--entrypoint git-upload-pack img /work/repo.git",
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

// Path and branches reach the script as arguments, never as script text.
func TestAddWorktree(t *testing.T) {
	c := enginetest.Fake(t, "run --rm --network none=>ok")
	checkout := Checkout{Dir: BranchWorktree("retry"), Branch: "retry", Start: "host/main"}
	if err := AddWorktree(t.Context(), New(), "v", "img", checkout); err != nil {
		t.Fatal(err)
	}
	call := c.All()[0]
	if want := `"$3" sh /work/branches/retry retry host/main`; !strings.HasSuffix(call, want) {
		t.Errorf("AddWorktree(%+v) ran %s, want it to end with %s", checkout, call, want)
	}
	if !strings.Contains(call, "v:/work --entrypoint sh img") {
		t.Errorf("the volume is not mounted: %s", call)
	}
}
