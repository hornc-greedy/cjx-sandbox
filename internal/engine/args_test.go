package engine

import (
	"slices"
	"testing"
)

// A build names its file, so the build context needs no Dockerfile.
func TestBuildArgsAlwaysNameTheContainerfile(t *testing.T) {
	for _, e := range []*Engine{podman()} {
		args := e.BuildArgs(Build{Tag: "t", Containerfile: "/ctx/Containerfile", Context: "/ctx"})
		i := slices.Index(args, "-f")
		if i < 0 || args[i+1] != "/ctx/Containerfile" {
			t.Errorf("%s: build does not name the containerfile: %v", e.bin, args)
		}
	}
}

func TestProxyArgs(t *testing.T) {
	for _, e := range []*Engine{podman()} {
		got := e.ProxyArgs()
		if !slices.Contains(got, "HTTPS_PROXY") {
			t.Errorf("%s: proxy not named, got %v", e.bin, got)
		}
		if !slices.Contains(got, "NO_PROXY=localhost,127.0.0.1") {
			t.Errorf("%s: NO_PROXY must stay minimal, got %v", e.bin, got)
		}
	}
}

// Both ends have to mount at /home/agent: that is the only path the image owns
// with the uid the agent runs as, so the runtime's copy-up hands the extracting
// tar a directory it may write to. The source must be read-only.
func TestTarArgsMountWhereTheImageOwnsTheDirectory(t *testing.T) {
	for _, e := range []*Engine{podman()} {
		e.identity = []string{"--user", "1000:1000"}
		read := e.tarReadArgs("cjx-home-claude-sub", "localhost/cjx-base:latest")
		if !slices.Contains(read, "cjx-home-claude-sub:/home/agent:ro") {
			t.Errorf("%s: source not mounted read-only at the image's home: %v", e.bin, read)
		}
		if !slices.Contains(read, "-cf") || read[len(read)-1] != "." {
			t.Errorf("%s: source does not stream its whole content: %v", e.bin, read)
		}
		write := e.tarWriteArgs("cjx-home-claude-sub", "localhost/cjx-base:latest")
		if !slices.Contains(write, "cjx-home-claude-sub:/home/agent") {
			t.Errorf("%s: target not mounted at the image's home: %v", e.bin, write)
		}
		if !slices.Contains(write, "-i") {
			t.Errorf("%s: target cannot read the stream without -i: %v", e.bin, write)
		}
		for _, args := range [][]string{read, write} {
			i := slices.Index(args, "--entrypoint")
			if i < 0 || args[i+1] != "tar" {
				t.Errorf("%s: image entrypoint not bypassed: %v", e.bin, args)
			}
			if !slices.Contains(args, "--user") {
				t.Errorf("%s: tar does not run as the agent user: %v", e.bin, args)
			}
			if !slices.Contains(args, "--rm") {
				t.Errorf("%s: transfer container outlives the transfer: %v", e.bin, args)
			}
		}
	}
}
