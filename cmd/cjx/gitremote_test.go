package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// Git asks what the helper can do, and a push it hands to the push command
// rather than to a receive-pack in the clone.
func TestGitRemoteCapabilities(t *testing.T) {
	var out strings.Builder
	in := "capabilities\nconnect git-receive-pack\nlist for-push\n\n"
	if err := serveGitRemote(t.Context(), "v", strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if want := "connect\npush\n\nfallback\n\n"; out.String() != want {
		t.Errorf("serveGitRemote(%q) replied %q, want %q", in, out.String(), want)
	}
}

// Git is gone once a reply cannot be written, so the helper stops there.
func TestGitRemoteStopsWhenAReplyFails(t *testing.T) {
	// No engine may run after the failed reply.
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name, in string
	}{
		{"capabilities", "capabilities\n"},
		{"fetch", "connect git-upload-pack\n"},
		{"push connection", "connect git-receive-pack\n"},
		{"list", "list for-push\n"},
		{"push", "push HEAD:HEAD\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, w := io.Pipe()
			if err := out.Close(); err != nil {
				t.Fatal(err)
			}
			err := serveGitRemote(t.Context(), "v", strings.NewReader(tc.in), w)
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Errorf("serveGitRemote(%q) = %v, want %v", tc.in, err, io.ErrClosedPipe)
			}
		})
	}
}

// A fetch connects Git to git-upload-pack on the work volume.
func TestGitRemoteFetchConnects(t *testing.T) {
	c := enginetest.Fake(t, "run --rm -i --pull=never=>0000")
	var out strings.Builder
	in := "connect git-upload-pack\n"
	if err := serveGitRemote(t.Context(), "cjx-work-claude-x", strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "\n0000") {
		t.Errorf("serveGitRemote(%q) replied %q, want the empty line and then the service", in, out.String())
	}
	if !c.Got("run --rm -i --pull=never --network none") {
		t.Errorf("serveGitRemote(%q) ran %v, want git-upload-pack without network", in, c.All())
	}
}

// gitRepo creates a repository with one commit on main, points the helper at
// it as Git does through GIT_DIR, and returns the path of git.
func gitRepo(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--quiet",
			"--allow-empty", "-m", "one"},
	} {
		if out, err := exec.Command(git, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	return git
}

// A pushed branch goes into the clone through a bundle.
func TestGitRemotePushSendsABranch(t *testing.T) {
	git := gitRepo(t)
	c := enginetest.Fake(t, "run --rm -i --network none=>ok")
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+filepath.Dir(git))

	var out strings.Builder
	in := "push refs/heads/main:refs/heads/main\n\n"
	if err := serveGitRemote(t.Context(), "cjx-work-claude-x", strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if want := "ok refs/heads/main\n\n"; out.String() != want {
		t.Errorf("serveGitRemote(%q) replied %q, want %q", in, out.String(), want)
	}
	if !c.Got("run --rm -i --network none") {
		t.Errorf("serveGitRemote(%q) ran %v, want the bundle received in the clone", in, c.All())
	}
}

// Anything but a branch under its own name is refused, so a push can only ever
// land under host/.
func TestGitRemotePushRefuses(t *testing.T) {
	gitRepo(t)
	for _, tc := range []struct {
		name, in, want string
	}{
		{"HEAD", "push HEAD:HEAD\n\n", "error HEAD push a branch"},
		{"another name", "push refs/heads/main:refs/heads/feature\n\n",
			"error refs/heads/feature a branch arrives under its own name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			if err := serveGitRemote(t.Context(), "cjx-work-claude-x", strings.NewReader(tc.in), &out); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(out.String(), tc.want) {
				t.Errorf("serveGitRemote(%q) replied %q, want a reply starting %q", tc.in, out.String(), tc.want)
			}
		})
	}
}
