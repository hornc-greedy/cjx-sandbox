package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/gofrs/flock"
)

// A cloneSource is the host repository --clone copies, and who commits in it.
type cloneSource struct {
	Root   string // top-level directory of the repository
	Branch string // the branch checked out there
	Name   string // user.name, empty when unset
	Email  string // user.email, empty when unset
}

// findCloneSource reads the repository the working directory is in.
func findCloneSource(ctx context.Context) (cloneSource, error) {
	root, err := gitOutput(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return cloneSource{}, fmt.Errorf("--clone needs a Git repository, --clone=false mounts the project instead: %w", err)
	}
	branch, err := gitOutput(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return cloneSource{}, fmt.Errorf("--clone needs a checked-out branch: %w", err)
	}
	name, err := gitConfig(ctx, "user.name")
	if err != nil {
		return cloneSource{}, err
	}
	email, err := gitConfig(ctx, "user.email")
	if err != nil {
		return cloneSource{}, err
	}
	return cloneSource{Root: root, Branch: branch, Name: name, Email: email}, nil
}

// gitConfig returns the value of a Git setting, empty when it is unset. git
// config exits with status 1 for a key that is not set.
func gitConfig(ctx context.Context, key string) (string, error) {
	value, err := gitOutput(ctx, "config", key)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", key, err)
	}
	return value, nil
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

// unsafeNameRE matches what Podman refuses in a volume name.
var unsafeNameRE = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// workVolumeName names the clone of one project for one agent. The hash keeps
// two projects with the same directory name apart.
func workVolumeName(a config.Agent, root string) string {
	sum := sha256.Sum256([]byte(root))
	project := unsafeNameRE.ReplaceAllString(filepath.Base(root), "-")
	return "cjx-work-" + a.Name + "-" + project + "-" + hex.EncodeToString(sum[:4])
}

// A workClone is the clone a session works in.
type workClone struct {
	Volume   string
	Worktree string       // the session's worktree in the volume
	lock     *flock.Flock // held while the session runs
}

// prepareClone brings the checked-out branch into the agent's clone as
// host/<branch> and holds the session's worktree. The first start on a branch
// also checks it out for the agent. An empty branch stands for the host's.
func prepareClone(ctx context.Context, e *engine.Engine, a config.Agent, src cloneSource, branch string) (workClone, error) {
	volume := workVolumeName(a, src.Root)
	c := sessionCheckout(src, branch)
	lock, err := lockWorktree(volume, c.Dir)
	if err != nil {
		return workClone{}, err
	}
	if err := engine.CreateWorkVolume(ctx, e, volume, src.Root); err != nil {
		return workClone{}, err
	}
	if err := pushBranch(ctx, e, volume, "refs/heads/"+src.Branch); err != nil {
		return workClone{}, err
	}
	if err := engine.AddWorktree(ctx, e, volume, image.Base, c); err != nil {
		return workClone{}, err
	}
	if err := setRemote(ctx, src.Root, remoteName(a.Name), "cjx::"+volume); err != nil {
		return workClone{}, err
	}
	if _, err := exec.LookPath(gitRemoteHelper); err != nil {
		ui.Warnf("warning: git fetch %s needs %s, which cjx install adds\n", remoteName(a.Name), gitRemoteHelper)
	}
	return workClone{Volume: volume, Worktree: c.Dir, lock: lock}, nil
}

// remoteName names the remote in the host repository that fetches from the
// clone of agent.
func remoteName(agent string) string { return "cjx-" + agent }

// setRemote points the remote name in the repository at root to url and adds
// it when it is missing. Tags the agent makes stay out of a fetch. git remote
// get-url exits with status 2 for a remote that does not exist.
func setRemote(ctx context.Context, root, name, url string) error {
	current, err := gitOutput(ctx, "-C", root, "remote", "get-url", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 {
		if _, err := gitOutput(ctx, "-C", root, "remote", "add", "--no-tags", name, url); err != nil {
			return fmt.Errorf("add the remote %s: %w", name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the remote %s: %w", name, err)
	}
	if current != url {
		if _, err := gitOutput(ctx, "-C", root, "remote", "set-url", name, url); err != nil {
			return fmt.Errorf("point the remote %s at %s: %w", name, url, err)
		}
	}
	if _, err := gitOutput(ctx, "-C", root, "config", "remote."+name+".tagOpt", "--no-tags"); err != nil {
		return fmt.Errorf("keep tags of %s out: %w", name, err)
	}
	return nil
}

// sessionCheckout returns the worktree of a session, the host's branch in the
// tree or a branch of its own that starts at the host's.
func sessionCheckout(src cloneSource, branch string) engine.Checkout {
	start := "host/" + src.Branch
	if branch == "" {
		return engine.Checkout{Dir: engine.Worktree, Branch: src.Branch, Start: start}
	}
	return engine.Checkout{Dir: engine.BranchWorktree(branch), Branch: branch, Start: start}
}

// lockDir holds the worktree locks of the clone on volume.
func lockDir(volume string) string { return filepath.Join(config.CacheDir(), "work", volume) }

// lockWorktree keeps every other session out of the worktree at dir until the
// lock is released. The lock goes with the process, so a crash frees it.
func lockWorktree(volume, dir string) (*flock.Flock, error) {
	file := filepath.Join(lockDir(volume), strings.TrimPrefix(dir, engine.WorkMount+"/")+".lock")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(file)
	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	if !locked {
		return nil, fmt.Errorf("a session already works in %s, give this one a branch of its own with --branch <name>", dir)
	}
	return lock, nil
}

// validateBranchName refuses a name Git does not accept for a branch.
func validateBranchName(ctx context.Context, name string) error {
	if _, err := gitOutput(ctx, "check-ref-format", "--branch", name); err != nil {
		return fmt.Errorf("--branch %q is no valid branch name", name)
	}
	return nil
}

// identityEnv returns the variables that give commits in the clone the host's
// Git identity.
func identityEnv(src cloneSource) []string {
	var env []string
	if src.Name != "" {
		env = append(env, "GIT_AUTHOR_NAME="+src.Name, "GIT_COMMITTER_NAME="+src.Name)
	}
	if src.Email != "" {
		env = append(env, "GIT_AUTHOR_EMAIL="+src.Email, "GIT_COMMITTER_EMAIL="+src.Email)
	}
	return env
}
