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
		Short: "List or remove the clones that run --clone works in",
	}
	cmd.AddCommand(cloneLsCmd(), cloneRmCmd())
	return cmd
}

func cloneRmCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "rm [name...]",
		Aliases: []string{"remove"},
		Short:   "Remove clones and their remotes, asking before work not fetched yet goes",
		RunE: func(cmd *cobra.Command, args []string) error {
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
			picked, err := pickClones(clones, args)
			if errors.Is(err, ui.ErrAborted) {
				fmt.Println("\nKept every clone.")
				return nil
			}
			if err != nil {
				return err
			}
			for _, c := range picked {
				if err := removeClone(cmd.Context(), e, c, force); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Remove clones with work not fetched yet without asking")
	return cmd
}

// pickClones returns the clones names lists, or the ones the user ticks when
// names is empty.
func pickClones(clones []clone, names []string) ([]clone, error) {
	if len(names) == 0 {
		options := make([]ui.Option, 0, len(clones))
		for _, c := range clones {
			label := fmt.Sprintf("%s  %s  unfetched: %s", c.Agent, filepath.Base(c.Project), c.unfetched())
			options = append(options, ui.Option{Label: label, Value: c.Volume})
		}
		var err error
		if names, err = ui.PickMany("Which clones should be removed?", "", options); err != nil {
			return nil, err
		}
	}
	picked := make([]clone, 0, len(names))
	for _, name := range names {
		i := slices.IndexFunc(clones, func(c clone) bool { return c.Volume == name })
		if i < 0 {
			return nil, fmt.Errorf("no clone is named %s, cjx clone ls lists them", name)
		}
		picked = append(picked, clones[i])
	}
	return picked, nil
}

// removeClone removes the volume of c, its remote in the project and its
// worktree locks. Work the project may not have goes only after a yes or with
// force. A running session keeps its clone, since removing the volume would
// end the session.
func removeClone(ctx context.Context, e *engine.Engine, c clone, force bool) error {
	if c.Running {
		return fmt.Errorf("a session works in %s, end it before removing the clone", c.Volume)
	}
	if !force && (c.Missing || c.Broken || len(c.Unfetched) > 0) {
		ok, err := ui.Confirm(fmt.Sprintf("Remove %s with work not fetched yet (%s)?", c.Volume, c.unfetched()))
		if err != nil && !errors.Is(err, ui.ErrAborted) {
			return err
		}
		if !ok {
			fmt.Printf("Kept %s\n", c.Volume)
			return nil
		}
	}
	if err := engine.RemoveWorkVolume(ctx, e, c.Volume); err != nil {
		return err
	}
	// The volume is gone by now, so a remote that cannot be removed only warns.
	if !c.Missing && c.Agent != "" {
		if err := removeRemote(ctx, c.Project, remoteName(c.Agent)); err != nil {
			ui.Warnf("warning: %v\n", err)
		}
	}
	if err := os.RemoveAll(lockDir(c.Volume)); err != nil {
		return err
	}
	fmt.Printf("Removed %s\n", c.Volume)
	return nil
}

// removeRemote removes the remote name from the repository at root, if it is
// there. git remote remove exits with status 2 for a remote that is not.
func removeRemote(ctx context.Context, root, name string) error {
	_, err := gitOutput(ctx, "-C", root, "remote", "remove", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("remove the remote %s from %s: %w", name, root, err)
	}
	return nil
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
		c, err := readClone(v, agents)
		if err != nil {
			return nil, err
		}
		if !c.Missing {
			if c.Unfetched, err = unfetchedBranches(ctx, e, v); err != nil {
				ui.Warnf("warning: %v\n", err)
				c.Broken = true
			}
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

// orphanClones returns the clones whose project directory no longer exists.
func orphanClones(ctx context.Context, e *engine.Engine, agents []config.Agent) ([]clone, error) {
	volumes, err := e.WorkVolumes(ctx)
	if err != nil {
		return nil, err
	}
	var orphans []clone
	for _, v := range volumes {
		c, err := readClone(v, agents)
		if err != nil {
			return nil, err
		}
		if c.Missing {
			orphans = append(orphans, c)
		}
	}
	return orphans, nil
}

// readClone returns what cjx knows of a clone without looking into its volume:
// the agent, the project, whether that is gone, and whether a session runs.
func readClone(v engine.WorkVolume, agents []config.Agent) (clone, error) {
	running, err := worktreeLocked(v.Name)
	if err != nil {
		return clone{}, err
	}
	_, err = os.Stat(v.Project)
	return clone{
		Volume: v.Name, Agent: agentOf(v.Name, agents), Project: v.Project,
		Missing: errors.Is(err, fs.ErrNotExist), Running: running,
	}, nil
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
