package main

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
)

// unsafeNameRE matches what Podman refuses in a volume name.
var unsafeNameRE = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

// projectName names the project at dir. The hash keeps two projects with the
// same directory name apart.
func projectName(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return unsafeNameRE.ReplaceAllString(filepath.Base(dir), "-") + "-" + hex.EncodeToString(sum[:4])
}
