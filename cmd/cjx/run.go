package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func runCmd() *cobra.Command {
	var opts runOpts
	// settings.toml sets what --vm and --clone default to, so help and the menu
	// show them. A file that does not load fails run, not every command.
	defaults, defaultsErr := config.LoadDefaults()
	cmd := &cobra.Command{
		Use:         "run [flags] [agent]",
		Short:       "Start the sandbox and run a coding agent",
		Annotations: map[string]string{menuEnds: ""},
		Args:        cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if defaultsErr != nil {
				return defaultsErr
			}
			if err := checkLimitFlags(cmd.Flags(), opts.limits, defaults.Limits); err != nil {
				return err
			}
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			e, err := openEngine(cmd)
			if err != nil {
				return err
			}
			return runAgent(cmd.Context(), e, arg, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.rw, "rw", false,
		"Mount the project directory read-write (default: read-only)")
	cmd.Flags().BoolVar(&opts.clone, "clone", defaults.Clone,
		"Work in a Git clone of the project instead of mounting it")
	cmd.Flags().StringVar(&opts.branch, "branch", "",
		"With --clone, work on a branch of this `name` in a worktree of its own")
	cmd.Flags().BoolVar(&opts.shell, "shell", false,
		"Start an interactive bash shell instead of the agent")
	cmd.Flags().BoolVar(&opts.noFirewall, "no-firewall", false,
		"Drop the allowlist and allow unrestricted network access")
	cmd.Flags().BoolVar(&opts.vm, "vm", defaults.VM,
		"Run the agent in a microVM with its own kernel (podman with crun-krun)")
	cmd.Flags().BoolVar(&opts.selectMenu, "select", false,
		"Re-prompt for agent and mode, ignoring the saved selection")
	cmd.Flags().StringArrayVar(&opts.addDirs, "add-dir", nil,
		"Mount an extra host `directory` into the sandbox at the same path (repeatable)")
	// The menu reads this mark too.
	_ = cmd.MarkFlagDirname("add-dir")

	const otherwise = " (default: the mode, the agent or settings.toml)"
	cmd.Flags().IntVar(&opts.limits.CPUs, "cpus", 0,
		"CPUs the agent may use, vCPUs of the VM with --vm"+otherwise)
	cmd.Flags().StringVar(&opts.limits.Memory, "memory", "",
		"Memory the agent may use, such as 8g, the RAM of the VM with --vm"+otherwise)
	cmd.Flags().IntVar(&opts.limits.PIDs, "pids-limit", 0,
		"Processes and threads the agent may start"+otherwise)
	cmd.Flags().StringVar(&opts.limits.ShmSize, "shm-size", "",
		"Size of /dev/shm, such as 1g (default: settings.toml)")
	cmd.Flags().StringVar(&opts.limits.TmpSize, "tmp-size", "",
		"Size of /tmp, which counts toward --memory, such as 2g (default: settings.toml)")
	return cmd
}

// checkLimitFlags refuses a limit flag whose value would remove the limit. The
// flags left out take their value from d, which is already valid.
func checkLimitFlags(fs *pflag.FlagSet, set, d config.Limits) error {
	if fs.Changed("cpus") {
		d.CPUs = set.CPUs
	}
	if fs.Changed("memory") {
		d.Memory = set.Memory
	}
	if fs.Changed("pids-limit") {
		d.PIDs = set.PIDs
	}
	if fs.Changed("shm-size") {
		d.ShmSize = set.ShmSize
	}
	if fs.Changed("tmp-size") {
		d.TmpSize = set.TmpSize
	}
	if err := d.Validate(); err != nil {
		return fmt.Errorf("limit flags: %w", err)
	}
	return nil
}

type runOpts struct {
	rw         bool
	clone      bool
	branch     string // the session's own branch in the clone, empty for the host's
	shell      bool
	noFirewall bool
	vm         bool
	selectMenu bool
	addDirs    []string      // extra host dirs, mounted at the same absolute path
	limits     config.Limits // the limits the flags set, zero where they set none
}

func runAgent(ctx context.Context, e *engine.Engine, arg string, opts runOpts) error {
	if opts.noFirewall {
		if err := confirmNoFirewall(); err != nil {
			return err
		}
	}
	return runSandbox(ctx, e, arg, opts)
}

func runSandbox(ctx context.Context, e *engine.Engine, arg string, opts runOpts) error {
	// A bad path fails before cjx builds or starts anything.
	addDirs, err := resolveAddDirs(opts.addDirs)
	if err != nil {
		return err
	}
	opts.addDirs = addDirs
	src, err := resolveCloneSource(ctx, opts)
	if err != nil {
		return err
	}

	if err := config.SeedAllowlist(); err != nil {
		return err
	}
	defaults, err := config.LoadDefaults()
	if err != nil {
		return err
	}
	agent, mode, err := selectAgentMode(ctx, arg, opts.selectMenu)
	if err != nil {
		return err
	}

	// Prompt before the image build, not after it.
	hosts, secrets, err := sessionAccess(agent, mode)
	if err != nil {
		return err
	}

	cwd, err := workingDir()
	if err != nil {
		return err
	}

	if err := ensureImages(ctx, e, agent); err != nil {
		return err
	}

	var clone workClone
	if opts.clone {
		if clone, err = prepareClone(ctx, e, agent, src, opts.branch); err != nil {
			return err
		}
		defer func() { _ = clone.lock.Close() }()
	}

	mcp, err := mcpConfigPath(agent)
	if err != nil {
		return err
	}

	// Other agents do not read Claude Code's hooks.
	var plugin enforcedPlugin
	if agent.Name == agentNameClaude && defaults.EnforcedPlugin != "" {
		if plugin, err = enforcePlugin(defaults.EnforcedPlugin, writableDirs(opts, cwd)); err != nil {
			return err
		}
		defer func() { _ = os.Remove(plugin.Policy) }()
	}

	// Squid runs under --no-firewall too. It lets every host through then, and
	// still adds the credentials.
	session, err := firewall.Start(ctx, e, agent, mode, firewall.Policy{
		Hosts: hosts, Open: opts.noFirewall, Secrets: secrets,
		LocalPorts: mode.LocalPorts,
	})
	if err != nil {
		return err
	}
	// Stop is ctx-independent so Ctrl-C still cleans up.
	defer session.Stop()

	if !opts.shell {
		fmt.Println("Starting agent...")
	}

	run := sandboxRun{
		runOpts: opts, Agent: agent, Mode: mode, Limits: config.Resolve(opts.limits, agent, mode, defaults.Limits),
		Workdir: cwd, MCPPath: mcp,
		Clone: clone, GitEnv: identityEnv(src),
		NetworkArgs: session.AgentNetworkArgs(),
		Plugin:      plugin,
	}
	if len(secrets) > 0 {
		run.CACert = firewall.CACertPath()
	}
	args := buildRunArgs(e, run)
	return e.RunInteractive(ctx, engine.ProxyEnv(session.ProxyURL()), args...)
}

// resolveCloneSource returns what the session clones, the zero source without
// --clone.
func resolveCloneSource(ctx context.Context, opts runOpts) (cloneSource, error) {
	if !opts.clone {
		if opts.branch != "" {
			return cloneSource{}, errors.New("--branch needs --clone")
		}
		return cloneSource{}, nil
	}
	// The clone is always writable, and the project is not mounted.
	if opts.rw {
		return cloneSource{}, errors.New("--rw needs --clone=false")
	}
	src, err := findCloneSource(ctx)
	if err != nil {
		return cloneSource{}, err
	}
	if opts.branch != "" {
		if err := validateBranchName(ctx, opts.branch); err != nil {
			return cloneSource{}, err
		}
	}
	return src, nil
}

// selectAgentMode returns the agent and mode to run and saves them as the
// selection. A mode that runs a local model gets the model as an argument.
func selectAgentMode(ctx context.Context, arg string, forceMenu bool) (config.Agent, config.Mode, error) {
	agents, err := config.LoadAgents()
	if err != nil {
		return config.Agent{}, config.Mode{}, err
	}
	agent, mode, err := resolveSelection(agents, arg, forceMenu)
	if err != nil {
		return config.Agent{}, config.Mode{}, err
	}
	config.SaveSelection(agent, mode)
	if mode.ModelFlag != "" {
		model, err := localModel(ctx, agent, mode, forceMenu)
		if err != nil {
			return config.Agent{}, config.Mode{}, err
		}
		mode.Args = append(slices.Clone(mode.Args), mode.ModelFlag, model)
	}
	return agent, mode, nil
}

// sessionAccess returns the hosts the session may reach and the secrets it sends
// them, from the agent, its mode and the netrc logins.
func sessionAccess(agent config.Agent, mode config.Mode) ([]string, []firewall.Secret, error) {
	secrets, err := modeSecrets(mode)
	if err != nil {
		return nil, nil, err
	}
	logins, err := netrcSecrets()
	if err != nil {
		return nil, nil, err
	}
	hosts := allowlistFor(agent, mode)
	for _, l := range logins {
		hosts = append(hosts, l.Hosts...)
	}
	return hosts, append(secrets, logins...), nil
}

// writableDirs returns the host directories a session can write to. --rw
// excludes --clone, so the project is always one of them.
func writableDirs(opts runOpts, project string) []string {
	if !opts.rw {
		return nil
	}
	return append([]string{project}, opts.addDirs...)
}

func confirmNoFirewall() error {
	ok, err := ui.ConfirmNote("Continue without the network sandbox?",
		"--no-firewall drops the allowlist and the private network.\n"+
			"The container then reaches any host on the internet.")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("aborted")
	}
	return nil
}

