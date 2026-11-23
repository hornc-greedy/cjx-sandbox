package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine/enginetest"
)

// writePlugin writes a plugin with the given hooks.json under a temp directory.
func writePlugin(t *testing.T, hooks string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "hooks", "hooks.json")
	if err := os.WriteFile(path, []byte(hooks), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The managed copy runs the scripts from the read-only mount and lets no other
// hook run.
func TestPluginPolicyRunsTheHooksFromTheMount(t *testing.T) {
	dir := writePlugin(t, `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [
		{"type": "command", "command": "\"${CLAUDE_PLUGIN_ROOT}\"/hooks/scripts/guard.sh"}]}]}}`)
	data, err := pluginPolicy(dir)
	if err != nil {
		t.Fatalf("pluginPolicy(%s) = %v", dir, err)
	}
	var policy struct {
		AllowManagedHooksOnly bool `json:"allowManagedHooksOnly"`
		Hooks                 struct {
			PreToolUse []struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &policy); err != nil {
		t.Fatalf("pluginPolicy(%s) is no JSON: %v\n%s", dir, err, data)
	}
	if !policy.AllowManagedHooksOnly {
		t.Errorf("pluginPolicy(%s) leaves allowManagedHooksOnly off:\n%s", dir, data)
	}
	got := policy.Hooks.PreToolUse[0].Hooks[0].Command
	if want := `"/opt/cjx/plugin"/hooks/scripts/guard.sh`; got != want {
		t.Errorf("pluginPolicy(%s) command = %s, want %s", dir, got, want)
	}
}

func TestPluginPolicyRefuses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		hooks   string
		wantErr string
	}{
		{"no hooks key", `{"description": "x"}`, "has no hooks"},
		{"broken JSON", `{"hooks": `, "hooks.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pluginPolicy(writePlugin(t, tc.hooks))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("pluginPolicy with %s = %v, want an error with %q",
					tc.hooks, err, tc.wantErr)
			}
		})
	}
}

func TestPluginPolicyRefusesAMissingPlugin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	_, err := pluginPolicy(dir)
	if err == nil || !strings.Contains(err.Error(), "enforced_plugin") {
		t.Errorf("pluginPolicy(%s) = %v, want an error naming enforced_plugin", dir, err)
	}
}

// A writable mount on the plugin, above it or inside it would let the agent
// change the hooks that hold it, also when a symlink names the same directory.
func TestRefuseWritablePlugin(t *testing.T) {
	home := t.TempDir()
	plugin := filepath.Join(home, "rules")
	for _, dir := range []string{filepath.Join(plugin, "hooks"), filepath.Join(home, "rules-old")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		writable []string
		wantErr  bool
	}{
		{"the plugin itself", []string{plugin}, true},
		{"a directory above it", []string{home}, true},
		{"a directory inside it", []string{filepath.Join(plugin, "hooks")}, true},
		{"a symlink to a directory above it", []string{link}, true},
		{"the root", []string{"/"}, true},
		{"a directory beside it", []string{filepath.Join(home, "rules-old")}, false},
		{"nothing writable", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := refuseWritablePlugin(plugin, tc.writable)
			if (err != nil) != tc.wantErr {
				t.Errorf("refuseWritablePlugin(%s, %v) = %v, want an error %t",
					plugin, tc.writable, err, tc.wantErr)
			}
		})
	}
}

// enforcePluginFixture enforces plugin in settings.toml and selects Claude Code.
func enforcePluginFixture(t *testing.T, plugin string) {
	t.Helper()
	runFixture(t)
	settings := fmt.Sprintf("enforced_plugin = %q\n", plugin)
	if err := os.WriteFile(config.Path(config.SettingsFile), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err := config.LoadAgents()
	if err != nil {
		t.Fatal(err)
	}
	a, m, ok := config.FindSelection(agents, config.Selection{Agent: agentNameClaude, Mode: "Subscription"})
	if !ok {
		t.Fatal("no Claude Code subscription mode")
	}
	config.SaveSelection(a, m)
}

// The sandbox gets the plugin and its policy, and the policy is gone afterwards.
func TestRunEnforcesThePlugin(t *testing.T) {
	plugin := writePlugin(t, `{"hooks": {}}`)
	enforcePluginFixture(t, plugin)
	c := enginetest.Fake(t, "image inspect --format=>sha256:1"+
		";logs=>Accepting HTTP Socket connections at conn13"+
		";network inspect=>10.89.0.0/24"+
		";inspect --format=>10.89.0.7")
	if err := runSandbox(t.Context(), mustEngine(t), "", runOpts{}); err != nil {
		t.Fatal(err)
	}
	calls := c.All()
	i := slices.IndexFunc(calls, func(s string) bool { return strings.HasPrefix(s, "run --rm") })
	if i < 0 {
		t.Fatalf("runSandbox with the plugin %s ran %v, want a run --rm", plugin, calls)
	}
	sandbox := calls[i]
	for _, want := range []string{plugin + ":" + pluginInSandbox, pluginPolicyInSandbox + ":ro"} {
		if !strings.Contains(sandbox, want) {
			t.Errorf("sandbox with the plugin %s = %s, want it to contain %q", plugin, sandbox, want)
		}
	}
	left, err := os.ReadDir(filepath.Join(config.CacheDir(), "policy"))
	if err != nil || len(left) != 0 {
		t.Errorf("policies left after the run = %v, %v, want none", left, err)
	}
}

// A plugin that cannot be enforced stops the run before the sandbox starts.
func TestRunRefusesThePlugin(t *testing.T) {
	for _, tc := range []struct {
		name, hooks string
		opts        runOpts
		want        string
	}{
		{"a writable project", `{"hooks": {}}`, runOpts{rw: true}, "drop --rw"},
		{"no hooks", `{}`, runOpts{}, "has no hooks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plugin := writePlugin(t, tc.hooks)
			enforcePluginFixture(t, plugin)
			t.Chdir(plugin)
			c := enginetest.Fake(t, "image inspect --format=>sha256:1")
			err := runSandbox(t.Context(), mustEngine(t), "", tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("runSandbox with the plugin %s = %v, want an error with %q", tc.hooks, err, tc.want)
			}
			if c.Got("run ") {
				t.Errorf("runSandbox with the plugin %s ran %v, want nothing started", tc.hooks, c.All())
			}
		})
	}
}

// Only --rw makes host directories writable.
func TestWritableDirs(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts runOpts
		want []string
	}{
		{"read-only", runOpts{addDirs: []string{"/a"}}, nil},
		{"read-write", runOpts{rw: true, addDirs: []string{"/a"}}, []string{"/project", "/a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := writableDirs(tc.opts, "/project"); !slices.Equal(got, tc.want) {
				t.Errorf("writableDirs(%+v) = %v, want %v", tc.opts, got, tc.want)
			}
		})
	}
}
