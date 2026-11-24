package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/container"

	"github.com/BurntSushi/toml"
)

// VolumePrefix is the shared prefix of every per-mode home volume.
const VolumePrefix = "cjx-home"

// Agent maps to one [[agent]] block in the built-in list or agents.local.toml.
type Agent struct {
	Name        string   `toml:"name"`
	Display     string   `toml:"display"`
	Binary      string   `toml:"binary"`
	Install     string   `toml:"install"`
	Packages    []string `toml:"packages"`
	Mcp         bool     `toml:"mcp"`
	EnvPrefixes []string `toml:"env_prefixes"`
	AllowHosts  []string `toml:"allow_hosts"`
	Volume      string   `toml:"volume"`
	CPUs        int      `toml:"cpus"`
	Memory      string   `toml:"memory"`
	PIDs        int      `toml:"pids"`
	Modes       []Mode   `toml:"mode"`
}

// Mode maps to one [[agent.mode]] block.
type Mode struct {
	Name        string            `toml:"name"`
	Display     string            `toml:"display"`
	AllowHosts  []string          `toml:"allow_hosts"`
	Volume      string            `toml:"volume"`
	CPUs        int               `toml:"cpus"`
	Memory      string            `toml:"memory"`
	PIDs        int               `toml:"pids"`
	Credentials []Credential      `toml:"credential"`
	LocalPorts  []int             `toml:"local_ports"` // model servers on the user's loopback
	Env         map[string]string `toml:"env"`         // variables the agent gets in this mode
	Args        []string          `toml:"args"`        // arguments after the agent's binary
	ModelFlag   string            `toml:"model_flag"`  // flag that hands over the chosen local model
	HostEnv     []string          `toml:"host_env"`    // variables the host's value replaces in env
}

// A Credential maps to one [[agent.mode.credential]] block. It is a secret the
// agent only sees as a placeholder, which the firewall swaps for the stored value
// on its way to Hosts.
type Credential struct {
	Name   string   `toml:"name"`   // key in the credential store
	Env    string   `toml:"env"`    // variable that holds the placeholder
	Hosts  []string `toml:"hosts"`  // where the firewall sends the secret
	Header string   `toml:"header"` // request header that holds it
	Format string   `toml:"format"` // header value, %s stands for the secret
}

// CredentialPlaceholder is what the agent holds in place of every secret.
const CredentialPlaceholder = "proxy-managed"

// Limits are the resources of one run.
type Limits struct {
	CPUs    int    `toml:"cpus"`
	Memory  string `toml:"memory"`
	PIDs    int    `toml:"pids"`
	ShmSize string `toml:"shm_size"`
	TmpSize string `toml:"tmp_size"`
}

// Resolve folds the run's own limits over mode over agent over the defaults.
// A zero value in run leaves the limit to the others.
func Resolve(run Limits, a Agent, m Mode, d Limits) Limits {
	return Limits{
		CPUs:    cmp.Or(run.CPUs, m.CPUs, a.CPUs, d.CPUs),
		Memory:  cmp.Or(run.Memory, m.Memory, a.Memory, d.Memory),
		PIDs:    cmp.Or(run.PIDs, m.PIDs, a.PIDs, d.PIDs),
		ShmSize: cmp.Or(run.ShmSize, d.ShmSize),
		TmpSize: cmp.Or(run.TmpSize, d.TmpSize),
	}
}

// VolumeName returns the per-mode home volume.
func VolumeName(a Agent, m Mode) string {
	return VolumePrefix + "-" + cmp.Or(m.Volume, a.Volume)
}

// KnownVolumes is the set of home volumes the current config maps to. Anything
// else under the volume prefix belongs to an agent or mode that is gone.
func KnownVolumes(agents []Agent) map[string]bool {
	known := make(map[string]bool, len(agents))
	for _, a := range agents {
		for _, m := range a.Modes {
			known[VolumeName(a, m)] = true
		}
	}
	return known
}

