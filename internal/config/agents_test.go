package config

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLoadAgentsEmbeddedDefault(t *testing.T) {
	// Empty HOME -> no agents.local.toml -> the built-in agents alone.
	t.Setenv("HOME", t.TempDir())

	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("loadAgents: %v", err)
	}
	if len(agents) == 0 {
		t.Fatal("no agents in embedded default")
	}

	var claude *Agent
	for i := range agents {
		if agents[i].Binary == "claude" {
			claude = &agents[i]
			break
		}
	}
	if claude == nil {
		t.Fatal("embedded default missing claude agent (binary=claude)")
	}
	// claude opts into the mcp-server layer; other agents default to off.
	if !claude.Mcp {
		t.Error("claude default should set mcp = true")
	}
	for i := range agents {
		if agents[i].Binary == "pi" && agents[i].Mcp {
			t.Error("pi should default to mcp = false")
		}
	}

	// A subscription login lives in the home volume, so no built-in agent takes
	// variables from the host shell.
	for _, a := range agents {
		if len(a.EnvPrefixes) > 0 {
			t.Errorf("%s forwards %v from the host", a.Name, a.EnvPrefixes)
		}
	}
}

func TestResolve(t *testing.T) {
	d := Limits{CPUs: 2, Memory: "4g", PIDs: 512, ShmSize: "1g", TmpSize: "2g"}
	cases := []struct {
		name string
		run  Limits
		a    Agent
		m    Mode
		want Limits
	}{
		{
			name: "all defaults",
			want: Limits{CPUs: 2, Memory: "4g", PIDs: 512, ShmSize: "1g", TmpSize: "2g"},
		},
		{
			name: "agent-level wins over defaults",
			a:    Agent{CPUs: 4, Memory: "8g", PIDs: 1024},
			want: Limits{CPUs: 4, Memory: "8g", PIDs: 1024, ShmSize: "1g", TmpSize: "2g"},
		},
		{
			name: "mode-level overrides agent",
			a:    Agent{CPUs: 4, Memory: "8g", PIDs: 1024},
			m:    Mode{CPUs: 8, Memory: "16g", PIDs: 2048},
			want: Limits{CPUs: 8, Memory: "16g", PIDs: 2048, ShmSize: "1g", TmpSize: "2g"},
		},
		{
			name: "mode partial override",
			a:    Agent{CPUs: 4, Memory: "8g"},
			m:    Mode{Memory: "16g"},
			want: Limits{CPUs: 4, Memory: "16g", PIDs: 512, ShmSize: "1g", TmpSize: "2g"},
		},
		{
			name: "run flags override mode",
			run:  Limits{CPUs: 6, PIDs: 4096, TmpSize: "3g"},
			a:    Agent{CPUs: 4, Memory: "8g"},
			m:    Mode{CPUs: 8, PIDs: 2048},
			want: Limits{CPUs: 6, Memory: "8g", PIDs: 4096, ShmSize: "1g", TmpSize: "3g"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Resolve(c.run, c.a, c.m, d); got != c.want {
				t.Errorf("resolve = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestVolumeNameFor(t *testing.T) {
	cases := []struct {
		name string
		a    Agent
		m    Mode
		want string
	}{
		{"agent slug only", Agent{Volume: "claude"}, Mode{}, "cjx-home-claude"},
		{"mode slug overrides agent", Agent{Volume: "av"}, Mode{Volume: "mv"}, "cjx-home-mv"},
		{"mode slug only", Agent{}, Mode{Volume: "mv"}, "cjx-home-mv"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := VolumeName(c.a, c.m); got != c.want {
				t.Errorf("volumeNameFor = %q, want %q", got, c.want)
			}
		})
	}
}

func TestValidateAgents(t *testing.T) {
	ok := []Agent{{
		Name:   "claude",
		Volume: "claude-sub",
		Modes: []Mode{
			{Name: "Subscription"},
			{Name: "Second"},
			{Name: "Work", Volume: "claude-work"},
		},
	}}
	if err := validateAgents(ok); err != nil {
		t.Errorf("valid input rejected: %v", err)
	}

	bad := []struct {
		name  string
		input []Agent
		want  string
	}{
		{"empty agents list", []Agent{}, "no agents defined"},
		{"empty agent name", []Agent{{Name: ""}}, "agent name"},
		{"slash in agent name", []Agent{{Name: "foo/bar"}}, "agent name"},
		{"leading dot in agent name", []Agent{{Name: ".hidden"}}, "agent name"},
		{"empty mode name", []Agent{{Name: "a", Modes: []Mode{{Name: ""}}}}, "mode name"},
		{"path traversal in agent volume", []Agent{{Name: "a", Volume: "../etc"}}, "agent volume"},
		{
			"shell metachar in mode volume",
			[]Agent{{Name: "a", Modes: []Mode{{Name: "m", Volume: "v$x"}}}},
			"mode volume",
		},
		{"agent with no modes", []Agent{{Name: "a"}}, "no modes"},
		{
			"no volume on agent or mode",
			[]Agent{{Name: "a", Modes: []Mode{{Name: "m"}}}},
			"volume must be set",
		},
		{
			"agent defined twice",
			[]Agent{
				{Name: "a", Volume: "v", Modes: []Mode{{Name: "m"}}},
				{Name: "a", Volume: "w", Modes: []Mode{{Name: "m"}}},
			},
			"defined twice",
		},
		{
			"mode defined twice",
			[]Agent{{Name: "a", Volume: "v", Modes: []Mode{{Name: "m"}, {Name: "m"}}}},
			"defined twice",
		},
		{
			"a mode naming another agent's volume",
			[]Agent{
				{Name: "a", Modes: []Mode{{Name: "m", Volume: "home"}}},
				{Name: "b", Modes: []Mode{{Name: "m", Volume: "home"}}},
			},
			"already used",
		},
		{
			"a mode naming its agent's shared volume",
			[]Agent{{
				Name: "a", Volume: "home",
				Modes: []Mode{{Name: "m"}, {Name: "n", Volume: "home"}},
			}},
			"already used",
		},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			err := validateAgents(c.input)
			if err == nil {
				t.Fatal("want error, got nil")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

func TestLoadAgentsAddsLocalAgentsAndModes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "claude"

  [[agent.mode]]
  name = "Extra"
  volume = "claude-extra"

[[agent]]
name = "acme"
binary = "acme"

  [[agent.mode]]
  name = "default"
  volume = "acme-default"
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("LoadAgents: %v", err)
	}
	modes := map[string]string{}
	var acme bool
	for _, a := range agents {
		if a.Name == "claude" {
			if a.Binary != "claude" {
				t.Errorf("claude lost its built-in binary: %q", a.Binary)
			}
			for _, m := range a.Modes {
				modes[m.Name] = m.Display
			}
		}
		acme = acme || a.Name == "acme"
	}
	if _, ok := modes["Extra"]; !ok {
		t.Errorf("a new local mode was not added: %v", modes)
	}
	if _, ok := modes["Subscription"]; !ok {
		t.Errorf("the built-in mode went missing: %v", modes)
	}
	if !acme {
		t.Error("a new local agent was not added")
	}
}

// A built-in agent keeps its own install, hosts and limits, so a stale copy of
// them in agents.local.toml cannot hold back what a release changes.
func TestLoadAgentsRefusesToRedefineABuiltInAgent(t *testing.T) {
	for name, line := range map[string]string{
		"a changed install": `install = "curl -fsSL https://pi.dev/install.sh | sh"`,
		"a zero value":      `mcp = false`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if err := os.MkdirAll(Path(), 0o700); err != nil {
				t.Fatal(err)
			}
			local := "[[agent]]\nname = \"pi.dev\"\n" + line + "\n"
			if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadAgents(); err == nil || !strings.Contains(err.Error(), "built in") {
				t.Fatalf("LoadAgents = %v, want a refusal naming the built-in agent", err)
			}
		})
	}
}

// A local copy of a built-in mode would pin it to the release it was copied from.
func TestLoadAgentsRefusesABuiltInModeName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "pi.dev"

  [[agent.mode]]
  name = "Subscription"
  volume = "pi-work"
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAgents(); err == nil || !strings.Contains(err.Error(), "built-in mode") {
		t.Fatalf("LoadAgents = %v, want a refusal naming the built-in mode", err)
	}
}

func TestLoadAgentsRefusesALocalAgentDefinedTwice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const block = `[[agent]]
name = "acme"
binary = "acme"

  [[agent.mode]]
  name = "default"
  volume = "acme-default"
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(block+"\n"+block), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAgents(); err == nil || !strings.Contains(err.Error(), "defined twice") {
		t.Fatalf("LoadAgents = %v, want a refusal naming the duplicate", err)
	}
}

// A misspelled key must fail loudly: the setting it stands for never applies,
// and for allow_hosts that silently narrows the firewall.
func TestLoadAgentsRejectsUnknownKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `[[agent]]
name = "claude"
binary = "claude"
allow_host = ["api.anthropic.com"]

  [[agent.mode]]
  name = "Subscription"
  volume = "claude-subscription"
  allow_host = ["api.anthropic.com"]
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadAgents()
	if err == nil {
		t.Fatal("LoadAgents accepted misspelled keys")
	}
	for _, want := range []string{"agent.allow_host", "agent.mode.allow_host"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %q: %v", want, err)
		}
	}
}

