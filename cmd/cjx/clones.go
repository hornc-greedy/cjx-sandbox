package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"
)

func cloneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clone",
		Short: "List the clones that run --clone works in",
	}
	cmd.AddCommand(cloneLsCmd())
	return cmd
}

func cloneLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "ls",
		Aliases:     []string{"list"},
		Short:       "List every clone with its project and the branches not fetched yet",
		Annotations: map[string]string{menuShows: ""},
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := openEngine(cmd)
			if err != nil {
				return err
			}
			agents, err := config.LoadAgents()
			if err != nil {
				return err
			}
			clones, err := listClones(cmd.Context(), e, agents)
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tAGENT\tPROJECT\tSTATUS\tUNFETCHED")
			for _, c := range clones {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Volume, c.Agent, c.Project, c.status(), c.unfetched())
			}
			return w.Flush()
		},
	}
}

// A clone is a work volume as cjx clone shows it.
type clone struct {
	Volume    string
	Agent     string
	Project   string
	Missing   bool     // the project directory is gone
	Broken    bool     // the clone or its project could not be read
	Running   bool     // a session holds one of its worktrees
	Unfetched []string // branches whose tip the project does not have
}

// status names the state that decides what can happen to the clone. A
// running session wins, since it keeps the clone whatever else holds. A clone
// whose project is gone is prunable, the word git worktree list uses for a
// worktree whose directory is gone.
func (c clone) status() string {
	switch {
	case c.Running:
		return "running"
	case c.Missing:
		return "prunable"
	case c.Broken:
		return "broken"
	}
	return "-"
}

// unfetched names the branches to fetch. Without a readable project and clone
// nothing tells what the project has.
func (c clone) unfetched() string {
	switch {
	case c.Missing || c.Broken:
		return "unknown"
	case len(c.Unfetched) == 0:
		return "-"
	}
	return strings.Join(c.Unfetched, ", ")
}

// listClones reads every work volume, its agent, whether a session runs on
// it, and the branches its project has not fetched. A clone it cannot read is
// marked broken with a warning, so the others still show.
func listClones(ctx context.Context, e *engine.Engine, agents []config.Agent) ([]clone, error) {
	volumes, err := e.WorkVolumes(ctx)
	if err != nil {
		return nil, err
	}
	clones := make([]clone, 0, len(volumes))
	for _, v := range volumes {
		c := clone{Volume: v.Name, Agent: agentOf(v.Name, agents), Project: v.Project}
		if c.Running, err = worktreeLocked(v.Name); err != nil {
			return nil, err
		}
		if _, err := os.Stat(v.Project); errors.Is(err, fs.ErrNotExist) {
			c.Missing = true
		} else if c.Unfetched, err = unfetchedBranches(ctx, e, v); err != nil {
			ui.Warnf("warning: %v\n", err)
			c.Broken = true
		}
		clones = append(clones, c)
	}
	return clones, nil
}

// unfetchedBranches returns the branches of the clone on v whose tip its
// project does not have. It fails when the volume holds no repository or the
// project is none.
func unfetchedBranches(ctx context.Context, e *engine.Engine, v engine.WorkVolume) ([]string, error) {
	branches, err := engine.Branches(ctx, e, v.Name, image.Base)
	if err != nil {
		return nil, err
	}
	return missingTips(ctx, v.Project, branches)
}

// agentOf returns the agent whose clone volume is named, the one with the
// longest name when one agent's name starts another's.
func agentOf(volume string, agents []config.Agent) string {
	agent := ""
	for _, a := range agents {
		if strings.HasPrefix(volume, "cjx-work-"+a.Name+"-") && len(a.Name) > len(agent) {
			agent = a.Name
		}
	}
	return agent
}

// worktreeLocked reports whether a session holds a worktree of the clone on
// volume.
func worktreeLocked(volume string) (bool, error) {
	held := false
	err := filepath.WalkDir(lockDir(volume), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return fs.SkipAll
		}
		if err != nil || d.IsDir() {
			return err
		}
		lock := flock.New(path)
		locked, err := lock.TryLock()
		if err != nil {
			return fmt.Errorf("check the lock %s: %w", path, err)
		}
		if !locked {
			held = true
			return fs.SkipAll
		}
		return lock.Unlock()
	})
	return held, err
}

// missingTips returns the sorted names of the branches whose tip the
// repository at project does not have. git cat-file --batch-check answers
// "<object> missing" for each of those.
func missingTips(ctx context.Context, project string, branches map[string]string) ([]string, error) {
	var in strings.Builder
	for _, tip := range branches {
		in.WriteString(tip + "\n")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", project, "cat-file", "--batch-check")
	cmd.Stdin = strings.NewReader(in.String())
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("look up the branches in %s: %w", project, err)
	}
	gone := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		if tip, ok := strings.CutSuffix(strings.TrimRight(line, "\n"), " missing"); ok {
			gone[tip] = true
		}
	}
	var names []string
	for name, tip := range branches {
		if gone[tip] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}
