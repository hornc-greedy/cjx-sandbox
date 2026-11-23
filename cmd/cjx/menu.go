package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// runCmdName is the one command the menu asks an agent for.
const runCmdName = "run"

// menuEnds marks a command after which the menu does not come back.
const menuEnds = "cjx.menu-ends"

// menuShows marks a command whose output the menu shows on a screen of its own.
const menuShows = "cjx.menu-shows"

// argv returns the command line the menu stands for. path names the command
// below the root, as in clone ls.
func argv(path []string, agent string, picked []string, values map[string][]string) []string {
	args := commandArgs(path, picked, values)
	if agent != "" {
		args = append(args, agent)
	}
	return args
}

// commandPath returns the names that lead from the root to cmd.
func commandPath(cmd *cobra.Command) []string {
	return strings.Fields(cmd.CommandPath())[1:]
}

// choose asks for a command and its flags and returns the command line. A
// command with commands of its own opens their list, and Back leaves it.
func choose(root *cobra.Command) ([]string, *cobra.Command, error) {
	parent := root
	for {
		cmds := offered(parent)
		labels := make([]string, 0, len(cmds)+1)
		for _, c := range cmds {
			labels = append(labels, pad(c.Name(), nameWidth(cmds))+c.Short)
		}
		leave := "Quit"
		if parent != root {
			leave = "Back"
		}
		labels = append(labels, leave)

		i, err := ui.Pick(parent.CommandPath(), labels)
		if err != nil {
			return nil, nil, err
		}
		if i == len(labels)-1 {
			if parent != root {
				parent = root
				continue
			}
			return nil, nil, ui.ErrAborted
		}
		cmd := cmds[i]
		if cmd.HasAvailableSubCommands() {
			parent = cmd
			continue
		}
		agent, err := agentFor(cmd)
		// Leaving a question returns to the command list.
		if errors.Is(err, ui.ErrAborted) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		picked, values, err := askFlags(cmd)
		if errors.Is(err, ui.ErrAborted) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		return argv(commandPath(cmd), agent, picked, values), cmd, nil
	}
}

// agentFor asks which agent a run starts. Other commands take no agent.
func agentFor(cmd *cobra.Command) (string, error) {
	if cmd.Name() != runCmdName {
		return "", nil
	}
	agents, err := config.LoadAgents()
	if err != nil {
		return "", err
	}
	if len(agents) == 1 {
		return agents[0].Name, nil
	}
	i, err := ui.Pick("Select an agent", agentLabels(agents))
	if err != nil {
		return "", err
	}
	return agents[i].Name, nil
}

// offered returns the commands of the menu in registration order.
func offered(root *cobra.Command) []*cobra.Command {
	var cmds []*cobra.Command
	for _, c := range root.Commands() {
		if c.IsAvailableCommand() && c.Name() != "help" {
			cmds = append(cmds, c)
		}
	}
	return cmds
}

// askFlags offers the command's switches as a checklist. It leaves out flags
// that take a value, since a menu has no list of answers for them.
func askFlags(cmd *cobra.Command) (picked []string, values map[string][]string, err error) {
	var flags []*pflag.Flag
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Name != "help" && (takesDirectory(f) || f.Value.Type() == "bool") {
			flags = append(flags, f)
		}
	})

	values = map[string][]string{}
	if len(flags) == 0 {
		return nil, values, nil
	}
	return chooseFlags(cmd.Name(), flags, values)
}

// chooseFlags shows the flags as a checklist, with the switches that default
// to on ticked. Space toggles a switch or opens the paths of a directory flag.
// Enter runs the command.
func chooseFlags(name string, flags []*pflag.Flag, values map[string][]string) (
	[]string, map[string][]string, error,
) {
	on := map[string]bool{}
	for _, f := range flags {
		on[f.Name] = f.DefValue == "true"
	}
	at := 0
	body := "space answers the line under the cursor · enter runs " + name
	for {
		i, act, err := ui.PickAtOrEnd(name+" options", body, optionLines(flags, on, values), at)
		if err != nil {
			return nil, nil, err
		}
		if !act {
			return switchedOn(flags, on), values, nil
		}
		at = i
		f := flags[i]
		if takesDirectory(f) {
			if err := askDir(f, values); err != nil {
				return nil, nil, err
			}
			continue
		}
		on[f.Name] = !on[f.Name]
	}
}

// optionLines returns one line per flag. A directory flag with paths shows them
// instead of its usage.
func optionLines(flags []*pflag.Flag, on map[string]bool, values map[string][]string) []string {
	width := 0
	for _, f := range flags {
		if len(f.Name)+4 > width {
			width = len(f.Name) + 4
		}
	}
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		_, tail := pflag.UnquoteUsage(f)
		mark := " "
		if takesDirectory(f) {
			if len(values[f.Name]) > 0 {
				mark, tail = "x", strings.Join(values[f.Name], ", ")
			}
		} else if on[f.Name] {
			mark = "x"
		}
		out = append(out, "["+mark+"] "+pad("--"+f.Name, width)+tail)
	}
	return out
}

// switchedOn returns the switches that differ from their default, as flag
// names. A switch that defaults to on and was turned off becomes name=false.
func switchedOn(flags []*pflag.Flag, on map[string]bool) []string {
	var out []string
	for _, f := range flags {
		byDefault := f.DefValue == "true"
		switch {
		case on[f.Name] && !byDefault:
			out = append(out, f.Name)
		case !on[f.Name] && byDefault:
			out = append(out, f.Name+"=false")
		}
	}
	return out
}

// askDir lets the user browse for a directory, type one, or remove one from f.
func askDir(f *pflag.Flag, values map[string][]string) error {
	_, usage := pflag.UnquoteUsage(f)
	i, err := ui.Pick("--"+f.Name+"  "+usage, dirActions(f, values))
	if err != nil {
		return ui.IgnoreUserAbort(err)
	}
	var dir string
	switch {
	case i == 0:
		dir, err = ui.PickDir(usage, "/")
	case i == 1:
		dir, err = ui.AskDir(usage)
	case i-2 < len(values[f.Name]):
		values[f.Name] = slices.Delete(values[f.Name], i-2, i-1)
		return nil
	default:
		return nil
	}
	if err != nil && !errors.Is(err, ui.ErrAborted) {
		return err
	}
	if dir != "" {
		values[f.Name] = append(values[f.Name], dir)
	}
	return nil
}

func dirActions(f *pflag.Flag, values map[string][]string) []string {
	out := make([]string, 0, 3+len(values[f.Name]))
	out = append(out, "browse the tree", "type the path")
	for _, p := range values[f.Name] {
		out = append(out, p+"   (Enter removes)")
	}
	return append(out, "back")
}

// takesDirectory reports whether the flag was marked with MarkFlagDirname.
func takesDirectory(f *pflag.Flag) bool {
	_, ok := f.Annotations[cobra.BashCompSubdirsInDir]
	return ok
}

// pad pads s with spaces to width. huh prints a tab verbatim.
func pad(s string, width int) string {
	return fmt.Sprintf("%-*s", width, s)
}

func nameWidth(cmds []*cobra.Command) int {
	w := 0
	for _, c := range cmds {
		if len(c.Name())+2 > w {
			w = len(c.Name()) + 2
		}
	}
	return w
}

// commandArgs returns the command line for the chosen switches and values.
func commandArgs(path, picked []string, values map[string][]string) []string {
	args := slices.Clone(path)
	for _, p := range picked {
		args = append(args, "--"+p)
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		for _, v := range values[k] {
			args = append(args, "--"+k, v)
		}
	}
	return args
}
