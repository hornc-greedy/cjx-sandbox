// Command cjx runs a coding agent in a Podman or Docker sandbox.
package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev" //nolint:gochecknoglobals // -ldflags injection target

func main() {
	if err := run(); err != nil {
		// The menu runs before cobra does, so cobra cannot report its errors.
		ui.Warnf("Error: %v\n", err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "cjx",
		Short:         "Run a coding agent in a Podman or Docker sandbox",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	// The menu and --help keep the registration order.
	cobra.EnableCommandSorting = false
	root.PersistentFlags().String("engine", os.Getenv("CJX_ENGINE"),
		"container runtime to use: `podman|docker` (default: podman if installed)")
	root.AddCommand(runCmd(), statusCmd(), configCmd(), updateCmd(),
		pruneCmd(), migrateCmd(), exportCmd(), importCmd(), uninstallCmd(), installCmd())
	return root
}

// run is separate from main so its deferred calls run before os.Exit.
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Only a terminal gets the menu. Scripts and CI get the cobra help.
	if len(os.Args) > 1 || !ui.Interactive() {
		return newRoot().ExecuteContext(ctx)
	}

	m := newMenu()
	for {
		// cobra keeps the flag values of the last run.
		root := newRoot()
		args, cmd, err := m.choose(root)
		if err != nil {
			return ui.IgnoreUserAbort(err)
		}
		root.SetArgs(args)
		// A command that only reports shows its output on a screen of its own.
		var report bytes.Buffer
		_, shows := cmd.Annotations[menuShows]
		if shows {
			root.SetOut(&report)
		}
		if err := root.ExecuteContext(ctx); err != nil {
			return err
		}
		if shows && report.Len() > 0 {
			if err := ui.Note(cmd.Name(), strings.TrimRight(report.String(), "\n")); err != nil {
				return ui.IgnoreUserAbort(err)
			}
		}
		if _, ends := cmd.Annotations[menuEnds]; ends {
			return nil
		}
	}
}

// openEngine returns the engine for cmd and fails early if cjx cannot drive it.
func openEngine(cmd *cobra.Command) (*engine.Engine, error) {
	name, _ := cmd.Flags().GetString("engine")
	// The flag defaults to CJX_ENGINE. If both are empty, the last menu choice decides.
	if name == "" {
		name = config.SavedEngine()
	}
	e, err := engine.Detect(cmd.Context(), name)
	if err != nil {
		return nil, err
	}
	return e, e.Ready(cmd.Context())
}
