package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
)

func installCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Copy the cjx binary into ~/.local/bin",
		// The menu belongs to the binary that was just replaced.
		Annotations: map[string]string{menuEnds: ""},
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := installSelf(); err != nil {
				return err
			}
			fmt.Println("\nInstall complete. Run `cjx run` to start.")
			return nil
		},
	}
}

func installSelf() error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dst := filepath.Join(home, ".local", "bin", "cjx")
	if src == dst {
		fmt.Printf("cjx already at %s\n", dst)
		return nil
	}
	// User bin directories are world-traversable by convention.
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil { //nolint:gosec
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	// Overwriting a running binary fails with ETXTBSY. The rename also keeps the
	// old cjx if the write fails.
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, data, 0o755); err != nil { //nolint:gosec // executable
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	if err := linkGitRemoteHelper(filepath.Dir(dst)); err != nil {
		return err
	}
	fmt.Printf("Installed cjx %s at %s\n", Version, dst)
	hintPath(filepath.Dir(dst))
	return nil
}

// linkGitRemoteHelper puts git-remote-cjx beside cjx, where Git finds it on PATH
// for a cjx:: remote. The link is relative, so it follows cjx wherever dir is.
func linkGitRemoteHelper(dir string) error {
	link := filepath.Join(dir, gitRemoteHelper)
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink("cjx", link)
}

func hintPath(dir string) {
	if slices.Contains(filepath.SplitList(os.Getenv("PATH")), dir) {
		return
	}
	fmt.Printf("\n%s is not in your PATH. Add this to ~/.bashrc or ~/.zshrc:\n", dir)
	fmt.Printf("    export PATH=\"$HOME/.local/bin:$PATH\"\n")
}

func removeSelf() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".local", "bin")
	for _, name := range []string{gitRemoteHelper, "cjx"} {
		path := filepath.Join(dir, name)
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			ui.Warnf("warning: remove %s: %v\n", path, err)
			return
		}
	}
	fmt.Printf("Removed cjx binary at %s\n", filepath.Join(dir, "cjx"))
}