func ensureImages(ctx context.Context, e *engine.Engine, agent config.Agent) error {
	if err := image.EnsureBase(ctx, e); err != nil {
		return err
	}
	if err := image.EnsureFirewall(ctx, e); err != nil {
		return err
	}
	if err := image.EnsureTools(ctx, e); err != nil {
		return err
	}
	if agent.Mcp {
		if err := image.EnsureMCP(ctx, e); err != nil {
			return err
		}
	}
	if err := image.EnsureAgent(ctx, e, agent); err != nil {
		return err
	}
	rebuilt, err := image.EnsureUser(ctx, e, agent)
	if err != nil {
		return err
	}
	// A rebuild of any layer below the user image rebuilds it as well, and leaves
	// the superseded images dangling.
	if rebuilt {
		image.PruneDangling(ctx, e)
	}
	return nil
}

// mcpConfigPath returns the mcp.json to mount, or "" when the agent takes none
// or the file was never created.
func mcpConfigPath(agent config.Agent) (string, error) {
	if !agent.Mcp {
		return "", nil
	}
	p := config.Path("mcp-server", "mcp.json")
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return p, nil
}

func agentLabels(agents []config.Agent) []string {
	labels := make([]string, 0, len(agents))
	for _, a := range agents {
		labels = append(labels, fmt.Sprintf("%s: %s", a.Name, a.Display))
	}
	return labels
}

