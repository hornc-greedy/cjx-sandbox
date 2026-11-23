package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
)

// A clone replaces the project mount, and the agent commits as the host user.
func TestBuildRunArgsWithAClone(t *testing.T) {
	args := strings.Join(buildRunArgs(mustEngine(t), sandboxRun{
		Agent: config.Agent{Name: "test", Binary: "/bin/test"}, Workdir: "/tmp/cwd",
		WorkVolume: "cjx-work-test-x-1",
		GitEnv:     identityEnv(cloneSource{Name: "Ada", Email: "ada@example.com"}),
	}), " ")
	for _, want := range []string{
		"-v cjx-work-test-x-1:/work -w /work/tree",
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