// nameRE matches the container and volume names Podman accepts.
var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// envRE matches a POSIX environment variable name.
var envRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// headerRE matches an HTTP field name (RFC 9110 token).
var headerRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// hostRE matches a host name, optionally as a *. wildcard for its subdomains.
var hostRE = regexp.MustCompile(
	`^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

func validateMode(m Mode) error {
	if err := validateCredentials(m.Credentials); err != nil {
		return err
	}
	if err := validateLocalPorts(m.LocalPorts); err != nil {
		return err
	}
	// The models to choose from come from the first local port.
	if m.ModelFlag != "" && (len(m.LocalPorts) == 0 || !strings.HasPrefix(m.ModelFlag, "-")) {
		return errors.New("model_flag needs local_ports and a leading -")
	}
	for name := range m.Env {
		if !envRE.MatchString(name) {
			return fmt.Errorf("invalid env %q", name)
		}
	}
	for _, name := range m.HostEnv {
		if !envRE.MatchString(name) {
			return fmt.Errorf("invalid host_env %q", name)
		}
	}
	return nil
}

func validateCredentials(credentials []Credential) error {
	seen := map[string]bool{}
	for _, c := range credentials {
		where := fmt.Sprintf("credential %q", c.Name)
		switch {
		case !nameRE.MatchString(c.Name):
			return fmt.Errorf("%s: invalid name (must match %s)", where, nameRE)
		case seen[c.Name]:
			return fmt.Errorf("%s: defined twice", where)
		case !envRE.MatchString(c.Env):
			return fmt.Errorf("%s: invalid env %q", where, c.Env)
		case !headerRE.MatchString(c.Header):
			return fmt.Errorf("%s: invalid header %q", where, c.Header)
		case strings.Count(c.Format, "%s") != 1 || strings.Count(c.Format, "%") != 1:
			return fmt.Errorf("%s: format %q must hold exactly one %%s", where, c.Format)
		case strings.ContainsAny(c.Format, "\"\\\r\n"):
			return fmt.Errorf("%s: format %q holds a quote, backslash or line break", where, c.Format)
		case len(c.Hosts) == 0:
			return fmt.Errorf("%s: no hosts", where)
		}
		for _, h := range c.Hosts {
			// A wildcard can cover subdomains someone else runs, and they would
			// receive the secret.
			if strings.HasPrefix(h, "*.") {
				return fmt.Errorf("%s: host %q must be named exactly, without *.", where, h)
			}
			if !hostRE.MatchString(h) {
				return fmt.Errorf("%s: invalid host %q", where, h)
			}
		}
		seen[c.Name] = true
	}
	return nil
}

// validateAgents rejects names an engine would refuse, an agent or mode defined
// twice, and a home volume two modes would share.
func validateAgents(agents []Agent) error {
	if len(agents) == 0 {
		return errors.New("no agents defined")
	}
	names := map[string]bool{}
	for _, a := range agents {
		if err := validateAgent(a); err != nil {
			return err
		}
		if names[a.Name] {
			return fmt.Errorf("agent %q is defined twice", a.Name)
		}
		names[a.Name] = true
	}
	return validateVolumes(agents)
}

func validateAgent(a Agent) error {
	if err := validateName("agent name", a.Name); err != nil {
		return err
	}
	if a.Volume != "" {
		if err := validateName("agent volume", a.Volume); err != nil {
			return err
		}
	}
	if len(a.Modes) == 0 {
		return fmt.Errorf("agent %q: no modes defined", a.Name)
	}
	seen := map[string]bool{}
	for _, m := range a.Modes {
		if err := validateName("mode name", m.Name); err != nil {
			return err
		}
		if m.Volume != "" {
			if err := validateName("mode volume", m.Volume); err != nil {
				return err
			}
		}
		if a.Volume == "" && m.Volume == "" {
			return fmt.Errorf(
				"agent %q mode %q: volume must be set on agent or mode", a.Name, m.Name)
		}
		if seen[m.Name] {
			return fmt.Errorf("agent %q: mode %q is defined twice", a.Name, m.Name)
		}
		if err := validateMode(m); err != nil {
			return fmt.Errorf("agent %q mode %q: %w", a.Name, m.Name, err)
		}
		seen[m.Name] = true
	}
	return nil
}

func validateName(kind, value string) error {
	if !nameRE.MatchString(value) {
		return fmt.Errorf("invalid %s %q (must match %s)", kind, value, nameRE)
	}
	return nil
}

// validateVolumes rejects a home volume two modes would share. Modes may share
// their agent's volume, but a volume a mode names itself is that mode's alone,
// since two logins in one home would overwrite each other.
func validateVolumes(agents []Agent) error {
	type use struct {
		agent, mode string
		own         bool
	}
	uses := map[string]use{}
	for _, a := range agents {
		for _, m := range a.Modes {
			vol := VolumeName(a, m)
			here := use{agent: a.Name, mode: m.Name, own: m.Volume != ""}
			if prev, ok := uses[vol]; ok && (prev.agent != a.Name || prev.own || here.own) {
				return fmt.Errorf("agent %q mode %q: volume %s is already used by %s/%s",
					a.Name, m.Name, vol, prev.agent, prev.mode)
			}
			uses[vol] = here
		}
	}
	return nil
}

func validateLocalPorts(ports []int) error {
	seen := map[int]bool{}
	for _, p := range ports {
		if p < 1 || p > 65535 || seen[p] {
			return fmt.Errorf("local port %d is out of range or named twice", p)
		}
		seen[p] = true
	}
	return nil
}

// LocalAgentsFile adds agents, or modes of a built-in agent, to the built-in list.
const LocalAgentsFile = "agents.local.toml"

// LoadAgents reads the built-in agents and adds what agents.local.toml defines.
func LoadAgents() ([]Agent, error) {
	agents, err := decodeAgents("built-in default-agents.toml", container.DefaultAgents)
	if err != nil {
		return nil, err
	}
	path := Path(LocalAgentsFile)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		local, err := decodeAgents(path, data)
		if err != nil {
			return nil, err
		}
		keys, err := agentKeys(data)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if agents, err = mergeAgents(agents, local, keys); err != nil {
			return nil, err
		}
	}
	if err := validateAgents(agents); err != nil {
		return nil, err
	}
	return agents, nil
}

func decodeAgents(path string, data []byte) ([]Agent, error) {
	var cfg struct {
		Agents []Agent `toml:"agent"`
	}
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := refuseUnknownKeys(path, md); err != nil {
		return nil, err
	}
	return cfg.Agents, nil
}

// refuseUnknownKeys fails on a key the file at path sets that nothing reads.
// Such a key is a typo whose setting would silently not apply. For allow_hosts
// that means a firewall that blocks.
func refuseUnknownKeys(path string, md toml.MetaData) error {
	unknown := md.Undecoded()
	if len(unknown) == 0 {
		return nil
	}
	keys := make([]string, 0, len(unknown))
	for _, k := range unknown {
		keys = append(keys, k.String())
	}
	return fmt.Errorf("%s: unknown key(s): %s", path, strings.Join(keys, ", "))
}

// agentKeys lists the keys each [[agent]] block sets, in file order. A key set
// to its zero value, such as mcp = false, counts as set.
func agentKeys(data []byte) ([][]string, error) {
	var raw struct {
		Agents []map[string]any `toml:"agent"`
	}
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, err
	}
	keys := make([][]string, len(raw.Agents))
	for i, a := range raw.Agents {
		keys[i] = slices.Sorted(maps.Keys(a))
	}
	return keys, nil
}

// mergeAgents appends a new agent whole. A built-in agent only takes modes with
// names of their own, so a copy of a built-in mode cannot hold back a release.
func mergeAgents(builtin, local []Agent, keys [][]string) ([]Agent, error) {
	agents := slices.Clone(builtin)
	for n, l := range local {
		i := slices.IndexFunc(builtin, func(a Agent) bool { return a.Name == l.Name })
		if i < 0 {
			agents = append(agents, l)
			continue
		}
		for _, k := range keys[n] {
			if k != "name" && k != "mode" {
				return nil, fmt.Errorf("%s: agent %q is built in, so it takes only "+
					"[[agent.mode]] blocks, not %s", LocalAgentsFile, l.Name, k)
			}
		}
		for _, m := range l.Modes {
			taken := func(b Mode) bool { return b.Name == m.Name }
			if slices.ContainsFunc(builtin[i].Modes, taken) {
				return nil, fmt.Errorf("%s: agent %q already has a built-in mode %q, "+
					"give yours a name of its own", LocalAgentsFile, l.Name, m.Name)
			}
		}
		agents[i].Modes = append(slices.Clone(agents[i].Modes), l.Modes...)
	}
	return agents, nil
}
