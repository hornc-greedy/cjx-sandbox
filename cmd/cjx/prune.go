package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
)

func pruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "prune",
		Short: "Remove dead sessions and images, offer to remove volumes no agent or project needs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := openEngine(cmd)
			if err != nil {
				return err
			}
			// A dead session's container may still mount a volume or clone below.
			pruned, kept := firewall.PruneDeadSessions(e)
			for _, s := range pruned {
				fmt.Printf("Removed dead session %s\n", s)
			}
			for _, s := range kept {
				fmt.Printf("Could not fully remove dead session %s\n", s)
			}
			if len(pruned)+len(kept) == 0 {
				fmt.Println("No dead sessions.")
			}
			agents, err := config.LoadAgents()
			if err != nil {
				return err
			}
			keep := map[string]bool{}
			for _, a := range agents {
				keep[image.AgentTag(a)] = true
				keep[image.UserTag(a)] = true
			}
			removed := 0
			for _, prefix := range []string{image.AgentPrefix, image.UserPrefix} {
				for _, img := range e.Names(engine.Image, prefix) {
					if keep[img] {
						continue
					}
					e.Remove(engine.Image, img)
					fmt.Printf("Removed orphan image %s\n", img)
					removed++
				}
			}
			if removed == 0 {
				fmt.Println("No orphan agent images.")
			}
			if err := pruneVolumes(e, agents); err != nil {
				return err
			}
			return pruneClones(cmd.Context(), e, agents)
		},
	}
}

// pruneClones offers to delete the clones of projects whose directory is gone.
// Nothing is preselected, since without the project nothing tells whether a
// clone holds work not fetched yet.
func pruneClones(ctx context.Context, e *engine.Engine, agents []config.Agent) error {
	orphans, err := orphanClones(ctx, e, agents)
	if err != nil {
		return err
	}
	if len(orphans) == 0 {
		fmt.Println("No clones of missing projects.")
		return nil
	}
	options := make([]ui.Option, 0, len(orphans))
	for _, c := range orphans {
		options = append(options, ui.Option{Label: c.Volume + "  " + c.Project, Value: c.Volume})
	}
	picked, err := ui.PickMany("Clones of missing projects - remove which?",
		"Their project directory is gone, so cjx cannot tell\n"+
			"whether they hold work you have not fetched.", options)
	if errors.Is(err, ui.ErrAborted) {
		fmt.Println("\nKept every clone.")
		return nil
	}
	if err != nil {
		return err
	}
	// The pick above was the question, so removeClone does not ask again.
	for _, c := range orphans {
		if slices.Contains(picked, c.Volume) {
			if err := removeClone(ctx, e, c, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// pruneVolumes offers to delete home volumes no agent or mode maps to. Nothing
// is preselected, since a home volume holds the agent login.
func pruneVolumes(e *engine.Engine, agents []config.Agent) error {
	known := config.KnownVolumes(agents)
	var orphans []ui.Option
	for _, v := range e.Names(engine.Volume, config.VolumePrefix) {
		if !known[v] {
			orphans = append(orphans, ui.Option{Label: v, Value: v})
		}
	}
	if len(orphans) == 0 {
		fmt.Println("No orphan home volumes.")
		return nil
	}
	picked, err := ui.PickMany("Orphan home volumes - remove which?",
		"No agent or mode maps to these.\n"+
			"They hold the agent login, settings and history.", orphans)
	if errors.Is(err, ui.ErrAborted) {
		fmt.Println("\nKept every volume.")
		return nil
	}
	if err != nil {
		return err
	}
	for _, v := range picked {
		e.Remove(engine.Volume, v)
		fmt.Printf("Removed orphan volume %s\n", v)
	}
	return nil
}
