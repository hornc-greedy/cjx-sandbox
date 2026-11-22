package main

import (
	"errors"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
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

// A menu is the command chooser of a bare cjx. Its engine holds for the whole
// session.
type menu struct {
	// engine is empty when no runtime is installed.
	engine string
}

// newMenu starts on CJX_ENGINE, else the saved engine, else the first installed
// one. With no runtime installed it passes no --engine, so Detect reports the
// error.
func newMenu() *menu {
	found := engine.Installed()
	if len(found) == 0 {
		return &menu{}
	}
	name := os.Getenv("CJX_ENGINE")
	if !slices.Contains(found, name) {
		name = config.SavedEngine()
	}
	if !slices.Contains(found, name) {
		name = found[0]
	}
	return &menu{engine: name}
}

// argv returns the command line the menu stands for.
func (m *menu) argv(name, agent string, picked []string, values map[string][]string) []string {
	args := commandArgs(name, picked, values)
	if agent != "" {
		args = append(args, agent)
	}
	if m.engine == "" {
		return args
	}
	return append([]string{"--engine", m.engine}, args...)
}

// chooseEngine offers the installed runtimes and saves the choice.
func (m *menu) chooseEngine() error {
	found := engine.Installed()
	i, err := ui.Pick("Engine", found)
	if err != nil {
		return err
	}
	m.engine = found[i]
	config.SaveEngine(m.engine)
	return nil
}

func (m *menu) choose(root *cobra.Command) ([]string, *cobra.Command, error) {
	cmds := offered(root)
	for {
		labels := make([]string, 0, len(cmds)+2)
		for _, c := range cmds {
			labels = append(labels, pad(c.Name(), nameWidth(cmds))+c.Short)
		}
		if m.engine != "" {
			labels = append(labels, pad("engine", nameWidth(cmds))+m.engine)
		}
		labels = append(labels, "Quit")

		i, err := ui.Pick("cjx", labels)
		if err != nil {
			return nil, nil, err
		}
		if i == len(labels)-1 {
			return nil, nil, ui.ErrAborted
		}
		if i == len(cmds) {
			if err := m.chooseEngine(); err != nil && !errors.Is(err, ui.ErrAborted) {
				return nil, nil, err
			}
			continue
		}
		cmd := cmds[i]
		agent, err := agentFor(cmd)
		// Leaving a question returns to the command list.
		if errors.Is(err, ui.ErrAborted) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		picked, values, err := askFlags(cmd, m.engine)
		if errors.Is(err, ui.ErrAborted) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		return m.argv(cmd.Name(), agent, picked, values), cmd, nil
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

// askFlags offers the command's switches as a checklist and asks for each
// required flag. It leaves out optional flags that take a value, since a menu
// has no list of answers for them.
func askFlags(cmd *cobra.Command, current string) (
	picked []string, values map[string][]string, err error,
) {
	var flags, required []*pflag.Flag
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		switch {
		case f.Name == "help":
		case takesDirectory(f), f.Value.Type() == "bool":
			flags = append(flags, f)
		case isRequired(f):
			required = append(required, f)
		}
	})

	values = map[string][]string{}
	for _, f := range required {
		v, err := askRequired(f, current)
		if err != nil {
			return nil, nil, err
		}
		values[f.Name] = []string{v}
	}
	if len(flags) == 0 {
		return nil, values, nil
	}
	return chooseFlags(cmd.Name(), flags, values)
}

// chooseFlags shows the flags as a checklist. Space toggles a switch or opens
// the paths of a directory flag. Enter runs the command.
func chooseFlags(name string, flags []*pflag.Flag, values map[string][]string) (
	[]string, map[string][]string, error,
) {
	on := map[string]bool{}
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

func switchedOn(flags []*pflag.Flag, on map[string]bool) []string {
	var out []string
	for _, f := range flags {
		if on[f.Name] {
			out = append(out, f.Name)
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

// flagChoices names the annotation a command sets when its flag takes one of a
// fixed set of values.
const flagChoices = "cjx_choices"

// askRequired asks for the value of a required flag, from a list if it has
// fixed choices.
func askRequired(f *pflag.Flag, current string) (string, error) {
	_, usage := pflag.UnquoteUsage(f)
	choices := f.Annotations[flagChoices]
	if len(choices) == 0 {
		return ui.Ask(usage, f.DefValue, ui.NonEmpty("a value for --"+f.Name))
	}
	choices = otherFirst(choices, current)
	i, err := ui.Pick(usage, choices)
	if err != nil {
		return "", err
	}
	return choices[i], nil
}

// otherFirst moves current to the end. Copying into the engine already in use
// is the rarer choice.
func otherFirst(choices []string, current string) []string {
	out := make([]string, 0, len(choices))
	for _, c := range choices {
		if c != current {
			out = append(out, c)
		}
	}
	for _, c := range choices {
		if c == current {
			out = append(out, c)
		}
	}
	return out
}

// takesDirectory reports whether the flag was marked with MarkFlagDirname.
func takesDirectory(f *pflag.Flag) bool {
	_, ok := f.Annotations[cobra.BashCompSubdirsInDir]
	return ok
}

// pad pads s with spaces to width. huh prints a tab verbatim.
func pad(s string, width int) string {
	for len(s) < width {
		s += " "
	}
	return s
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

// isRequired reports whether the flag was marked with MarkFlagRequired.
func isRequired(f *pflag.Flag) bool {
	return len(f.Annotations[cobra.BashCompOneRequiredFlag]) > 0 &&
		f.Annotations[cobra.BashCompOneRequiredFlag][0] == "true"
}

// commandArgs returns the command line for the chosen switches and values.
func commandArgs(name string, picked []string, values map[string][]string) []string {
	args := []string{name}
	for _, p := range picked {
		args = append(args, "--"+p)
	}
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		for _, v := range values[k] {
			args = append(args, "--"+k, v)
		}
	}
	return args
}
