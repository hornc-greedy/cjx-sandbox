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
