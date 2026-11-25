package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// A clone replaces the project mount, the session starts in its worktree, and
// the agent commits as the host user.
func TestBuildRunArgsWithAClone(t *testing.T) {
	args := strings.Join(buildRunArgs(mustEngine(t), sandboxRun{
		Agent: config.Agent{Name: "test", Binary: "/bin/test"}, Workdir: "/tmp/cwd",
		Clone: workClone{
			Volume:   "cjx-work-test-x-1",
			Checkout: engine.Checkout{Project: "/work/x-1", HostBranch: "main", Branch: "retry"},
		},
		GitEnv: identityEnv(cloneSource{Name: "Ada", Email: "ada@example.com"}),
	}), " ")
	for _, want := range []string{
		"-v cjx-work-test-x-1:/work/x-1 -w /work/x-1/.worktrees/retry",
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

// A second session in the same worktree is turned away while the first holds it.
func TestLockWorktreeRefusesASecondSession(t *testing.T) {
	// HOME too: os.UserCacheDir ignores XDG_CACHE_HOME on macOS.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	first, err := lockWorktree("cjx-work-claude-x", "/work/x-1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	_, err = lockWorktree("cjx-work-claude-x", "/work/x-1")
	if want := "a session already works in /work/x-1"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("lockWorktree(cjx-work-claude-x, /work/x-1) while held = %v, want an error starting %q", err, want)
	}
}

// Without --branch a session works in the clone itself, at the path a run
// without --clone has, and with it in a worktree below.
func TestRunWorksInTheClone(t *testing.T) {
	for _, tc := range []struct{ name, branch, below string }{
		{"host branch", "", ""},
		{"own branch", "retry", "/.worktrees/retry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runFixture(t)
			project, err := filepath.EvalSymlinks(newRepo(t))
			if err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("git", "-C", project, "-c", "user.name=Ada", "-c", "user.email=ada@example.com",
				"commit", "--quiet", "--allow-empty", "-m", "one").CombinedOutput(); err != nil {
				t.Fatalf("git commit: %v\n%s", err, out)
			}
			t.Chdir(project)
			hostPath := os.Getenv("PATH")
			c := enginetest.Fake(t, "image inspect --format=>sha256:1"+
				";logs=>Accepting HTTP Socket connections at conn13"+
				";network inspect=>10.89.0.0/24"+
				";inspect --format=>10.89.0.7")
			// The fake engine takes over PATH, and the clone still needs git.
			t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+hostPath)
			if err := runSandbox(t.Context(), mustEngine(t), "", runOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := runSandbox(t.Context(), mustEngine(t), "", runOpts{clone: true, branch: tc.branch}); err != nil {
				t.Fatal(err)
			}
			calls := strings.Join(c.All(), "\n")
			plain := regexp.MustCompile(regexp.QuoteMeta(project) + `:(/work/\S+):ro,Z -w `).FindStringSubmatch(calls)
			clone := regexp.MustCompile(`-v cjx-work-fixture-\S+:(/work/\S+) -w (\S+) --userns`).FindStringSubmatch(calls)
			if plain == nil || clone == nil || clone[1] != plain[1] || clone[2] != plain[1]+tc.below {
				t.Errorf("runSandbox without a clone mounted %q and with branch %q %q, want the same path and work in it%s: %s",
					plain, tc.branch, clone, tc.below, calls)
			}
		})
	}
}

// --branch without --clone has no clone to work in.
func TestRunRefusesBranchWithoutClone(t *testing.T) {
	err := runSandbox(t.Context(), mustEngine(t), "", runOpts{branch: "retry"})
	if want := "--branch needs --clone"; err == nil || err.Error() != want {
		t.Errorf("runSandbox with --branch retry and no --clone = %v, want %q", err, want)
	}
}

// A branch name Git refuses fails before cjx builds or starts anything.
func TestRunRefusesABadBranchName(t *testing.T) {
	t.Chdir(newRepo(t))
	err := runSandbox(t.Context(), mustEngine(t), "", runOpts{clone: true, branch: "a..b"})
	if want := `--branch "a..b" is no valid branch name`; err == nil || err.Error() != want {
		t.Errorf("runSandbox with --branch a..b = %v, want %q", err, want)
	}
}