// Reading the agent list must not create anything; only SeedAllowlist writes.
func TestLoadAgentsWritesNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("LoadAgents: %v", err)
	}
	if len(agents) == 0 {
		t.Fatal("no agents from the built-in default")
	}
	if _, err := os.Stat(Path()); !errors.Is(err, fs.ErrNotExist) {
		entries, _ := os.ReadDir(Path())
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("LoadAgents created %s containing %v", Path(), names)
	}

	if err := SeedAllowlist(); err != nil {
		t.Fatalf("SeedAllowlist: %v", err)
	}
	if _, err := os.Stat(Path("allowlist")); err != nil {
		t.Errorf("SeedAllowlist did not create the allowlist: %v", err)
	}
}

// Every volume the config maps to carries a mode suffix, so a bare cjx-home is
// a leftover from before per-mode volumes and must read as an orphan.
func TestKnownVolumes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("LoadAgents: %v", err)
	}
	known := KnownVolumes(agents)
	if known[VolumePrefix] {
		t.Errorf("%q counts as mapped, so it would never be offered for pruning", VolumePrefix)
	}
	for name := range known {
		if !strings.HasPrefix(name, VolumePrefix+"-") {
			t.Errorf("volume %q has no mode suffix", name)
		}
	}
	for _, want := range []string{"cjx-home-claude-subscription", "cjx-home-codex-subscription"} {
		if !known[want] {
			t.Errorf("default config does not map %q; got %v", want, known)
		}
	}
}

