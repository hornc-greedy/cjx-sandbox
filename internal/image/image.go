// Package image builds and refreshes the container images cjx runs agents in.
package image

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/container"
	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"
)

// Base is what every other layer builds on. Tools adds the user's own tools for
// every agent, and MCP the user's layer for MCP servers. Without a Containerfile
// each is an alias of the image below. Firewall runs each session's Squid.
const (
	Base     = "localhost/cjx-base:latest"
	Tools    = "localhost/cjx-tools:latest"
	MCP      = "localhost/cjx-mcp:latest"
	Firewall = "localhost/cjx-firewall:latest"
)

// driftHashLabel holds the hash cjx compares to decide on a rebuild.
const driftHashLabel = "cjx.drift-hash"

// The per-agent images start with these, followed by the agent name.
const (
	AgentPrefix = "localhost/cjx-agent-"
	UserPrefix  = "localhost/cjx-user-"
)

// AgentTag names the per-agent image.
func AgentTag(a config.Agent) string {
	return AgentPrefix + a.Name + ":latest"
}

// agentParent names the image the agent image builds on. Only agents with
// mcp = true get the layer for MCP servers.
func agentParent(a config.Agent) string {
	if a.Mcp {
		return MCP
	}
	return Tools
}

// UserTag names the image a run starts, the agent image with the entrypoint and
// the Claude Code policy on top.
func UserTag(a config.Agent) string {
	return UserPrefix + a.Name + ":latest"
}

// BuildBase builds the image every agent layer starts from.
func BuildBase(ctx context.Context, e *engine.Engine, extraArgs ...string) error {
	return buildEmbedded(ctx, e, Base, container.BaseFS, ".", extraArgs)
}

// BuildFirewall builds the Squid image the per-session firewall runs.
func BuildFirewall(ctx context.Context, e *engine.Engine, extraArgs ...string) error {
	return buildEmbedded(ctx, e, Firewall, container.FirewallFS, "firewall", extraArgs)
}

// buildEmbedded builds tag from a build context embedded in the binary. dir is
// the directory in fsys that holds the Containerfile.
func buildEmbedded(
	ctx context.Context, e *engine.Engine, tag string, fsys fs.FS, dir string, extraArgs []string,
) error {
	tmp, err := os.MkdirTemp("", "cjx-build-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := os.CopyFS(tmp, fsys); err != nil {
		return err
	}
	hash, err := embeddedDriftHash(fsys)
	if err != nil {
		return err
	}
	buildCtx := filepath.Join(tmp, dir)
	args := e.BuildArgs(engine.Build{
		Tag:           tag,
		Label:         driftHashLabel + "=" + hash,
		Containerfile: filepath.Join(buildCtx, "Containerfile"),
		Context:       buildCtx,
		Extra:         extraArgs,
	})
	if err := e.Run(ctx, args...); err != nil {
		return fmt.Errorf("build %s: %w", tag, err)
	}
	fmt.Printf("Built image %s\n", tag)
	return nil
}

// BuildAgent builds the agent layer and stamps its drift hash.
func BuildAgent(ctx context.Context, e *engine.Engine, a config.Agent, extraArgs ...string) error {
	parentDigest, err := e.ImageDigest(ctx, agentParent(a))
	if err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "cjx-build-agent-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	containerfile := agentContainerfile(a)
	cf := filepath.Join(tmp, "Containerfile")
	// A build context file, so world-readable is fine.
	if err := os.WriteFile(cf, []byte(containerfile), 0o644); err != nil { //nolint:gosec
		return err
	}

	label := driftHashLabel + "=" + driftHash(a, parentDigest, containerfile)
	args := e.BuildArgs(engine.Build{
		Tag: AgentTag(a), Label: label, Containerfile: cf, Context: tmp, Extra: extraArgs,
	})
	if err := e.Run(ctx, args...); err != nil {
		return fmt.Errorf("build %s: %w", AgentTag(a), err)
	}
	fmt.Printf("Built image %s\n", AgentTag(a))
	return nil
}

func driftHash(a config.Agent, parentDigest, containerfile string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "name=%s\n", a.Name)
	_, _ = fmt.Fprintf(h, "binary=%s\n", a.Binary)
	_, _ = fmt.Fprintf(h, "install=%s\n", a.Install)
	_, _ = fmt.Fprintf(h, "packages=%s\n", strings.Join(a.Packages, ","))
	h.Write([]byte("---\n"))
	h.Write([]byte(containerfile))
	h.Write([]byte("---\n"))
	_, _ = fmt.Fprintf(h, "parent=%s\n", parentDigest)
	return hex.EncodeToString(h.Sum(nil))
}

