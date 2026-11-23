package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// An agent whose name starts another's does not take the other's clones.
func TestAgentOfTakesTheLongestName(t *testing.T) {
	agents := []config.Agent{{Name: "claude-x"}, {Name: "claude"}}
	for _, tc := range []struct{ name, volume, want string }{
		{"shorter name", "cjx-work-claude-site-1a2b3c4d", "claude"},
		{"longer name", "cjx-work-claude-x-site-1a2b3c4d", "claude-x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentOf(tc.volume, agents); got != tc.want {
				t.Errorf("agentOf(%q) = %q, want %q", tc.volume, got, tc.want)
			}
		})
	}
}

// A branch whose tip the project has is fetched, one whose tip it lacks is not.
func TestMissingTips(t *testing.T) {
	repo := newRepo(t)
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "--quiet", "--allow-empty", "-m", "one").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	branches := map[string]string{
		"main":  strings.TrimSpace(string(head)),
		"retry": "1111111111111111111111111111111111111111",
		"feat":  "2222222222222222222222222222222222222222",
	}
	got, err := missingTips(t.Context(), repo, branches)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"feat", "retry"}; !slices.Equal(got, want) {
		t.Errorf("missingTips(%v) = %v, want %v", branches, got, want)
	}
}

// A clone counts as running while a session holds one of its worktrees.
func TestWorktreeLockedSeesASession(t *testing.T) {
	// HOME too: os.UserCacheDir ignores XDG_CACHE_HOME on macOS.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	lock, err := lockWorktree("cjx-work-claude-x", "/work/branches/feat/x")
	if err != nil {
		t.Fatal(err)
	}
	if held, err := worktreeLocked("cjx-work-claude-x"); err != nil || !held {
		t.Errorf("worktreeLocked while a session holds feat/x = %v, %v, want true", held, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if held, err := worktreeLocked("cjx-work-claude-x"); err != nil || held {
		t.Errorf("worktreeLocked after the session ended = %v, %v, want false", held, err)
	}
}

// A clone that no session ever started has no locks and does not run.
func TestWorktreeLockedWithoutLocks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if held, err := worktreeLocked("cjx-work-claude-x"); err != nil || held {
		t.Errorf("worktreeLocked without locks = %v, %v, want false", held, err)
	}
}

// STATUS names what decides the clone's fate, and a running session wins.
func TestCloneStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    clone
		want string
	}{
		{"idle", clone{}, "-"},
		{"session", clone{Running: true}, "running"},
		{"project gone", clone{Missing: true}, "prunable"},
		{"unreadable", clone{Broken: true}, "broken"},
		{"session on a clone whose project is gone", clone{Running: true, Missing: true}, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.status(); got != tc.want {
				t.Errorf("%+v.status() = %q, want %q", tc.c, got, tc.want)
			}
		})
	}
}

// A clone whose branches cannot be read shows as broken, and the list goes on.
func TestListClonesMarksAnUnreadableClone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	project := t.TempDir()
	enginetest.Fake(t, `volume ls --filter label=cjx.project --format json=>[`+
		`{"Name": "cjx-work-claude-x-1", "Labels": {"cjx.project": "`+project+`"}}]`+
		`;run --rm --network none=>`)
	got, err := listClones(t.Context(), mustEngine(t), []config.Agent{{Name: "claude"}})
	if err != nil {
		t.Fatalf("listClones() with an unreadable clone = %v, want the list", err)
	}
	if len(got) != 1 || !got[0].Broken {
		t.Errorf("listClones() = %+v, want one broken clone", got)
	}
}

// Without its project the clone cannot tell what is fetched.
func TestCloneUnfetched(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    clone
		want string
	}{
		{"all fetched", clone{}, "-"},
		{"two branches", clone{Unfetched: []string{"main", "retry"}}, "main, retry"},
		{"project gone", clone{Missing: true}, "unknown"},
		{"clone unreadable", clone{Broken: true}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.unfetched(); got != tc.want {
				t.Errorf("%+v.unfetched() = %q, want %q", tc.c, got, tc.want)
			}
		})
	}
}
