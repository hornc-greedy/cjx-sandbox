package engine

import (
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
