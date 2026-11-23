// Package engine drives the container runtime cjx builds and runs on.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hornc-greedy/cjx-sandbox/internal/ui"
)

// An Engine drives Podman, the runtime cjx builds and runs on.
type Engine struct{}

// New returns the engine.
func New() *Engine { return &Engine{} }

// bin is the Podman CLI, which the tests replace on PATH with a fake.
const bin = "podman"

// identity maps whatever host user runs cjx onto the container user 1000.
var identity = []string{"--userns", "keep-id:uid=1000,gid=1000"}

// An Object is a kind of thing an engine keeps, spelled as its CLI expects it.
type Object string

// The object kinds cjx asks about.
const (
	Image     Object = "image"
	Volume    Object = "volume"
	Network   Object = "network"
	Container Object = "container"
)

// DefaultNetwork is the network with a route off the host.
func (e *Engine) DefaultNetwork() string { return "podman" }

// PullNewer is the build flag that asks for a fresher base image.
func (e *Engine) PullNewer() string { return "--pull=newer" }

// SecurityArgs are the flags that hold the sandbox shut. They apply to every
// container cjx starts, the firewall included.
func (e *Engine) SecurityArgs() []string {
	return []string{"--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only"}
}

// IdentityArgs map the invoking host user onto the container user, so the agent
// reads and writes the bind-mounted project as that user.
func (e *Engine) IdentityArgs() []string { return identity }

