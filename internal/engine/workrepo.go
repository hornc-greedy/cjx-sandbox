package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// WorkMount is where the projects of a sandbox are, and where a helper container
// mounts a work volume.
const WorkMount = "/work"

// worktreesDir holds the worktrees of the sessions on a branch of their own,
// below the clone.
const worktreesDir = ".worktrees"

// A Checkout is where one session works in the clone.
type Checkout struct {
	Project    string // where the session mounts the clone
	HostBranch string // the host's branch, checked out in Project
	Branch     string // the session's own branch, empty on the host's
}

// Dir returns the worktree of the session.
func (c Checkout) Dir() string {
	if c.Branch == "" {
		return c.Project
	}
	return c.Project + "/" + worktreesDir + "/" + c.Branch
}

// receiveBundleScript keeps the repository on the work volume. git init leaves
// an existing repository as it is. git fetch reads a bundle from a file only, so
// stdin is stored first. Only branches arrive, under refs/remotes/host/, and no
// tags. Maintenance would prune the worktrees, whose paths exist in a session
// only.
const receiveBundleScript = `set -e
cat > /tmp/project.bundle
git init --quiet ` + WorkMount + `
git -C ` + WorkMount + ` fetch --quiet --no-tags --no-auto-maintenance /tmp/project.bundle '+refs/heads/*:refs/remotes/host/*'`

// ReceiveBundle fetches the branches of the git bundle read from r into the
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

// RemoveWorkVolume removes the clone on volume. Podman refuses while a session
// has it mounted.
func RemoveWorkVolume(ctx context.Context, e *Engine, volume string) error {
	if out, err := e.Output(ctx, "volume", "rm", volume); err != nil {
		return fmt.Errorf("remove %s: %w\n%s", volume, err, out)
	}
	return nil
}

// A WorkVolume is a clone and the host project it clones.
type WorkVolume struct {
	Name    string
	Project string // the project's path on the host
}

// WorkVolumes lists the work volume of every project and agent. The labels come
// from the JSON listing, since the template of volume ls does not index them.
func (e *Engine) WorkVolumes(ctx context.Context) ([]WorkVolume, error) {
	cmd := exec.CommandContext(ctx, bin, "volume", "ls", "--filter", "label="+WorkVolumeLabel, "--format", "json")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list the work volumes: %w\n%s", err, stderr.String())
	}
	var listed []struct {
		Name   string
		Labels map[string]string
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, fmt.Errorf("read the list of work volumes: %w", err)
	}
	volumes := make([]WorkVolume, 0, len(listed))
	for _, v := range listed {
		volumes = append(volumes, WorkVolume{Name: v.Name, Project: v.Labels[WorkVolumeLabel]})
	}
	return volumes, nil
}

// Branches returns the tip of every branch in the clone on volume, keyed by
// branch name.
func Branches(ctx context.Context, e *Engine, volume, image string) (map[string]string, error) {
	cmd := exec.CommandContext(ctx, bin, e.branchesArgs(volume, image)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read the branches of %s: %w\n%s", volume, err, stderr.String())
	}
	branches := map[string]string{}
	for line := range strings.Lines(string(out)) {
		tip, name, _ := strings.Cut(strings.TrimRight(line, "\n"), " ")
		branches[name] = tip
	}
	return branches, nil
}

// checkOutScript checks out each branch once, the host's in the clone itself and
// the session's own in a worktree. Later starts leave the agent's files and
// branches as they are. A clone has no index before its first checkout.
const checkOutScript = `set -e
if [ ! -e .git/index ]; then
	echo /` + worktreesDir + `/ >> .git/info/exclude
	git checkout --quiet -b "$1" "host/$1"
fi
if [ -n "$2" ] && [ ! -e "$3" ]; then
	git worktree add --quiet -b "$2" "$3" "host/$1"
fi`

// CheckOut gives the clone on volume the branches of c, unless it has them.
func CheckOut(ctx context.Context, e *Engine, volume, image string, c Checkout) error {
	if out, err := e.Output(ctx, e.checkOutArgs(volume, image, c)...); err != nil {
		return fmt.Errorf("check out %s in %s: %w\n%s", c.Dir(), volume, err, out)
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
		"--entrypoint", "git-upload-pack", image, WorkMount)
}

// branchesArgs returns the run arguments that list the clone's branches. The
// volume is mounted read-only.
func (e *Engine) branchesArgs(volume, image string) []string {
	args := []string{"run", "--rm", "--network", "none"}
	args = append(args, identity...)
	args = append(args, e.SecurityArgs()...)
	return append(args, "-v", volume+":"+WorkMount+":ro", "--entrypoint", "git", image,
		"-C", WorkMount, "for-each-ref", "--format=%(objectname) %(refname:short)", "refs/heads")
}

// checkOutArgs returns the run arguments of the checkout. The volume is mounted
// where the session has it, since Git records the absolute path of a worktree.
// Path and branches reach the script as arguments, never as script text.
func (e *Engine) checkOutArgs(volume, image string, c Checkout) []string {
	args := []string{"run", "--rm", "--network", "none"}
	args = append(args, identity...)
	args = append(args, e.SecurityArgs()...)
	return append(args, "-v", volume+":"+c.Project, "-w", c.Project,
		"--entrypoint", "sh", image, "-c", checkOutScript, "sh", c.HostBranch, c.Branch, c.Dir())
}
