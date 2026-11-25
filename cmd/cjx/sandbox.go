package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
	"github.com/hornc-greedy/cjx-sandbox/internal/image"
)

// agentNameClaude is the only agent that takes --add-dir.
const agentNameClaude = "claude"

const usrDir = "/usr"

// An --add-dir target may not equal one of these or be a parent of one.
// A child path is allowed.
//
//nolint:gochecknoglobals // immutable lookup table
var reservedMountTargets = []string{
	usrDir, "/bin", "/sbin", "/lib", "/lib64", "/etc", "/var",
	"/proc", "/sys", "/dev", "/run", "/boot", "/root", "/opt",
	"/home/agent", engine.WorkMount, "/tmp",
}

// validateAddDirTarget rejects an absolute path that would collide with a
// container mount point. abs must be cleaned and absolute.
func validateAddDirTarget(abs string) error {
	if abs == "/" {
		return errors.New("refusing to mount the filesystem root")
	}
	for _, r := range reservedMountTargets {
		if abs == r || strings.HasPrefix(r, abs+"/") {
			return fmt.Errorf("would shadow the container path %q", r)
		}
	}
	return nil
}

func resolveAddDirs(dirs []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, fmt.Errorf("--add-dir %q: %w", d, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("--add-dir %q: %w", d, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("--add-dir %q: not a directory", d)
		}
		if err := validateAddDirTarget(abs); err != nil {
			return nil, fmt.Errorf("--add-dir %q: %w", d, err)
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	return out, nil
}

// allowlistFor returns the hosts of the agent, its mode and its credentials.
func allowlistFor(a config.Agent, m config.Mode) []string {
	hosts := slices.Clone(a.AllowHosts)
	hosts = append(hosts, m.AllowHosts...)
	for _, c := range m.Credentials {
		hosts = append(hosts, c.Hosts...)
	}
	return hosts
}

// hostEnv returns the host variables that match the agent's env_prefixes,
// except those a credential sets.
func hostEnv(a config.Agent, m config.Mode) []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(m.Credentials, func(c config.Credential) bool {
			return c.Env == name
		}) {
			continue
		}
		if slices.ContainsFunc(a.EnvPrefixes, func(p string) bool {
			return strings.HasPrefix(kv, p)
		}) {
			out = append(out, kv)
		}
	}
	return out
}

// terminalEnv returns the variables that name the host terminal, so an agent
// picks colors and links as it would outside the sandbox.
func terminalEnv() []string {
	var out []string
	for _, name := range []string{
		"TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERMINAL_EMULATOR", "COLORTERM",
		"KITTY_WINDOW_ID", "GHOSTTY_RESOURCES_DIR", "WEZTERM_PANE", "ITERM_SESSION_ID",
		"WT_SESSION", "WARP_SESSION_ID", "WARP_TERMINAL_SESSION_UUID",
	} {
		if v, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+v)
		}
	}
	return out
}

// modeEnv returns the variables m sets, with a placeholder for every credential.
// A host variable that host_env names replaces the value in env.
func modeEnv(m config.Mode) []string {
	env := map[string]string{}
	maps.Copy(env, m.Env)
	for _, name := range m.HostEnv {
		if v, ok := os.LookupEnv(name); ok {
			env[name] = v
		}
	}
	out := make([]string, 0, len(env)+len(m.Credentials))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		out = append(out, name+"="+env[name])
	}
	for _, c := range m.Credentials {
		out = append(out, c.Env+"="+config.CredentialPlaceholder)
	}
	return out
}

// A sandboxRun is one agent invocation. Named fields keep its strings from
// being swapped at the call site.
type sandboxRun struct {
	runOpts
	Agent       config.Agent
	Mode        config.Mode
	Limits      config.Limits
	Workdir     string         // host directory of the project
	Clone       workClone      // the clone to work in instead, zero without --clone
	GitEnv      []string       // the host's Git identity for commits in the clone
	MCPPath     string         // host mcp.json, empty when the agent has none
	NetworkArgs []string       // run flags that reach the session's Squid
	CACert      string         // host CA certificate to trust, empty without credentials
	Plugin      enforcedPlugin // zero when the session enforces none
}