// OpenCode connects a provider itself, so its Connect mode reaches the API hosts
// of the common providers and its Copilot mode those of GitHub Copilot. Its Local
// mode reaches the model servers on the user's machine.
func TestLoadAgentsHasOpenCode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.Name != "opencode" {
			continue
		}
		hosts := map[string][]string{}
		ports := map[string][]int{}
		for _, m := range a.Modes {
			hosts[m.Name] = m.AllowHosts
			ports[m.Name] = m.LocalPorts
		}
		if !slices.Contains(hosts["Connect"], "api.anthropic.com") ||
			!slices.Contains(hosts["Copilot"], "*.githubcopilot.com") {
			t.Fatalf("opencode lacks the Connect or Copilot mode: %+v", a.Modes)
		}
		if !slices.Equal(ports["Local"], []int{11434, 1234}) {
			t.Errorf("opencode's Local mode reaches %v, want Ollama and LM Studio", ports["Local"])
		}
		return
	}
	t.Error("embedded default missing the opencode agent")
}

// Each API key mode of OpenCode hands its key to the firewall under the variable
// the provider's SDK reads.
func TestLoadAgentsHasOpenCodeKeyModes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Anthropic": "ANTHROPIC_API_KEY", "OpenAI": "OPENAI_API_KEY",
		"OpenRouter": "OPENROUTER_API_KEY",
	}
	for _, a := range agents {
		if a.Name != "opencode" {
			continue
		}
		for _, m := range a.Modes {
			if env, ok := want[m.Name]; ok && len(m.Credentials) == 1 &&
				m.Credentials[0].Env == env {
				delete(want, m.Name)
			}
		}
	}
	if len(want) > 0 {
		t.Errorf("opencode lacks key modes: %v", want)
	}
}

// Claude Code reaches a local Ollama through its Anthropic-compatible API.
func TestLoadAgentsHasClaudeLocalMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		for _, m := range a.Modes {
			if a.Name == "claude" && m.Name == "Local" {
				if !slices.Equal(m.LocalPorts, []int{11434}) ||
					m.Env["ANTHROPIC_BASE_URL"] != "http://localhost:11434" ||
					m.ModelFlag != "--model" ||
					m.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "65536" ||
					!slices.Equal(m.HostEnv, []string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS"}) {
					t.Errorf("claude Local mode = %+v", m)
				}
				return
			}
		}
	}
	t.Error("claude has no Local mode")
}