// PublishedPort is the host port a container's TCP port is published on.
func (e *Engine) PublishedPort(ctx context.Context, container string, port int) (int, error) {
	out, err := exec.CommandContext(ctx, bin,
		"port", container, strconv.Itoa(port)+"/tcp").Output()
	if err != nil {
		return 0, fmt.Errorf("published port of %s: %w", container, err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	_, hostPort, err := net.SplitHostPort(line)
	if err != nil {
		return 0, fmt.Errorf("published port of %s: %w", container, err)
	}
	return strconv.Atoi(hostPort)
}

// VMArgs hand the container to libkrun, a microVM with a kernel of its own and
// cpus vCPUs. crun sizes its memory from --memory. With ownNetwork the VM gets a
// network interface through passt and a loopback of its own. Without it libkrun
// relays the guest's sockets to the container's network, where 127.0.0.1 is the
// container's and a listener on port 0 cannot be reached.
//
// The runtime krun is crun with its libkrun handler always on, so a host
// without libkrun fails the run. The annotation run.oci.handler would let a
// runtime without that handler start a plain container instead.
func (e *Engine) VMArgs(cpus int, ownNetwork bool) []string {
	args := []string{
		"--runtime=krun",
		"--annotation", "krun.cpus=" + strconv.Itoa(cpus),
	}
	if ownNetwork {
		args = append(args, "--annotation", "krun.use_passt=1")
	}
	return args
}

// BindMount returns the -v value for a host path only this container uses. mode
// is "ro" or "rw".
func (e *Engine) BindMount(hostPath, containerPath, mode string) string {
	return hostPath + ":" + containerPath + ":" + mode + ",Z"
}

// SharedBindMount is BindMount for a path more than one container may relabel.
// A private label would take it away from whichever container mounted it first.
func (e *Engine) SharedBindMount(hostPath, containerPath, mode string) string {
	return hostPath + ":" + containerPath + ":" + mode + ",z"
}

// NetworkCreateArgs returns the arguments that create a session network. A sealed one has no route off the
// host and as little name resolution as the runtime lets cjx take away.
func (e *Engine) NetworkCreateArgs(name string, sealed bool) []string {
	args := []string{"network", "create"}
	if sealed {
		// --disable-dns so the agent cannot resolve its way past the proxy.
		args = append(args, "--internal", "--disable-dns")
	}
	return append(args, name)
}

// NetworkSubnets lists the subnets of a network in CIDR form.
func (e *Engine) NetworkSubnets(ctx context.Context, name string) ([]string, error) {
	out, err := exec.CommandContext(ctx, bin,
		"network", "inspect", "--format", "{{range .Subnets}}{{.Subnet}} {{end}}", name).Output()
	if err != nil {
		return nil, fmt.Errorf("inspect network %s: %w", name, err)
	}
	subnets := strings.Fields(string(out))
	if len(subnets) == 0 {
		return nil, fmt.Errorf("network %s has no subnet", name)
	}
	return subnets, nil
}

// NoProxyInjectArgs stop the runtime from adding proxy variables of its own.
// cjx sets them itself, to the session's Squid.
func (e *Engine) NoProxyInjectArgs() []string { return []string{"--http-proxy=false"} }

// ProxyArgs name the proxy variables of the container.
func (e *Engine) ProxyArgs() []string {
	// Everything beyond localhost goes through Squid.
	return []string{"-e", "HTTP_PROXY", "-e", "HTTPS_PROXY", "-e", "NO_PROXY=localhost,127.0.0.1"}
}

// ProxyEnv points the variables ProxyArgs names at url. They reach the
// container through the engine's own environment, so a proxy password never
// shows on a command line other users can read.
func ProxyEnv(url string) []string {
	return []string{"HTTP_PROXY=" + url, "HTTPS_PROXY=" + url}
}

// A Build describes one image build. Every field but Context and Tag may be
// empty.
type Build struct {
	Tag           string   // name:tag the result is stored under
	Label         string   // one "key=value" OCI label, omitted when empty
	Containerfile string   // build file, always named because it is not called Dockerfile
	Context       string   // directory the build reads from
	Extra         []string // caller flags such as --no-cache
}

// BuildArgs assembles a build invocation.
func (e *Engine) BuildArgs(b Build) []string {
	args := make([]string, 0, 12+len(b.Extra))
	args = append(args, "build")
	// --format docker keeps a Containerfile's SHELL (pipefail), which OCI drops.
	// --http-proxy=false stops podman injecting its machine config into builds.
	args = append(args, "--format", "docker", "--http-proxy=false")
	if b.Label != "" {
		args = append(args, "--label", b.Label)
	}
	args = append(args, b.Extra...)
	args = append(args, "-t", b.Tag)
	if b.Containerfile != "" {
		args = append(args, "-f", b.Containerfile)
	}
	return append(args, b.Context)
}

// Ready reports whether cjx can drive the engine right now.
func (e *Engine) Ready(ctx context.Context) error {
	if _, err := exec.LookPath(bin); err != nil {
		return fmt.Errorf("%s not found in PATH; install from https://podman.io", bin)
	}
	return e.machineReady(ctx)
}

// machineReady refuses a macOS setup whose VM is stopped, which would otherwise
// fail later with a raw runtime error. It then syncs the VM clock.
func (e *Engine) machineReady(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	out, err := exec.CommandContext(ctx, bin, "machine", "list", "--format", "json").Output()
	if err != nil {
		return nil //nolint:nilerr // a runtime without machines is not a broken one
	}
	machines, err := runningMachine(out)
	if err != nil {
		return err
	}
	// No machine at all means a runtime that is not machine-backed here, such as
	// a remote CONTAINER_HOST.
	if machines.any && machines.running == "" {
		return errors.New("no podman machine is running; start it with: podman machine start")
	}
	if machines.running != "" {
		e.syncMachineTime(ctx, machines.running)
	}
	return nil
}

// A machineList tells whether podman has machines and which one runs.
type machineList struct {
	any     bool
	running string // the name of the running machine, empty when none runs
}

// runningMachine reads podman machine list --format json. Only the JSON form
// gives the plain name, the template form marks the default machine with a *.
func runningMachine(out []byte) (machineList, error) {
	var machines []struct {
		Name    string
		Running bool
	}
	if err := json.Unmarshal(out, &machines); err != nil {
		return machineList{}, fmt.Errorf("read podman machine list: %w", err)
	}
	list := machineList{any: len(machines) > 0}
	for _, m := range machines {
		if m.Running {
			list.running = m.Name
		}
	}
	return list, nil
}

// Run streams the engine's output to the terminal. Cancelling ctx kills it.
func (e *Engine) Run(ctx context.Context, args ...string) error {
	c := exec.CommandContext(ctx, bin, args...)
	c.WaitDelay = 5 * time.Second
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// RunInteractive runs a container attached to this terminal and returns when it
// exits. env adds KEY=value pairs to the engine's environment. WaitDelay bounds
// how long an unresponsive container keeps cjx alive after ctx is cancelled.
func (e *Engine) RunInteractive(ctx context.Context, env []string, args ...string) error {
	c := exec.CommandContext(ctx, bin, args...)
	c.Env = append(os.Environ(), env...)
	c.WaitDelay = 5 * time.Second
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// ImageLabel returns one OCI label of an image, "" if either is missing.
func (e *Engine) ImageLabel(ctx context.Context, image, label string) string {
	out, err := exec.CommandContext(ctx, bin, "image", "inspect",
		"--format", "{{index .Config.Labels "+strconv.Quote(label)+"}}", image).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Output runs the engine and returns its stdout and stderr merged.
func (e *Engine) Output(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, bin, args...).CombinedOutput()
}

// Exists reports whether the named image, volume, network or container is there.
func (e *Engine) Exists(kind Object, name string) bool {
	return exec.Command(bin, string(kind), "exists", name).Run() == nil
}

// Remove deletes a resource if it is there. A failure only warns, because
// removal is always part of a larger cleanup.
func (e *Engine) Remove(kind Object, name string) {
	if !e.Exists(kind, name) {
		return
	}
	out, err := exec.Command(bin, e.removeArgs(kind, name)...).CombinedOutput()
	if err != nil {
		ui.Warnf("warning: remove %s %s: %v\n%s", kind, name, err, out)
	}
}

// RunDetached starts a container in the background under name and attaches it to
// every network given, replacing a container of that name that is already there.
// args carry the rest of the invocation and end with the image. secrets are
// KEY=value pairs the container gets through the engine's own environment, so
// their values never show on a command line other users can read.
func (e *Engine) RunDetached(
	ctx context.Context, name string, networks, args, secrets []string,
) error {
	env := make([]string, 0, 2*len(secrets)+len(args))
	for _, kv := range secrets {
		key, _, _ := strings.Cut(kv, "=")
		env = append(env, "-e", key)
	}
	c := exec.CommandContext(ctx, bin, e.detachedArgs(name, networks, append(env, args...))...)
	c.Env = append(os.Environ(), secrets...)
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	return nil
}

func (e *Engine) detachedArgs(name string, networks, args []string) []string {
	full := make([]string, 0, 6+2*len(networks)+len(args))
	full = append(full, "run", "-d")
	full = append(full, "--replace")
	full = append(full, "--name", name)
	for _, n := range networks {
		full = append(full, "--network", n)
	}
	return append(full, args...)
}

// Logs returns the last n lines a container wrote, stdout and stderr merged.
// On a failure it returns whatever was read.
func (e *Engine) Logs(ctx context.Context, name string, n int) []byte {
	out, _ := exec.CommandContext(ctx, bin,
		"logs", "--tail", strconv.Itoa(n), name).CombinedOutput()
	return out
}

// IsRunning reports whether a container of that name is up right now.
func (e *Engine) IsRunning(name string) bool {
	out, err := exec.Command(bin, "ps", "-q",
		"--filter", "name="+name, "--filter", "status=running").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

func (e *Engine) removeArgs(kind Object, name string) []string {
	args := []string{string(kind), "rm"}
	if kind == Container {
		args = append(args, "-f")
		args = append(args, "-t", "1")
	}
	return append(args, name)
}

// Names lists the objects of one kind whose name starts with prefix. It lists
// containers whether or not they are running.
func (e *Engine) Names(kind Object, prefix string) []string {
	return e.namesFrom(listArgs(kind), prefix)
}

// ImageSizes reports the on-disk size of every image, keyed by tag.
func (e *Engine) ImageSizes() map[string]string {
	out, err := exec.Command(bin, "image", "ls",
		"--format", "{{.Repository}}:{{.Tag}}\t{{.Size}}").Output()
	if err != nil {
		return nil
	}
	sizes := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, size, ok := strings.Cut(line, "\t")
		if ok {
			sizes[name] = size
		}
	}
	return sizes
}

// RunningContainers lists only the containers that are up.
func (e *Engine) RunningContainers(prefix string) []string {
	return e.namesFrom([]string{"ps", "--format", "{{.Names}}"}, prefix)
}

func (e *Engine) namesFrom(listArgs []string, prefix string) []string {
	out, err := exec.Command(bin, listArgs...).Output()
	if err != nil {
		return nil
	}
	var names []string
	for _, n := range strings.Fields(string(out)) {
		if strings.HasPrefix(n, prefix) {
			names = append(names, n)
		}
	}
	return names
}

// listArgs holds the listing for each kind.
func listArgs(kind Object) []string {
	switch kind {
	case Image:
		return []string{"image", "ls", "--format", "{{.Repository}}:{{.Tag}}"}
	case Volume:
		return []string{"volume", "ls", "--format", "{{.Name}}"}
	case Network:
		return []string{"network", "ls", "--format", "{{.Name}}"}
	case Container:
		return []string{"ps", "-a", "--format", "{{.Names}}"}
	}
	return nil
}

// syncMachineTime sets the clock of the macOS VM name to the host's. A
// suspended VM drifts, and TLS in the container then fails with a certificate
// that is not yet valid. podman machine ssh without a name goes to
// podman-machine-default, whatever runs.
func (e *Engine) syncMachineTime(ctx context.Context, name string) {
	if runtime.GOOS != "darwin" {
		return
	}
	timed, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	epoch := strconv.FormatInt(time.Now().Unix(), 10)
	cmd := exec.CommandContext(timed, bin, "machine", "ssh", name, "sudo", "date", "-s", "@"+epoch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		ui.Warnf("warning: could not sync podman machine clock: %v\n%s", err, out)
	}
}

// ImageDigest returns the content-addressable id of an image.
func (e *Engine) ImageDigest(ctx context.Context, name string) (string, error) {
	out, err := exec.CommandContext(ctx, bin, "image", "inspect",
		"--format", "{{.Id}}", name).Output()
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", name, err)
	}
	digest := strings.TrimSpace(string(out))
	if digest == "" {
		return "", fmt.Errorf("inspect %s: empty digest", name)
	}
	return digest, nil
}

// InspectIP returns the container's IPv4 on the given network.
func (e *Engine) InspectIP(ctx context.Context, container, network string) (string, error) {
	tmpl := "{{(index .NetworkSettings.Networks " + strconv.Quote(network) + ").IPAddress}}"
	out, err := exec.CommandContext(ctx, bin, "inspect", "--format", tmpl, container).Output()
	if err != nil {
		return "", fmt.Errorf("inspect the IP of %s on %s: %w", container, network, err)
	}
	ip := strings.TrimSpace(string(out))
	if ip == "" {
		return "", fmt.Errorf("no IP for %s on %s", container, network)
	}
	return ip, nil
}
