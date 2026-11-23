package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
)

// A clone replaces the project mount, the session starts in its worktree, and
// the agent commits as the host user.
func TestBuildRunArgsWithAClone(t *testing.T) {
	args := strings.Join(buildRunArgs(mustEngine(t), sandboxRun{
		Agent: config.Agent{Name: "test", Binary: "/bin/test"}, Workdir: "/tmp/cwd",
		Clone:  workClone{Volume: "cjx-work-test-x-1", Worktree: "/work/branches/retry"},
		GitEnv: identityEnv(cloneSource{Name: "Ada", Email: "ada@example.com"}),
	}), " ")
	for _, want := range []string{
		"-v cjx-work-test-x-1:/work -w /work/branches/retry",
		"-e GIT_AUTHOR_NAME=Ada", "-e GIT_COMMITTER_EMAIL=ada@example.com",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("buildRunArgs with a clone = %s, want it to contain %q", args, want)
		}
	}
	if strings.Contains(args, "/tmp/cwd") {
		t.Errorf("buildRunArgs with a clone = %s, want no mount of /tmp/cwd", args)
	}
}

// Two projects with the same directory name get two clones.
func TestWorkVolumeNameKeepsProjectsApart(t *testing.T) {
	a := config.Agent{Name: "claude"}
	one := workVolumeName(a, "/home/u/work/my site")
	two := workVolumeName(a, "/home/u/other/my site")
	if one == two {
		t.Errorf("workVolumeName(%q) = workVolumeName(%q) = %s, want different names",
			"/home/u/work/my site", "/home/u/other/my site", one)
	}
}

// The directory name becomes part of a name Podman accepts.
func TestWorkVolumeNameReplacesUnsafeCharacters(t *testing.T) {
	got := workVolumeName(config.Agent{Name: "claude"}, "/home/u/work/my site")
	if want := "cjx-work-claude-my-site-"; !strings.HasPrefix(got, want) {
		t.Errorf("workVolumeName(%q) = %s, want prefix %s", "/home/u/work/my site", got, want)
	}
}

// An unset identity adds nothing, so Git inside reports it as Git would.
func TestIdentityEnvUnset(t *testing.T) {
	if env := identityEnv(cloneSource{}); len(env) != 0 {
		t.Errorf("identityEnv(cloneSource{}) = %v, want none", env)
	}
}

// --clone reads the branch of the repository it runs in.
func TestFindCloneSourceReadsTheBranch(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	if out, err := exec.Command(git, "init", "--quiet", "--initial-branch=work", repo).
		CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	src, err := findCloneSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if src.Branch != "work" || src.Root != root {
		t.Errorf("findCloneSource() in %s = %+v, want branch work in %s", repo, src, root)
	}
}

// Without --branch a session works on the host's branch in the tree, with it
// on a branch of its own, and both start where the host is.
func TestSessionCheckout(t *testing.T) {
	src := cloneSource{Branch: "main"}
	for _, tc := range []struct {
		name, branch string
		want         engine.Checkout
	}{
		{"host branch", "", engine.Checkout{Dir: "/work/tree", Branch: "main", Start: "host/main"}},
		{"own branch", "retry", engine.Checkout{Dir: "/work/branches/retry", Branch: "retry", Start: "host/main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionCheckout(src, tc.branch); got != tc.want {
				t.Errorf("sessionCheckout(%+v, %q) = %+v, want %+v", src, tc.branch, got, tc.want)
			}
		})
	}
}

// A second session in the same worktree is turned away while the first holds it.
func TestLockWorktreeRefusesASecondSession(t *testing.T) {
	// HOME too: os.UserCacheDir ignores XDG_CACHE_HOME on macOS.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	first, err := lockWorktree("cjx-work-claude-x", "/work/tree")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	_, err = lockWorktree("cjx-work-claude-x", "/work/tree")
	if want := "a session already works in /work/tree"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("lockWorktree(cjx-work-claude-x, /work/tree) while held = %v, want an error starting %q", err, want)
	}
}

// --branch without --clone has no clone to work in.
func TestRunRefusesBranchWithoutClone(t *testing.T) {
	err := runSandbox(t.Context(), mustEngine(t), "", runOpts{branch: "retry"})
	if want := "--branch needs --clone"; err == nil || err.Error() != want {
		t.Errorf("runSandbox with --branch retry and no --clone = %v, want %q", err, want)
	}
}

// A name Git refuses for a branch never reaches the clone.
func TestValidateBranchNameRefusesAnInvalidName(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	err := validateBranchName(t.Context(), "a..b")
	if want := `--branch "a..b" is no valid branch name`; err == nil || err.Error() != want {
		t.Errorf("validateBranchName(a..b) = %v, want %q", err, want)
	}
}

// --clone refuses a directory that is no Git repository.
func TestFindCloneSourceRefusesAPlainDirectory(t *testing.T) {
	plain := t.TempDir()
	t.Chdir(plain)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(plain))
	_, err := findCloneSource(t.Context())
	if want := "--clone needs a Git repository"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("findCloneSource() in %s = %v, want an error starting %q", plain, err, want)
	}
}