// pi.dev reaches the model servers on the user's machine in its Local mode.
func TestLoadAgentsHasPiLocalMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		for _, m := range a.Modes {
			if a.Name == "pi.dev" && m.Name == "Local" {
				if !slices.Equal(m.LocalPorts, []int{11434, 1234}) {
					t.Errorf("pi.dev Local mode reaches %v", m.LocalPorts)
				}
				return
			}
		}
	}
	t.Error("pi.dev has no Local mode")
}

// The codex block only helps if the shipped default still parses: an unknown key
// or a name podman rejects would surface on a run, not here.
func TestLoadAgentsHasCodex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("loadAgents: %v", err)
	}
	var codex *Agent
	for i := range agents {
		if agents[i].Name == "codex" {
			codex = &agents[i]
			break
		}
	}
	if codex == nil {
		t.Fatal("embedded default missing the codex agent")
	}
	if len(codex.Modes) != 2 || codex.Modes[0].Name != "Subscription" {
		t.Fatalf("codex has %d mode(s), want Subscription first", len(codex.Modes))
	}
	if local := codex.Modes[1]; local.Name != "Local" ||
		!slices.Equal(local.Args, []string{"-c", "model_provider=ollama"}) ||
		local.ModelFlag != "-m" {
		t.Errorf("codex Local mode = %+v", local)
	}
	if got := VolumeName(*codex, codex.Modes[0]); got != "cjx-home-codex-subscription" {
		t.Errorf("volume = %q, want cjx-home-codex-subscription", got)
	}
}

