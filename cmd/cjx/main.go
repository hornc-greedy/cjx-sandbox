// Command cjx runs a coding agent in a Podman sandbox.
package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev" //nolint:gochecknoglobals // -ldflags injection target

func main() {
	// Git runs cjx under this name, through the link cjx install puts beside it.
	if filepath.Base(os.Args[0]) == gitRemoteHelper {
		if len(os.Args) != 3 {
			ui.Warnf("%s is run by Git for cjx:: remotes\n", gitRemoteHelper)
			os.Exit(2)
		}
		// Ctrl-C reaches Git and the helper alike, so the helper keeps the default
		// and ends with it.
		if err := serveGitRemote(context.Background(), os.Args[2], os.Stdin, os.Stdout); err != nil {
			ui.Warnf("%s: %v\n", gitRemoteHelper, err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		// The menu runs before cobra does, so cobra cannot report its errors.
		ui.Warnf("Error: %v\n", err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "cjx",
		Short:         "Run a coding agent in a Podman sandbox",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	// The menu and --help keep the registration order.
	cobra.EnableCommandSorting = false
	root.AddCommand(runCmd(), statusCmd(), cloneCmd(), configCmd(), updateCmd(),
		pruneCmd(), exportCmd(), importCmd(), uninstallCmd(), installCmd())
	return root
}

// run is separate from main so its deferred calls run before os.Exit.
func run() error {
	// A closed terminal sends SIGHUP, which would otherwise end cjx before it
	// removes the session.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	// Only a terminal gets the menu. Scripts and CI get the cobra help.
	if len(os.Args) > 1 || !ui.Interactive() {
		return newRoot().ExecuteContext(ctx)
	}

	for {
		// cobra keeps the flag values of the last run.
		root := newRoot()
		args, cmd, err := choose(root)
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
			if err := ui.Note(strings.Join(commandPath(cmd), " "), strings.TrimRight(report.String(), "\n")); err != nil {
				return ui.IgnoreUserAbort(err)
			}
		}
		if _, ends := cmd.Annotations[menuEnds]; ends {
			return nil
		}
	}
}

// openEngine returns Podman and fails early if cjx cannot drive it.
func openEngine(cmd *cobra.Command) (*engine.Engine, error) {
	e := engine.New()
	return e, e.Ready(cmd.Context())
}