// caInSandbox holds the firewall CA certificate. caBundleInSandbox holds it
// with the system CAs. The entrypoint writes the bundle at start.
const (
	caInSandbox       = "/tmp/cjx-ca.pem"
	caBundleInSandbox = "/tmp/cjx-ca-bundle.pem"
)

func buildRunArgs(e *engine.Engine, r sandboxRun) []string {
	mountMode := "ro"
	if r.rw {
		mountMode = "rw"
	}
	a, m, limits := r.Agent, r.Mode, r.Limits
	args := []string{
		"run", "--rm", "-it",
		"--name", firewall.AgentContainerName(a, m, os.Getpid()),
		"--cpus=" + strconv.Itoa(limits.CPUs),
		"--memory=" + limits.Memory,
		// Podman's default swap would double the memory the agent can take.
		"--memory-swap=" + limits.Memory,
		"--pids-limit=" + strconv.Itoa(limits.PIDs),
		"--shm-size=" + limits.ShmSize,
		"--hostname=cjx",
		"--tmpfs", "/tmp:size=" + limits.TmpSize,
		"-v", config.VolumeName(a, m) + ":/home/agent",
		"-e", "CJX_AGENT=" + a.Name,
	}
	if r.Clone.Volume != "" {
		args = append(args, "-v", r.Clone.Volume+":"+r.Clone.Checkout.Project, "-w", r.Clone.Checkout.Dir())
	} else {
		project := projectInSandbox(r.Workdir)
		args = append(args, "-v", e.BindMount(r.Workdir, project, mountMode), "-w", project)
	}
	args = append(args, e.IdentityArgs()...)
	args = append(args, e.SecurityArgs()...)
	if r.vm {
		// pasta forwards the local model ports to the container's loopback,
		// which only libkrun's socket relay shares with the guest.
		args = append(args, e.VMArgs(limits.CPUs, len(m.LocalPorts) == 0)...)
	}
	// cjx sets or blanks the proxy variables itself.
	args = append(args, e.NoProxyInjectArgs()...)
	if r.MCPPath != "" {
		args = append(args, "-v", e.BindMount(r.MCPPath, "/tmp/cjx-mcp.json", "ro"))
	}
	if r.Plugin.Dir != "" {
		// Every session that enforces the plugin mounts the same directory.
		args = append(args,
			"-v", e.SharedBindMount(r.Plugin.Dir, pluginInSandbox, "ro"),
			"-v", e.BindMount(r.Plugin.Policy, pluginPolicyInSandbox, "ro"),
			"-e", "CLAUDE_CODE_PLUGIN_DIRS="+pluginInSandbox)
	}
	// More than one session may mount an --add-dir path.
	for _, d := range r.addDirs {
		args = append(args, "-v", e.SharedBindMount(d, d, mountMode))
	}
	args = append(args, r.NetworkArgs...)
	args = append(args, e.ProxyArgs()...)
	for _, kv := range slices.Concat(terminalEnv(), hostEnv(a, m), r.GitEnv, modeEnv(m)) {
		args = append(args, "-e", kv)
	}
	if r.CACert != "" {
		// Every session of a credential mode mounts the same file.
		args = append(args, "-v", e.SharedBindMount(r.CACert, caInSandbox, "ro"),
			"-e", "NODE_EXTRA_CA_CERTS="+caInSandbox)
		// curl, git, Python and Go read one bundle instead of adding to theirs.
		for _, name := range []string{
			"SSL_CERT_FILE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "REQUESTS_CA_BUNDLE",
		} {
			args = append(args, "-e", name+"="+caBundleInSandbox)
		}
	}
	args = append(args, image.UserTag(a))
	if r.shell {
		args = append(args, "/bin/bash")
	} else {
		args = append(args, a.Binary)
		args = append(args, m.Args...)
		// Other agents only get the mount.
		if a.Name == agentNameClaude {
			for _, d := range r.addDirs {
				args = append(args, "--add-dir", d)
			}
		}
	}
	return args
}