// --rw with --clone on, from the flag or settings.toml, has no project to mount.
func TestRunRefusesRWWithClone(t *testing.T) {
	err := runSandbox(t.Context(), mustEngine(t), "", runOpts{clone: true, rw: true})
	if want := "--rw needs --clone=false"; err == nil || err.Error() != want {
		t.Errorf("runSandbox with clone and rw = %v, want %q", err, want)
	}
}

// --clone=false turns off the clone that settings.toml turns on, so --rw may join it.
func TestRunAcceptsRWWithCloneOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cmd := runCmd()
	args := []string{"--clone=false", "--rw"}
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		t.Errorf("cjx run %v: flag groups = %v, want nil", args, err)
	}
}

// settings.toml decides what --vm and --clone default to.
func TestRunFlagsDefaultToSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(config.Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(config.SettingsFile), []byte("vm = true\nclone = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	flags := runCmd().Flags()
	for _, tc := range []struct{ name string }{{"vm"}, {"clone"}} {
		t.Run(tc.name, func(t *testing.T) {
			if got := flags.Lookup(tc.name).DefValue; got != "true" {
				t.Errorf("runCmd() default of --%s with %s = true in settings.toml = %s, want true", tc.name, tc.name, got)
			}
		})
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

// newRepo creates an empty repository and returns its path. It skips the test
// without git.
func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "--quiet", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return repo
}

// gitValue returns one setting of the repository at repo.
func gitValue(t *testing.T, repo, key string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "config", key).Output()
	if err != nil {
		t.Fatalf("git config %s: %v", key, err)
	}
	return strings.TrimSpace(string(out))
}

// The first start adds the remote, and tags stay out of a fetch from it.
func TestSetRemoteAddsTheRemote(t *testing.T) {
	repo := newRepo(t)
	if err := setRemote(t.Context(), repo, "cjx-claude", "cjx::cjx-work-claude-x"); err != nil {
		t.Fatal(err)
	}
	if got := gitValue(t, repo, "remote.cjx-claude.url"); got != "cjx::cjx-work-claude-x" {
		t.Errorf("remote.cjx-claude.url = %q, want cjx::cjx-work-claude-x", got)
	}
	if got := gitValue(t, repo, "remote.cjx-claude.tagOpt"); got != "--no-tags" {
		t.Errorf("remote.cjx-claude.tagOpt = %q, want --no-tags", got)
	}
}

// A remote that points elsewhere is pointed back at the clone, tags included.
func TestSetRemoteCorrectsTheURL(t *testing.T) {
	repo := newRepo(t)
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "cjx-claude", "cjx::old").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}
	if err := setRemote(t.Context(), repo, "cjx-claude", "cjx::cjx-work-claude-x"); err != nil {
		t.Fatal(err)
	}
	if got := gitValue(t, repo, "remote.cjx-claude.url"); got != "cjx::cjx-work-claude-x" {
		t.Errorf("remote.cjx-claude.url = %q, want cjx::cjx-work-claude-x", got)
	}
	if got := gitValue(t, repo, "remote.cjx-claude.tagOpt"); got != "--no-tags" {
		t.Errorf("remote.cjx-claude.tagOpt = %q, want --no-tags", got)
	}
}

// A remote added by hand with the right URL also keeps the agent's tags out.
func TestSetRemoteKeepsTagsOutOfAHandMadeRemote(t *testing.T) {
	repo := newRepo(t)
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "cjx-claude", "cjx::cjx-work-claude-x").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}
	if err := setRemote(t.Context(), repo, "cjx-claude", "cjx::cjx-work-claude-x"); err != nil {
		t.Fatal(err)
	}
	if got := gitValue(t, repo, "remote.cjx-claude.tagOpt"); got != "--no-tags" {
		t.Errorf("remote.cjx-claude.tagOpt = %q, want --no-tags", got)
	}
}

// A later start finds the remote as it left it and changes nothing.
func TestSetRemoteKeepsARemoteThatFits(t *testing.T) {
	repo := newRepo(t)
	for range 2 {
		if err := setRemote(t.Context(), repo, "cjx-claude", "cjx::cjx-work-claude-x"); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("git", "-C", repo, "config", "--get-regexp", `^remote\.cjx-claude\.`).Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "remote.cjx-claude.url cjx::cjx-work-claude-x\n" +
		"remote.cjx-claude.fetch +refs/heads/*:refs/remotes/cjx-claude/*\n" +
		"remote.cjx-claude.tagopt --no-tags\n"
	if string(out) != want {
		t.Errorf("remote config after two starts =\n%s\nwant\n%s", out, want)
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
