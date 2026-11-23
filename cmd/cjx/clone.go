package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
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
		return cloneSource{}, fmt.Errorf("--clone needs a Git repository: %w", err)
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

// prepareClone brings the checked-out branch into the agent's clone as
// host/<branch>. The first start also checks it out for the agent.
func prepareClone(ctx context.Context, e *engine.Engine, a config.Agent, src cloneSource) (string, error) {
	volume := workVolumeName(a, src.Root)
	if err := engine.CreateWorkVolume(ctx, e, volume, src.Root); err != nil {
		return "", err
	}
	if err := pushBranch(ctx, e, volume, "refs/heads/"+src.Branch); err != nil {
		return "", err
	}
	return volume, engine.AddWorktree(ctx, e, volume, image.Base, src.Branch)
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
