package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// Two projects with the same directory name get two paths.
func TestProjectInSandboxKeepsProjectsApart(t *testing.T) {
	one, two := projectInSandbox("/home/u/work/site"), projectInSandbox("/home/u/other/site")
	if one == two {
		t.Errorf("projectInSandbox of /home/u/work/site and /home/u/other/site = %s, want different paths", one)
	}
}

// The path shows the name of the project and nothing of the host around it.
func TestProjectInSandboxHidesTheHostPath(t *testing.T) {
	got := projectInSandbox("/home/ada/work/my site")
	if want := "/work/my-site-"; !strings.HasPrefix(got, want) || strings.Contains(got, "ada") {
		t.Errorf("projectInSandbox(/home/ada/work/my site) = %s, want prefix %s and no ada", got, want)
	}
}

// A session works in the project's own path, however the directory is reached.
func TestRunWorksInThePathOfTheProject(t *testing.T) {
	runFixture(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(link)
	c := enginetest.Fake(t, "image inspect --format=>sha256:1"+
		";logs=>Accepting HTTP Socket connections at conn13"+
		";network inspect=>10.89.0.0/24"+
		";inspect --format=>10.89.0.7")
	if err := runSandbox(t.Context(), mustEngine(t), "", runOpts{}); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(c.All(), "\n")
	mount := regexp.MustCompile(regexp.QuoteMeta(project) + `:(/work/\S+):ro,Z -w (\S+) `).FindStringSubmatch(calls)
	if mount == nil || mount[1] != mount[2] {
		t.Errorf("runSandbox in %s mounted and worked in %q, want %s mounted below /work and that directory: %s", link, mount, project, calls)
	}
}
