package engine

import (
	"slices"
	"testing"
)

// A build names its file, so the build context needs no Dockerfile.
func TestBuildArgsAlwaysNameTheContainerfile(t *testing.T) {
	e := New()
	args := e.BuildArgs(Build{Tag: "t", Containerfile: "/ctx/Containerfile", Context: "/ctx"})
	i := slices.Index(args, "-f")
	if i < 0 || args[i+1] != "/ctx/Containerfile" {
		t.Errorf("build does not name the containerfile: %v", args)
	}
}

func TestProxyArgs(t *testing.T) {
	e := New()
	got := e.ProxyArgs()
	if !slices.Contains(got, "HTTPS_PROXY") {
		t.Errorf("proxy not named, got %v", got)
	}
	if !slices.Contains(got, "NO_PROXY=localhost,127.0.0.1") {
		t.Errorf("NO_PROXY must stay minimal, got %v", got)
	}
}

// Both ends have to mount at /home/agent: that is the only path the image owns
// with the uid the agent runs as, so the runtime's copy-up hands the extracting
// tar a directory it may write to. The source must be read-only.
func TestTarArgsMountWhereTheImageOwnsTheDirectory(t *testing.T) {
	e := New()
	read := e.tarReadArgs("cjx-home-claude-sub", "localhost/cjx-base:latest")
	if !slices.Contains(read, "cjx-home-claude-sub:/home/agent:ro") {
		t.Errorf("source not mounted read-only at the image's home: %v", read)
	}
	if !slices.Contains(read, "-cf") || read[len(read)-1] != "." {
		t.Errorf("source does not stream its whole content: %v", read)
	}
	write := e.tarWriteArgs("cjx-home-claude-sub", "localhost/cjx-base:latest")
	if !slices.Contains(write, "cjx-home-claude-sub:/home/agent") {
		t.Errorf("target not mounted at the image's home: %v", write)
	}
	if !slices.Contains(write, "-i") {
		t.Errorf("target cannot read the stream without -i: %v", write)
	}
	for _, args := range [][]string{read, write} {
		i := slices.Index(args, "--entrypoint")
		if i < 0 || args[i+1] != "tar" {
			t.Errorf("image entrypoint not bypassed: %v", args)
		}
		if !slices.Contains(args, "--userns") {
			t.Errorf("tar does not run as the agent user: %v", args)
		}
		if !slices.Contains(args, "--rm") {
			t.Errorf("transfer container outlives the transfer: %v", args)
		}
	}
}
