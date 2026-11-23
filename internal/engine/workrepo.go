package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
)

// WorkMount is where a container mounts a work volume.
const WorkMount = "/work"

// repoDir is the bare repository the clone mode's sessions share.
const repoDir = WorkMount + "/repo.git"

// Worktree is where a session on the host's branch works in the clone.
const Worktree = WorkMount + "/tree"

// BranchWorktree returns where a session on a branch of its own works.
func BranchWorktree(branch string) string { return WorkMount + "/branches/" + branch }

// A Checkout is the worktree of one session in the clone.
type Checkout struct {
	Dir    string // the worktree, below WorkMount
	Branch string // the branch checked out in Dir
	Start  string // where a new Branch starts, a host/ ref
}

// receiveBundleScript keeps the bare repository on the work volume. git init
// leaves an existing repository as it is. git fetch reads a bundle from a file
// only, so stdin is stored first. Only branches arrive, under
// refs/remotes/host/, and no tags.
const receiveBundleScript = `set -e
cat > /tmp/project.bundle
git init --quiet --bare ` + repoDir + `
git -C ` + repoDir + ` fetch --quiet --no-tags /tmp/project.bundle '+refs/heads/*:refs/remotes/host/*'`

// ReceiveBundle fetches the branches of the git bundle read from r into the bare
// repository on volume. The first call creates the repository.
func ReceiveBundle(ctx context.Context, e *Engine, volume, image string, r io.Reader) error {
	cmd := exec.CommandContext(ctx, bin, e.receiveBundleArgs(volume, image)...)
	cmd.Stdin = r
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("receive the project into %s: %w\n%s", volume, err, stderr.String())
	}
	return nil
}

// UploadPack serves a fetch from the repository on volume. Git's side of the
// protocol reaches git-upload-pack in the container through in and out, and
// nothing else writes to out. The volume is mounted read-only.
func UploadPack(ctx context.Context, e *Engine, volume, image string, in io.Reader, out io.Writer) error {
	cmd := exec.CommandContext(ctx, bin, e.uploadPackArgs(volume, image)...)
	cmd.Stdin, cmd.Stdout = in, out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("serve %s: %w\n%s", volume, err, stderr.String())
	}
	return nil
}

// WorkVolumeLabel holds the host project a work volume clones.
const WorkVolumeLabel = "cjx.project"

// CreateWorkVolume creates the work volume for the project at path, or keeps
// the one already there.
func CreateWorkVolume(ctx context.Context, e *Engine, volume, path string) error {
	out, err := e.Output(ctx, "volume", "create", "--ignore",
		"--label", WorkVolumeLabel+"="+path, volume)
	if err != nil {
		return fmt.Errorf("create %s: %w\n%s", volume, err, out)
	}
	return nil
}

// addWorktreeScript checks out a branch once. Later starts leave the agent's
// tree and branch as they are.
const addWorktreeScript = `[ -e "$1" ] || git -C ` + repoDir + ` worktree add --quiet -b "$2" "$1" "$3"`

// AddWorktree gives the clone on volume the worktree of c, unless it has one.
func AddWorktree(ctx context.Context, e *Engine, volume, image string, c Checkout) error {
	if out, err := e.Output(ctx, e.addWorktreeArgs(volume, image, c)...); err != nil {
		return fmt.Errorf("check out %s in %s: %w\n%s", c.Branch, volume, err, out)
	}
	return nil
}

// receiveBundleArgs returns the run arguments of the fetch, which has no
// network. Podman gives a fresh volume to the container user on its first
// mount, so the agent user owns the repository.
func (e *Engine) receiveBundleArgs(volume, image string) []string {
	args := []string{"run", "--rm", "-i", "--network", "none", "--tmpfs", "/tmp"}
	args = append(args, identity...)
	args = append(args, e.SecurityArgs()...)
	return append(args, "-v", volume+":"+WorkMount,
		"--entrypoint", "sh", image, "-c", receiveBundleScript)
}

// uploadPackArgs returns the run arguments of git-upload-pack. They never pull
// an image, since a pull would print onto the protocol. GIT_PROTOCOL holds the
// protocol version Git asked for.
func (e *Engine) uploadPackArgs(volume, image string) []string {
	args := []string{"run", "--rm", "-i", "--pull=never", "--network", "none", "-e", "GIT_PROTOCOL"}
	args = append(args, identity...)
	args = append(args, e.SecurityArgs()...)
	return append(args, "-v", volume+":"+WorkMount+":ro",
		"--entrypoint", "git-upload-pack", image, repoDir)
}

// addWorktreeArgs returns the run arguments of the checkout. Path and branches
// reach the script as arguments, never as script text.
func (e *Engine) addWorktreeArgs(volume, image string, c Checkout) []string {
	args := []string{"run", "--rm", "--network", "none"}
	args = append(args, identity...)
	args = append(args, e.SecurityArgs()...)
	return append(args, "-v", volume+":"+WorkMount,
		"--entrypoint", "sh", image, "-c", addWorktreeScript, "sh", c.Dir, c.Branch, c.Start)
}
