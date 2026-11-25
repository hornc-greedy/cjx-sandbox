package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/credential"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
)

func uninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the sandbox images, sessions, and (optionally) your saved agent data",
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := openEngine(cmd)
			if err != nil {
				return err
			}
			// Ask first, so a failed prompt removes nothing.
			volumes := e.Names(engine.Volume, config.VolumePrefix)
			agents, agentsErr := config.LoadAgents()
			// Like the rest of uninstall, clones that cannot be listed only warn.
			clones, err := listClones(cmd.Context(), e, agents)
			if err != nil {
				ui.Warnf("warning: clones kept, they cannot be listed: %v\n", err)
			}
			picked, err := uninstallTargets(volumes, clones)
			if errors.Is(err, ui.ErrAborted) {
				fmt.Println("\nAborted; nothing was removed.")
				return nil
			}
			if err != nil {
				return err
			}

			removeAll(e, engine.Container, firewall.SquidContainerPrefix)
			removeAll(e, engine.Container, firewall.AgentContainerPrefix)
			removeAll(e, engine.Network, firewall.NetworkPrefix)
			// The sessions are gone, so no clone is mounted any more.
			if slices.Contains(picked, uninstallClones) {
				removeWorkVolumes(cmd.Context(), e, clones)
			}
			// A remote stops working without cjx, so it goes either way.
			removeRemotes(cmd.Context(), clones)
			removeAll(e, engine.Image, image.UserPrefix)
			removeAll(e, engine.Image, image.AgentPrefix)
			e.Remove(engine.Image, image.MCP)
			e.Remove(engine.Image, image.Tools)
			e.Remove(engine.Image, image.Base)
			e.Remove(engine.Image, image.Firewall)

			if slices.Contains(picked, uninstallState) {
				_ = os.RemoveAll(config.CacheDir())
			}
			if slices.Contains(picked, uninstallVolumes) {
				for _, v := range volumes {
					e.Remove(engine.Volume, v)
				}
			}
			if slices.Contains(picked, uninstallConfig) {
				// The keyring outlives the directory, so its entries go by name.
				if agentsErr != nil {
					ui.Warnf("warning: keyring entries kept, the agents do not load: %v\n", agentsErr)
				}
				for _, c := range modeCredentials(agents) {
					_ = credential.Delete(c.Name)
				}
				_ = os.RemoveAll(config.Path())
			}
			removeSelf()
			fmt.Println("\nUninstall complete.")
			return nil
		},
	}
}

// removeAll removes every object of the kind whose name starts with prefix.
func removeAll(e *engine.Engine, kind engine.Object, prefix string) {
	for _, name := range e.Names(kind, prefix) {
		e.Remove(kind, name)
	}
}

// Values of the uninstall multi-select.
const (
	uninstallState   = "state"
	uninstallVolumes = "volumes"
	uninstallClones  = "clones"
	uninstallConfig  = "config"
)

// uninstallTargets asks what to delete beyond images, containers and networks.
// Nothing is preselected, since every entry destroys user data.
func uninstallTargets(volumes []string, clones []clone) ([]string, error) {
	opts := []ui.Option{
		{Label: "Cache directory   " + config.CacheDir(), Value: uninstallState},
	}
	if len(volumes) > 0 {
		opts = append(opts, ui.Option{
			Label: fmt.Sprintf(
				"Saved agent data  %d volume(s) with login, settings and history", len(volumes)),
			Value: uninstallVolumes,
		})
	}
	if len(clones) > 0 {
		opts = append(opts, ui.Option{Label: clonesLabel(clones), Value: uninstallClones})
	}
	opts = append(opts, ui.Option{
		Label: "Config directory  " + config.Path() + " and stored credentials",
		Value: uninstallConfig,
	})
	return ui.PickMany("Uninstall - what else should be removed?",
		"Images, containers, networks, the cjx binary and its remotes go either way.", opts)
}

// clonesLabel counts the clones and those that may hold work not fetched yet.
func clonesLabel(clones []clone) string {
	label := fmt.Sprintf("Clones            %d clone(s) that run --clone works in", len(clones))
	unfetched := 0
	for _, c := range clones {
		if c.unfetched() != "-" {
			unfetched++
		}
	}
	if unfetched > 0 {
		label += fmt.Sprintf(", %d with work not fetched yet", unfetched)
	}
	return label
}

// removeWorkVolumes removes the volume of every clone. Like the rest of
// uninstall it warns and goes on.
func removeWorkVolumes(ctx context.Context, e *engine.Engine, clones []clone) {
	for _, c := range clones {
		if err := engine.RemoveWorkVolume(ctx, e, c.Volume); err != nil {
			ui.Warnf("warning: %v\n", err)
		}
	}
}

// removeRemotes removes the remote of every clone from its project, where the
// project is still there and the agent known.
func removeRemotes(ctx context.Context, clones []clone) {
	for _, c := range clones {
		if c.Missing || c.Agent == "" {
			continue
		}
		if err := removeRemote(ctx, c.Project, remoteName(c.Agent)); err != nil {
			ui.Warnf("warning: %v\n", err)
		}
	}
}