func selectAgent(agents []config.Agent, arg string) (config.Agent, error) {
	if arg != "" {
		for _, a := range agents {
			if a.Name == arg {
				return a, nil
			}
		}
		return config.Agent{}, fmt.Errorf("unknown agent %q", arg)
	}
	if len(agents) == 1 {
		return agents[0], nil
	}
	idx, err := ui.Pick("Select an agent", agentLabels(agents))
	if err != nil {
		return config.Agent{}, err
	}
	return agents[idx], nil
}

func selectMode(a config.Agent) (config.Mode, error) {
	if len(a.Modes) == 1 {
		return a.Modes[0], nil
	}
	labels := make([]string, 0, len(a.Modes))
	for _, m := range a.Modes {
		labels = append(labels, fmt.Sprintf("%s: %s", m.Name, m.Display))
	}
	idx, err := ui.Pick("Select a mode for "+a.Display, labels)
	if err != nil {
		return config.Mode{}, err
	}
	return a.Modes[idx], nil
}

func resolveSelection(
	agents []config.Agent, arg string, forceMenu bool,
) (config.Agent, config.Mode, error) {
	// A named agent still takes the saved mode if it is that agent's. The menu
	// names the agent on every run.
	if !forceMenu {
		if s, ok := config.LoadSelection(); ok {
			if a, m, ok := config.FindSelection(agents, s); ok && (arg == "" || arg == a.Name) {
				fmt.Printf("Using saved selection: %s / %s (run with --select to change)\n",
					a.Display, m.Display)
				return a, m, nil
			}
		}
	}
	agent, err := selectAgent(agents, arg)
	if err != nil {
		return config.Agent{}, config.Mode{}, err
	}
	mode, err := selectMode(agent)
	if err != nil {
		return config.Agent{}, config.Mode{}, err
	}
	return agent, mode, nil
}
