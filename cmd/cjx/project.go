package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
)

// workingDir returns the working directory free of symlinks, as Git names the
// top of a repository.
func workingDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(cwd)
}

// projectInSandbox returns where a session has the project at dir. Agents keep
// their sessions apart by path, so each project has one of its own, the same
// with and without a clone, and the host's path stays out of the sandbox.
func projectInSandbox(dir string) string { return engine.WorkMount + "/" + projectName(dir) }

// unsafeNameRE matches what Podman refuses in a volume name.
var unsafeNameRE = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// projectName names the project at dir. The hash keeps two projects with the
// same directory name apart.
func projectName(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return unsafeNameRE.ReplaceAllString(filepath.Base(dir), "-") + "-" + hex.EncodeToString(sum[:4])
}
