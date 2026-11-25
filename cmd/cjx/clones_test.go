package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
	lock, err := lockWorktree("cjx-work-claude-x", "/work/x-1/.worktrees/feat/x")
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

// A name cjx clone ls does not list is refused before anything is removed.
func TestPickClonesRefusesAnUnknownName(t *testing.T) {
	clones := []clone{{Volume: "cjx-work-claude-a-1"}}
	_, err := pickClones(clones, []string{"cjx-work-claude-a-1", "cjx-work-claude-b-2"})
	if want := "no clone is named cjx-work-claude-b-2"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("pickClones with an unknown name = %v, want an error starting %q", err, want)
	}
}

// A session that runs keeps its clone, since removing the volume would end it.
// Without podman on PATH any attempt to remove fails with another error.
func TestRemoveCloneRefusesARunningSession(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := clone{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: t.TempDir(), Running: true}
	err := removeClone(t.Context(), mustEngine(t), c, true)
	if want := "a session works in cjx-work-claude-a-1"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("removeClone(%+v, force) = %v, want an error starting %q", c, err, want)
	}
}

// Work not fetched yet stays when nobody can say yes. Without a terminal the
// question fails before podman is asked for anything.
func TestRemoveCloneKeepsUnfetchedWorkWithoutAnAnswer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := clone{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: t.TempDir(), Unfetched: []string{"main"}}
	err := removeClone(t.Context(), mustEngine(t), c, false)
	if want := "this prompt needs an interactive shell"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("removeClone(%+v) without a terminal = %v, want an error starting %q", c, err, want)
	}
}

// With force the volume, the remote in the project and the locks go.
func TestRemoveCloneWithForce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	project := newRepo(t)
	if err := setRemote(t.Context(), project, "cjx-claude", "cjx::cjx-work-claude-a-1"); err != nil {
		t.Fatal(err)
	}
	lock, err := lockWorktree("cjx-work-claude-a-1", "/work/a-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	calls := enginetest.Fake(t, "volume rm cjx-work-claude-a-1=>cjx-work-claude-a-1")
	// The fake engine takes over PATH, and the remote still needs git.
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(git))

	c := clone{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: project, Unfetched: []string{"main"}}
	if err := removeClone(t.Context(), mustEngine(t), c, true); err != nil {
		t.Fatal(err)
	}
	if !calls.Got("volume rm cjx-work-claude-a-1") {
		t.Errorf("removeClone ran %v, want volume rm cjx-work-claude-a-1", calls.All())
	}
	if out, err := exec.Command("git", "-C", project, "remote").Output(); err != nil || len(out) != 0 {
		t.Errorf("remotes after removeClone = %q, %v, want none", out, err)
	}
	if _, err := os.Stat(lockDir("cjx-work-claude-a-1")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lock directory after removeClone: %v, want it gone", err)
	}
}

// A project that is no repository any more does not stop the removal of its
// broken clone.
func TestRemoveCloneOfAProjectThatIsNoRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	calls := enginetest.Fake(t, "volume rm cjx-work-claude-a-1=>cjx-work-claude-a-1")
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(git))
	// The temporary directory may lie inside a checkout, whose remotes git
	// would find above the project and remove.
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())

	c := clone{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: t.TempDir(), Broken: true}
	if err := removeClone(t.Context(), mustEngine(t), c, true); err != nil {
		t.Errorf("removeClone(%+v, force) = %v, want the clone removed with a warning", c, err)
	}
	if !calls.Got("volume rm cjx-work-claude-a-1") {
		t.Errorf("removeClone ran %v, want volume rm cjx-work-claude-a-1", calls.All())
	}
}

// A broken clone may hold work, so removing it asks first.
func TestRemoveCloneAsksForABrokenClone(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := clone{Volume: "cjx-work-claude-a-1", Agent: "claude", Project: t.TempDir(), Broken: true}
	err := removeClone(t.Context(), mustEngine(t), c, false)
	if want := "this prompt needs an interactive shell"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("removeClone(%+v) without a terminal = %v, want an error starting %q", c, err, want)
	}
}

// Only a clone whose project directory is gone counts as an orphan.
func TestOrphanClones(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	project := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	enginetest.Fake(t, `volume ls --filter label=cjx.project --format json=>[`+
		`{"Name": "cjx-work-claude-here-1", "Labels": {"cjx.project": "`+project+`"}}, `+
		`{"Name": "cjx-work-claude-gone-2", "Labels": {"cjx.project": "`+gone+`"}}]`)
	got, err := orphanClones(t.Context(), mustEngine(t), []config.Agent{{Name: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []clone{{Volume: "cjx-work-claude-gone-2", Agent: "claude", Project: gone, Missing: true}}
	if !slices.EqualFunc(got, want, func(a, b clone) bool {
		return a.Volume == b.Volume && a.Agent == b.Agent && a.Project == b.Project && a.Missing == b.Missing
	}) {
		t.Errorf("orphanClones() = %+v, want %+v", got, want)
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
