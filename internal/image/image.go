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
	"sort"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/container"
	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/engine"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"
)

// Base is what every agent layer builds on, Firewall runs each session's Squid.
const (
	Base     = "localhost/cjx-base:latest"
	Firewall = "localhost/cjx-firewall:latest"
)

// driftHashLabel carries the hash cjx compares against to decide on a rebuild.
const driftHashLabel = "cjx.drift-hash"

// The per-agent images start with these, followed by the agent name.
const (
	AgentPrefix = "localhost/cjx-agent-"
	UserPrefix  = "localhost/cjx-user-"
)

// AgentTag names the per-agent image built from the shared base.
func AgentTag(a config.Agent) string {
	return AgentPrefix + a.Name + ":latest"
}

// UserTag names the image a run starts: the agent image with the user's own
// layer on top, or an alias of it.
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
	baseDigest, err := e.ImageDigest(ctx, Base)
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
	// 0o644: build context, container reads, world-readable is fine.
	if err := os.WriteFile(cf, []byte(containerfile), 0o644); err != nil { //nolint:gosec
		return err
	}

	label := driftHashLabel + "=" + driftHash(a, baseDigest, containerfile)
	args := e.BuildArgs(engine.Build{
		Tag: AgentTag(a), Label: label, Containerfile: cf, Context: tmp, Extra: extraArgs,
	})
	if err := e.Run(ctx, args...); err != nil {
		return fmt.Errorf("build %s: %w", AgentTag(a), err)
	}
	fmt.Printf("Built image %s\n", AgentTag(a))
	return nil
}

// driftHash hashes the agent definition, generated Containerfile, and base digest.
func driftHash(a config.Agent, baseDigest, containerfile string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "name=%s\n", a.Name)
	_, _ = fmt.Fprintf(h, "binary=%s\n", a.Binary)
	_, _ = fmt.Fprintf(h, "install=%s\n", a.Install)
	_, _ = fmt.Fprintf(h, "packages=%s\n", strings.Join(a.Packages, ","))
	h.Write([]byte("---\n"))
	h.Write([]byte(containerfile))
	h.Write([]byte("---\n"))
	_, _ = fmt.Fprintf(h, "base=%s\n", baseDigest)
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

// userDriftHash hashes the user build-context tree plus the agent image digest.
func userDriftHash(buildCtxDir, agentDigest string) (string, error) {
	h, err := hashTree(os.DirFS(buildCtxDir))
	if err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(h, "agent=%s\n", agentDigest)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashTree hashes every file below fsys with its path, in path order.
func hashTree(fsys fs.FS) (hash.Hash, error) {
	var paths []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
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

// EnsureAgent rebuilds the agent image when it is missing or has drifted and
// reports whether it did. The user layer on top is left alone; EnsureUser runs
// next and retags or rebuilds it. Removing it here would pull the image out from
// under a session that is still running on it.
func EnsureAgent(ctx context.Context, e *engine.Engine, a config.Agent) (bool, error) {
	needsBuild := !e.Exists(engine.Image, AgentTag(a))
	if !needsBuild {
		baseDigest, err := e.ImageDigest(ctx, Base)
		if err != nil {
			return false, err
		}
		want := driftHash(a, baseDigest, agentContainerfile(a))
		needsBuild = want != e.ImageLabel(ctx, AgentTag(a), driftHashLabel)
	}
	if !needsBuild {
		return false, nil
	}
	return true, BuildAgent(ctx, e, a)
}

// EnsureUser rebuilds the user layer when its build context or the agent image
// underneath it has changed.
func EnsureUser(ctx context.Context, e *engine.Engine, a config.Agent) error {
	dir, hash, err := userLayer(ctx, e, a)
	if err != nil {
		return err
	}
	if dir != "" && e.Exists(engine.Image, UserTag(a)) &&
		hash == e.ImageLabel(ctx, UserTag(a), driftHashLabel) {
		return nil
	}
	return stackUser(ctx, e, a, dir, hash)
}

// BuildUser stacks the user's own Containerfile on the agent image, or retags
// when there is nothing to stack.
func BuildUser(ctx context.Context, e *engine.Engine, a config.Agent, extraArgs ...string) error {
	dir, hash, err := userLayer(ctx, e, a)
	if err != nil {
		return err
	}
	return stackUser(ctx, e, a, dir, hash, extraArgs...)
}

// userLayer is the directory of the user's own Containerfile for a, and the
// drift hash a build of it carries. dir is "" when a has nothing to stack.
func userLayer(ctx context.Context, e *engine.Engine, a config.Agent) (dir, hash string, err error) {
	// Only mcp = true agents get the shared mcp-server layer; others alias the agent image.
	if !a.Mcp {
		return "", "", nil
	}
	userCF := config.Path("mcp-server", "Containerfile")
	if _, err := os.Stat(userCF); errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	} else if err != nil {
		return "", "", err
	}
	agentDigest, err := e.ImageDigest(ctx, AgentTag(a))
	if err != nil {
		return "", "", err
	}
	dir = filepath.Dir(userCF)
	hash, err = userDriftHash(dir, agentDigest)
	return dir, hash, err
}

// Install runs with HOME=/opt/cjx/stash so it survives the home-volume overlay.
func agentContainerfile(a config.Agent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n\n", Base)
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
	// Final USER agent: avoids root leak for packages-only agents.
	b.WriteString("USER agent\n")
	return b.String()
}

// stackUser builds the user layer from dir with hash as its label, or retags the
// agent image when dir is "".
func stackUser(
	ctx context.Context, e *engine.Engine, a config.Agent, dir, hash string, extraArgs ...string,
) error {
	if dir == "" {
		if err := e.Run(ctx, "tag", AgentTag(a), UserTag(a)); err != nil {
			return fmt.Errorf("tag %s: %w", UserTag(a), err)
		}
		return nil
	}
	tmp, err := os.MkdirTemp("", "cjx-build-user-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := os.CopyFS(tmp, os.DirFS(dir)); err != nil {
		return err
	}
	userContent, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
	if err != nil {
		return err
	}
	wrapped := filepath.Join(tmp, "Containerfile.cjx")
	body := []byte(wrapUserContainerfile(a, string(userContent)))
	// 0o644: build context, world-readable is fine.
	if err := os.WriteFile(wrapped, body, 0o644); err != nil { //nolint:gosec
		return err
	}

	args := e.BuildArgs(engine.Build{
		Tag:           UserTag(a),
		Label:         driftHashLabel + "=" + hash,
		Containerfile: wrapped,
		Context:       tmp,
		Extra:         extraArgs,
	})
	if err := e.Run(ctx, args...); err != nil {
		return fmt.Errorf("build %s: %w", UserTag(a), err)
	}
	return nil
}

// wrapUserContainerfile prepends FROM <agent-image> and drops any FROM the user wrote.
func wrapUserContainerfile(a config.Agent, userContent string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", AgentTag(a))
	for _, line := range strings.Split(userContent, "\n") {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "FROM ") {
			continue
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// Scoped by the drift-hash label so only cjx's own orphans are removed.
func pruneDanglingArgs() []string {
	return []string{"image", "prune", "-f", "--filter", "label=" + driftHashLabel}
}

// PruneDangling reclaims the dangling images a rebuild or retag leaves behind
// and prints the space freed. Best-effort: a failure only warns.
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
