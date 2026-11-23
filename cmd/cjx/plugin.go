package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
)

// The enforced plugin is mounted read-only, and its hooks are copied into the
// managed settings, which Claude Code reads from a root-owned directory. The
// agent can then neither turn them off nor change them.
const (
	pluginInSandbox       = "/opt/cjx/plugin"
	pluginPolicyInSandbox = "/etc/claude-code/managed-settings.d/50-enforced-plugin.json"
)

// An enforcedPlugin is the plugin whose hooks a session cannot turn off, zero
// for none.
type enforcedPlugin struct {
	Dir    string // host directory of the plugin
	Policy string // host file with its hooks as managed settings
}

// enforcePlugin writes the managed settings for the plugin in dir. It refuses a
// plugin that one of the writable host directories of the session holds.
func enforcePlugin(dir string, writable []string) (enforcedPlugin, error) {
	if err := refuseWritablePlugin(dir, writable); err != nil {
		return enforcedPlugin{}, err
	}
	policy, err := writePluginPolicy(dir)
	if err != nil {
		return enforcedPlugin{}, err
	}
	return enforcedPlugin{Dir: dir, Policy: policy}, nil
}

// pluginPolicy returns managed settings that run the hooks of the plugin in dir
// from pluginInSandbox and let no other hook run. Hooks of user, project and
// plugin settings stop under allowManagedHooksOnly, so the plugin's own copy
// does not run twice.
func pluginPolicy(dir string) ([]byte, error) {
	path := filepath.Join(dir, "hooks", "hooks.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("enforced_plugin: %w", err)
	}
	var plugin struct {
		Hooks json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &plugin); err != nil {
		return nil, fmt.Errorf("enforced_plugin: %s: %w", path, err)
	}
	if plugin.Hooks == nil {
		return nil, fmt.Errorf("enforced_plugin: %s has no hooks", path)
	}
	hooks := bytes.ReplaceAll(plugin.Hooks,
		[]byte("${CLAUDE_PLUGIN_ROOT}"), []byte(pluginInSandbox))
	return json.MarshalIndent(struct {
		AllowManagedHooksOnly bool            `json:"allowManagedHooksOnly"`
		Hooks                 json.RawMessage `json:"hooks"`
	}{AllowManagedHooksOnly: true, Hooks: hooks}, "", "  ")
}

// writePluginPolicy writes the session's managed settings for the plugin in dir
// to the cache and returns the file's path.
func writePluginPolicy(dir string) (string, error) {
	policy, err := pluginPolicy(dir)
	if err != nil {
		return "", err
	}
	cache := filepath.Join(config.CacheDir(), "policy")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(cache, strconv.Itoa(os.Getpid())+".json")
	// The agent reads the file as its own user.
	if err := os.WriteFile(path, policy, 0o644); err != nil { //nolint:gosec // holds no secret
		return "", err
	}
	return path, nil
}

// refuseWritablePlugin fails when one of the writable host directories of a
// session is the plugin, a directory above it or one inside it, since that
// second mount would make the read-only hooks writable. Symlinks are resolved
// first, so /home and /var/home on Fedora Silverblue compare equal.
func refuseWritablePlugin(plugin string, writable []string) error {
	resolved, err := filepath.EvalSymlinks(plugin)
	if err != nil {
		return fmt.Errorf("enforced_plugin: %w", err)
	}
	for _, d := range writable {
		dir, err := filepath.EvalSymlinks(d)
		if err != nil {
			return err
		}
		if within(dir, resolved) || within(resolved, dir) {
			return fmt.Errorf("%s is mounted writable and holds the enforced plugin %s, drop --rw",
				d, plugin)
		}
	}
	return nil
}

// within reports whether path is dir or lies below it. Both are absolute and
// free of symlinks.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
