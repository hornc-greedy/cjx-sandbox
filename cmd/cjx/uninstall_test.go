package main

import (
	"os/exec"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// Every clone's remote leaves its project, and a project that is gone is left
// alone.
func TestRemoveRemotes(t *testing.T) {
	project, gone := newRepo(t), newRepo(t)
	for _, repo := range []string{project, gone} {
		if err := setRemote(t.Context(), repo, "cjx-claude", "cjx::cjx-work-claude-a-1"); err != nil {
			t.Fatal(err)
		}
	}
	clones := []clone{
		{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: project},
		{Volume: "cjx-work-claude-b-2", Agent: "claude", Project: gone, Missing: true},
	}
	removeRemotes(t.Context(), clones)
	if out, err := exec.Command("git", "-C", project, "remote").Output(); err != nil || len(out) != 0 {
		t.Errorf("remotes of %s after removeRemotes = %q, %v, want none", project, out, err)
	}
	if out, err := exec.Command("git", "-C", gone, "remote").Output(); err != nil || string(out) != "cjx-claude\n" {
		t.Errorf("remotes of the project marked gone = %q, %v, want cjx-claude kept", out, err)
	}
}

// Only the objects of the kind that start with the prefix are removed.
func TestRemoveAll(t *testing.T) {
	calls := enginetest.Fake(t, "network ls=>cjx-net-1|cjx-net-2|other;network rm=>ok")
	removeAll(mustEngine(t), engine.Network, "cjx-net-")
	for _, want := range []string{"network rm cjx-net-1", "network rm cjx-net-2"} {
		if !calls.Got(want) {
			t.Errorf("removeAll ran %v, want %s", calls.All(), want)
		}
	}
	if calls.Got("network rm other") {
		t.Errorf("removeAll ran %v, want other kept", calls.All())
	}
}

// Every clone's volume is removed.
func TestRemoveWorkVolumes(t *testing.T) {
	calls := enginetest.Fake(t, "volume rm=>ok")
	clones := []clone{{Volume: "cjx-work-claude-a-1"}, {Volume: "cjx-work-codex-b-2"}}
	removeWorkVolumes(t.Context(), mustEngine(t), clones)
	for _, want := range []string{"volume rm cjx-work-claude-a-1", "volume rm cjx-work-codex-b-2"} {
		if !calls.Got(want) {
			t.Errorf("removeWorkVolumes ran %v, want %s", calls.All(), want)
		}
	}
}

// The label counts the clones and warns about those that may hold work.
func TestClonesLabel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		clones []clone
		want   string
	}{
		{"all fetched", []clone{{}, {}},
			"Clones            2 clone(s) that run --clone works in"},
		{"unfetched and missing", []clone{{}, {Unfetched: []string{"main"}}, {Missing: true}},
			"Clones            3 clone(s) that run --clone works in, 2 with work not fetched yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clonesLabel(tc.clones); got != tc.want {
				t.Errorf("clonesLabel(%+v) = %q, want %q", tc.clones, got, tc.want)
			}
		})
	}
}