// embeddedDriftHash hashes an embedded build context so a cjx binary carrying
// changed image sources rebuilds instead of reusing the image it finds.
func embeddedDriftHash(fsys fs.FS) (string, error) {
	h, err := hashTree(fsys)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func layerDriftHash(buildCtx fs.FS, parentDigest string, leftOut ...string) (string, error) {
	h, err := hashTree(buildCtx, leftOut...)
	if err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(h, "parent=%s\n", parentDigest)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashTree hashes every file below fsys but those leftOut with its path, in path
// order.
func hashTree(fsys fs.FS, leftOut ...string) (hash.Hash, error) {
	var paths []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !slices.Contains(leftOut, p) {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		_, _ = fmt.Fprintf(h, "path=%s\n", p)
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		h.Write(data)
		h.Write([]byte("---\n"))
	}
	return h, nil
}

// EnsureBase builds the base image on first use and rebuilds it when this
// binary carries different sources than the image was built from.
func EnsureBase(ctx context.Context, e *engine.Engine) error {
	return ensureEmbedded(ctx, e, Base, container.BaseFS, BuildBase)
}

// EnsureFirewall builds the firewall image on first use and rebuilds it when
// this binary carries different sources than the image was built from.
func EnsureFirewall(ctx context.Context, e *engine.Engine) error {
	return ensureEmbedded(ctx, e, Firewall, container.FirewallFS, BuildFirewall)
}

func ensureEmbedded(
	ctx context.Context, e *engine.Engine, name string, fsys fs.FS,
	build func(context.Context, *engine.Engine, ...string) error,
) error {
	if e.Exists(engine.Image, name) {
		want, err := embeddedDriftHash(fsys)
		if err != nil {
			return err
		}
		if want == e.ImageLabel(ctx, name, driftHashLabel) {
			return nil
		}
		fmt.Printf("Rebuilding %s: image sources changed\n", name)
	}
	return build(ctx, e)
}

// EnsureAgent rebuilds the agent image when it is missing or has drifted. It
// leaves the user image to EnsureUser, because removing it here would pull the
// image from under a running session.
func EnsureAgent(ctx context.Context, e *engine.Engine, a config.Agent) error {
	parentDigest, err := e.ImageDigest(ctx, agentParent(a))
	if err != nil {
		return err
	}
	want := driftHash(a, parentDigest, agentContainerfile(a))
	if want == e.ImageLabel(ctx, AgentTag(a), driftHashLabel) {
		return nil
	}
	return BuildAgent(ctx, e, a)
}

// EnsureTools rebuilds the tools layer when its build context or the base image
// underneath it has changed.
func EnsureTools(ctx context.Context, e *engine.Engine) error {
	l, err := toolsLayer()
	if err != nil {
		return err
	}
	_, err = l.ensure(ctx, e)
	return err
}

// BuildTools builds the tools layer, or retags the base image when there is
// nothing to stack.
func BuildTools(ctx context.Context, e *engine.Engine, extraArgs ...string) error {
	l, err := toolsLayer()
	if err != nil {
		return err
	}
	return l.build(ctx, e, extraArgs...)
}

func toolsLayer() (layer, error) {
	buildCtx, err := customContext("tools")
	return layer{Tag: Tools, Parent: Base, Context: buildCtx}, err
}

// EnsureMCP rebuilds the MCP layer when its build context or the tools layer
// underneath it has changed.
func EnsureMCP(ctx context.Context, e *engine.Engine) error {
	l, err := mcpLayer()
	if err != nil {
		return err
	}
	_, err = l.ensure(ctx, e)
	return err
}

// BuildMCP builds the MCP layer, or retags the tools layer when there is nothing
// to stack.
func BuildMCP(ctx context.Context, e *engine.Engine, extraArgs ...string) error {
	l, err := mcpLayer()
	if err != nil {
		return err
	}
	return l.build(ctx, e, extraArgs...)
}

func mcpLayer() (layer, error) {
	buildCtx, err := customContext("mcp-server")
	return layer{Tag: MCP, Parent: Tools, Context: buildCtx, LeftOut: []string{"mcp.json"}}, err
}

// EnsureUser rebuilds the image a run starts when its files or the agent image
// underneath it have changed, and reports whether it did.
func EnsureUser(ctx context.Context, e *engine.Engine, a config.Agent) (bool, error) {
	l, err := userLayer(a)
	if err != nil {
		return false, err
	}
	return l.ensure(ctx, e)
}

// BuildUser builds the image a run starts.
func BuildUser(ctx context.Context, e *engine.Engine, a config.Agent) error {
	l, err := userLayer(a)
	if err != nil {
		return err
	}
	return l.build(ctx, e)
}

func userLayer(a config.Agent) (layer, error) {
	buildCtx, err := fs.Sub(container.UserFS, "user")
	return layer{Tag: UserTag(a), Parent: AgentTag(a), Context: buildCtx}, err
}

// A layer is the image a Containerfile builds on a parent.
type layer struct {
	Tag     string
	Parent  string
	Context fs.FS    // holds the Containerfile, nil when there is nothing to stack
	LeftOut []string // files of Context no build sees, since a run mounts them
}

// customContext returns the build context name below the config directory, or
// nil when it holds no Containerfile.
func customContext(name string) (fs.FS, error) {
	containerfile := config.Path(name, "Containerfile")
	if _, err := os.Stat(containerfile); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return os.DirFS(filepath.Dir(containerfile)), nil
}

// ensure builds the layer when it is missing or its build context or its parent
// has changed, and reports whether it did.
func (l layer) ensure(ctx context.Context, e *engine.Engine) (bool, error) {
	if l.Context != nil {
		hash, err := l.driftHash(ctx, e)
		if err != nil {
			return false, err
		}
		if hash == e.ImageLabel(ctx, l.Tag, driftHashLabel) {
			return false, nil
		}
	}
	return true, l.build(ctx, e)
}

func (l layer) driftHash(ctx context.Context, e *engine.Engine) (string, error) {
	parentDigest, err := e.ImageDigest(ctx, l.Parent)
	if err != nil {
		return "", err
	}
	return layerDriftHash(l.Context, parentDigest, l.LeftOut...)
}

// agentContainerfile runs Install with HOME=/opt/cjx/stash so it survives the
// home-volume overlay.
func agentContainerfile(a config.Agent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n\n", agentParent(a))
	if len(a.Packages) > 0 {
		b.WriteString("USER root\n")
		fmt.Fprintf(&b,
			"RUN apt-get update && apt-get install -y --no-install-recommends \\\n    %s \\\n",
			strings.Join(a.Packages, " "))
		b.WriteString("    && rm -rf /var/lib/apt/lists/*\n\n")
	}
	if a.Install != "" {
		b.WriteString("USER agent\n")
		b.WriteString("ENV HOME=/opt/cjx/stash NPM_CONFIG_PREFIX=/opt/cjx/stash/.local " +
			"PATH=/opt/cjx/stash/.local/bin:/usr/local/bin:/usr/bin:/bin\n")
		b.WriteString("RUN " + a.Install + "\n\n")
		b.WriteString("ENV HOME=/home/agent NPM_CONFIG_PREFIX=/home/agent/.local " +
			"PATH=/home/agent/.local/bin:/usr/local/bin:/usr/bin:/bin\n")
	}
	// A packages-only agent would otherwise run as root.
	b.WriteString("USER agent\n")
	return b.String()
}

// build stacks the layer on its parent with the drift hash as its label, or
// retags the parent when there is nothing to stack.
func (l layer) build(ctx context.Context, e *engine.Engine, extraArgs ...string) error {
	if l.Context == nil {
		if err := e.Run(ctx, "tag", l.Parent, l.Tag); err != nil {
			return fmt.Errorf("tag %s: %w", l.Tag, err)
		}
		return nil
	}
	hash, err := l.driftHash(ctx, e)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "cjx-build-layer-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := os.CopyFS(tmp, l.Context); err != nil {
		return err
	}
	for _, name := range l.LeftOut {
		if err := os.RemoveAll(filepath.Join(tmp, name)); err != nil {
			return err
		}
	}
	containerfile, err := fs.ReadFile(l.Context, "Containerfile")
	if err != nil {
		return err
	}
	wrapped := filepath.Join(tmp, "Containerfile.cjx")
	body := []byte(wrapContainerfile(l.Parent, string(containerfile)))
	// A build context file, so world-readable is fine.
	if err := os.WriteFile(wrapped, body, 0o644); err != nil { //nolint:gosec
		return err
	}

	args := e.BuildArgs(engine.Build{
		Tag:           l.Tag,
		Label:         driftHashLabel + "=" + hash,
		Containerfile: wrapped,
		Context:       tmp,
		Extra:         extraArgs,
	})
	if err := e.Run(ctx, args...); err != nil {
		return fmt.Errorf("build %s: %w", l.Tag, err)
	}
	return nil
}

// wrapContainerfile prepends FROM <parent> and drops any FROM in containerfile.
func wrapContainerfile(parent, containerfile string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", parent)
	for _, line := range strings.Split(containerfile, "\n") {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "FROM ") {
			continue
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// pruneDanglingArgs filters by the drift-hash label so only cjx's own images
// are removed.
func pruneDanglingArgs() []string {
	return []string{"image", "prune", "-f", "--filter", "label=" + driftHashLabel}
}

// PruneDangling reclaims the dangling images a rebuild or retag leaves behind
// and prints the space freed. A failure only warns.
func PruneDangling(ctx context.Context, e *engine.Engine) {
	out, err := e.Output(ctx, pruneDanglingArgs()...)
	if err != nil {
		ui.Warnf("warning: prune dangling images: %v\n%s", err, out)
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(line, "Total reclaimed space:") {
			fmt.Println(line)
		}
	}
}
