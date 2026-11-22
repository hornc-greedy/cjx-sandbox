package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
)

// gitRemoteHelper is the program Git runs for a remote URL cjx::<volume>.
const gitRemoteHelper = "git-remote-cjx"

// serveGitRemote speaks Git's remote helper protocol for a work volume. A fetch
// connects to git-upload-pack in a container. A push sends a branch into the
// clone as host/<branch>, so it can touch nothing the agent made.
func serveGitRemote(ctx context.Context, volume string, in io.Reader, out io.Writer) error {
	e := engine.New()
	r := bufio.NewReader(in)
	for {
		line, err := r.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch line = strings.TrimSuffix(line, "\n"); {
		case line == "capabilities":
			_, err = fmt.Fprint(out, "connect\npush\n\n")
		case line == "connect git-upload-pack":
			if _, err := fmt.Fprint(out, "\n"); err != nil {
				return err
			}
			return engine.UploadPack(ctx, e, volume, image.Base, r, out)
		case strings.HasPrefix(line, "connect "):
			// Git then pushes through the push command instead.
			_, err = fmt.Fprint(out, "fallback\n")
		case line == "list for-push":
			_, err = fmt.Fprint(out, "\n")
		case strings.HasPrefix(line, "push "):
			err = pushBatch(ctx, e, volume, line, r, out)
		case line == "":
			return nil
		default:
			return fmt.Errorf("%s: unsupported command %q", gitRemoteHelper, line)
		}
		if err != nil {
			return err
		}
	}
}

// pushBatch answers one batch of push commands, first through the blank line.
func pushBatch(ctx context.Context, e *engine.Engine, volume, first string, r *bufio.Reader, out io.Writer) error {
	for line := first; line != ""; {
		src, dst, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(line, "push "), "+"), ":")
		var err error
		if src == dst {
			err = pushBranch(ctx, e, volume, src)
		} else {
			err = fmt.Errorf("a branch arrives under its own name, push %s:%s", src, src)
		}
		reply := fmt.Sprintf("ok %s\n", dst)
		if err != nil {
			reply = fmt.Sprintf("error %s %s\n", dst, strings.ReplaceAll(err.Error(), "\n", " "))
		}
		if _, err := fmt.Fprint(out, reply); err != nil {
			return err
		}
		next, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSuffix(next, "\n")
	}
	_, err := fmt.Fprint(out, "\n")
	return err
}

// pushBranch bundles a branch of the repository Git runs the helper in and
// fetches it into the clone, where it arrives as host/<branch>.
func pushBranch(ctx context.Context, e *engine.Engine, volume, src string) error {
	branch, ok := strings.CutPrefix(src, "refs/heads/")
	if !ok {
		return fmt.Errorf("push a branch, not %s", src)
	}
	bundle := exec.CommandContext(ctx, "git", "bundle", "create", "--quiet", "-", src)
	bundle.Stderr = os.Stderr
	data, err := bundle.StdoutPipe()
	if err != nil {
		return err
	}
	if err := bundle.Start(); err != nil {
		return err
	}
	if err := engine.ReceiveBundle(ctx, e, volume, image.Base, data); err != nil {
		// git bundle may still be writing, and only a closed pipe ends it.
		_ = data.Close()
		_ = bundle.Wait()
		return err
	}
	if err := bundle.Wait(); err != nil {
		return fmt.Errorf("bundle %s: %w", src, err)
	}
	fmt.Fprintf(os.Stderr, "%s arrived in the clone as host/%s\n", src, branch)
	return nil
}