func TestValidateCredentials(t *testing.T) {
	good := Credential{
		Name: "claude-token", Env: "CLAUDE_CODE_OAUTH_TOKEN",
		Hosts: []string{"api.anthropic.com", "api.example.com"}, Header: "Authorization",
		Format: "Bearer %s",
	}
	agent := func(cs ...Credential) []Agent {
		return []Agent{{Name: "a", Modes: []Mode{{Name: "m", Volume: "v", Credentials: cs}}}}
	}
	if err := validateAgents(agent(good)); err != nil {
		t.Errorf("valid credential rejected: %v", err)
	}
	if err := validateAgents(agent(good, good)); err == nil ||
		!strings.Contains(err.Error(), "defined twice") {
		t.Errorf("a credential defined twice: %v", err)
	}
	bad := []struct {
		name string
		edit func(*Credential)
		want string
	}{
		{"name with a slash", func(c *Credential) { c.Name = "a/b" }, "invalid name"},
		{"env with a dash", func(c *Credential) { c.Env = "A-B" }, "invalid env"},
		{"header with a space", func(c *Credential) { c.Header = "X Key" }, "invalid header"},
		{"format without %s", func(c *Credential) { c.Format = "Bearer" }, "exactly one"},
		{"format with two %s", func(c *Credential) { c.Format = "%s %s" }, "exactly one"},
		{"format with %d", func(c *Credential) { c.Format = "%d %s" }, "exactly one"},
		{"format with a quote", func(c *Credential) { c.Format = `"%s"` }, "quote"},
		{"format with a line break", func(c *Credential) { c.Format = "%s\nX: y" }, "line break"},
		{"no hosts", func(c *Credential) { c.Hosts = nil }, "no hosts"},
		{"host with a port", func(c *Credential) { c.Hosts = []string{"h.com:443"} }, "invalid host"},
		{"host with a path", func(c *Credential) { c.Hosts = []string{"h.com/x"} }, "invalid host"},
		{"wildcard host", func(c *Credential) { c.Hosts = []string{"*.h.com"} }, "exactly"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			cred := good
			cred.Hosts = slices.Clone(good.Hosts)
			c.edit(&cred)
			err := validateAgents(agent(cred))
			if err == nil {
				t.Fatal("want error, got nil")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

// A mode may set variables for its agent, and a variable name the shell could
// not export is refused.
func TestLoadAgentsReadsModeEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "acme"
binary = "acme"

  [[agent.mode]]
  name = "m"
  volume = "acme-m"
  env = { ACME_URL = "http://localhost:11434", ACME_KEY = "" }
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	if m := agents[len(agents)-1].Modes[0]; m.Env["ACME_URL"] != "http://localhost:11434" {
		t.Errorf("mode = %+v", m)
	}
	if err := validateAgents([]Agent{{Name: "a", Modes: []Mode{{
		Name: "m", Volume: "v", Env: map[string]string{"A-B": "x"},
	}}}}); err == nil || !strings.Contains(err.Error(), "invalid env") {
		t.Errorf("a bad variable name was accepted: %v", err)
	}
}

func TestLoadAgentsReadsModeArgs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "acme"
binary = "acme"

  [[agent.mode]]
  name = "m"
  volume = "acme-m"
  args = ["--oss"]
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	if m := agents[len(agents)-1].Modes[0]; !slices.Equal(m.Args, []string{"--oss"}) {
		t.Errorf("mode = %+v", m)
	}
}

func TestValidateHostEnv(t *testing.T) {
	agent := func(names ...string) []Agent {
		return []Agent{{Name: "a", Modes: []Mode{{Name: "m", Volume: "v", HostEnv: names}}}}
	}
	if err := validateAgents(agent("CLAUDE_CODE_MAX_CONTEXT_TOKENS")); err != nil {
		t.Errorf("a valid name was rejected: %v", err)
	}
	if err := validateAgents(agent("A-B")); err == nil || !strings.Contains(err.Error(), "host_env") {
		t.Errorf("a bad name was accepted: %v", err)
	}
}

func TestValidateModelFlag(t *testing.T) {
	agent := func(flag string, ports ...int) []Agent {
		return []Agent{{Name: "a", Modes: []Mode{{
			Name: "m", Volume: "v", ModelFlag: flag, LocalPorts: ports,
		}}}}
	}
	if err := validateAgents(agent("-m", 11434)); err != nil {
		t.Errorf("a valid model flag was rejected: %v", err)
	}
	for _, agents := range [][]Agent{agent("-m"), agent("m", 11434)} {
		if err := validateAgents(agents); err == nil || !strings.Contains(err.Error(), "model_flag") {
			t.Errorf("%+v: %v", agents[0].Modes[0], err)
		}
	}
}

func TestValidateLocalPorts(t *testing.T) {
	agent := func(ports ...int) []Agent {
		return []Agent{{Name: "a", Modes: []Mode{{Name: "m", Volume: "v", LocalPorts: ports}}}}
	}
	if err := validateAgents(agent(11434, 1234)); err != nil {
		t.Errorf("valid ports rejected: %v", err)
	}
	for _, ports := range [][]int{{0}, {65536}, {11434, 11434}} {
		if err := validateAgents(agent(ports...)); err == nil ||
			!strings.Contains(err.Error(), "local port") {
			t.Errorf("ports %v: %v", ports, err)
		}
	}
}

// A local mode of a built-in agent may have credentials, and a key the block
// does not know is refused like any other.
func TestLoadAgentsReadsCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const local = `[[agent]]
name = "claude"

  [[agent.mode]]
  name = "Key"
  volume = "claude-key"

    [[agent.mode.credential]]
    name = "anthropic-key"
    env = "ANTHROPIC_API_KEY"
    hosts = ["api.anthropic.com"]
    header = "x-api-key"
    format = "%s"
`
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err := LoadAgents()
	if err != nil {
		t.Fatalf("LoadAgents: %v", err)
	}
	var got []Credential
	for _, a := range agents {
		for _, m := range a.Modes {
			if m.Name == "Key" {
				got = m.Credentials
			}
		}
	}
	if len(got) != 1 || got[0].Header != "x-api-key" || got[0].Env != "ANTHROPIC_API_KEY" {
		t.Errorf("credential not read: %+v", got)
	}

	typo := strings.Replace(local, "header =", "headers =", 1)
	if err := os.WriteFile(Path(LocalAgentsFile), []byte(typo), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAgents(); err == nil || !strings.Contains(err.Error(), "headers") {
		t.Errorf("a misspelled credential key was accepted: %v", err)
	}
}

// The built-in token mode keeps the agent on a placeholder. The token itself
// only ever reaches api.anthropic.com through the firewall.
func TestLoadAgentsHasTheClaudeTokenMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agents, err := LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		for _, m := range a.Modes {
			if a.Name == "claude" && m.Name == "Token" {
				want := []Credential{{
					Name: "claude-oauth-token", Env: "CLAUDE_CODE_OAUTH_TOKEN",
					Hosts: []string{"api.anthropic.com"}, Header: "Authorization",
					Format: "Bearer %s",
				}}
				if !reflect.DeepEqual(m.Credentials, want) {
					t.Errorf("token mode credentials: %+v", m.Credentials)
				}
				return
			}
		}
	}
	t.Error("claude has no Token mode")
}
