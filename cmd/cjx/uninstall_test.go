package main

import (
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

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
