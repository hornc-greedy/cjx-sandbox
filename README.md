# cjx-sandbox

[![CI](https://github.com/hornc-greedy/cjx-sandbox/actions/workflows/ci.yml/badge.svg)](https://github.com/hornc-greedy/cjx-sandbox/actions/workflows/ci.yml)
[![latest release](https://img.shields.io/github/v/release/hornc-greedy/cjx-sandbox)](https://github.com/hornc-greedy/cjx-sandbox/releases/latest)
![go version](https://img.shields.io/badge/go-1.27%2B-blue)
[![license](https://img.shields.io/github/license/hornc-greedy/cjx-sandbox)](LICENSE)

`cjx` runs a coding agent - Claude Code, OpenAI Codex, pi.dev or OpenCode - inside a rootless Podman sandbox. The agent can read your project, write only when you say so, and reach the internet only on hosts you have allow-listed.

**[Documentation](#documentation)** · **[Releases](https://github.com/hornc-greedy/cjx-sandbox/releases)** · **[Contributing](CONTRIBUTING.md)**

```
$ cjx
┃ cjx
┃ > run        Start the sandbox and run a coding agent
┃   status     Show sandbox image, volume, and session status
┃   clone      List or remove the clones that run --clone works in
┃   config     View and edit the files under ~/.config/cjx
┃   update     Pull base images and rebuild the sandbox images
┃   prune      Remove dead sessions and images, offer to remove volumes no agent or project needs
┃   export     Write an agent's home volume to an archive
┃   import     Restore an agent's home volume from an archive
┃   uninstall  Remove the sandbox images, sessions, and (optionally) your saved agent data
┃   install    Copy the cjx binary into ~/.local/bin
┃   Quit

↑ up • ↓ down • ← back • / filter • enter submit

┃ Select an agent
┃ > claude: Claude Code
┃   pi.dev: pi.dev
┃   codex: OpenAI Codex
┃   opencode: OpenCode

┃ run options
┃ space answers the line under the cursor · enter runs run
┃ > [ ] --add-dir      Mount an extra host directory into the sandbox at the same path (repeatable)
┃   [ ] --clone        Work in a Git clone of the project instead of mounting it
┃   [ ] --no-firewall  Drop the allowlist and allow unrestricted network access
┃   [x] --rw           Mount the project directory read-write (default: read-only)
┃   [ ] --select       Re-prompt for agent and mode, ignoring the saved selection
┃   [ ] --shell        Start an interactive bash shell instead of the agent
┃   [ ] --vm           Run the agent in a microVM with its own kernel (podman with crun-krun)

Starting agent...
```

## Security model

LLM-driven agents read your prompt, your repo, and the web - and then act on what they think you wanted. cjx puts a hard boundary between that "act" step and your laptop:

- **Project read-only by default.** The agent can read your code, but cannot rewrite a file unless you pass `--rw`. With `--clone` your project is not mounted at all, and the agent commits to a [clone](docs/clone.md) you fetch from.
- **Allow-listed network.** All outbound HTTPS traffic goes through an in-network [Squid](http://www.squid-cache.org/) proxy. Any host that isn't on the allowlist is rejected.
- **No host privileges.** Container runs unprivileged, dropped capabilities, read-only rootfs, capped CPU / memory / PIDs. The daemonless rootless Podman runtime itself has no privileges either.
- **Credentials stay outside.** A mode with a [credential](docs/customize.md#add-a-credential), such as the built-in Claude Code token mode, gives the agent only the placeholder `proxy-managed`. Squid adds the stored value on the way to the API host, so the agent can use the token but never read it. HTTP Basic logins from [`~/.config/cjx/netrc`](docs/customize.md#sign-in-to-hosts-with-a-netrc-file) work the same way for every agent.
- **Persistence is opt-in and explicit.** Agent home (OAuth tokens, history, caches) lives in a named container volume, not on your real filesystem.
- **`.env` and `secrets/` denied at the Claude layer.** Every `cjx-user-<agent>` image ships a Claude Code managed-settings policy (`/etc/claude-code/managed-settings.json`) that blocks Claude Code's file tools from reading `.env`, `.env.*` and `secrets/**`, so credentials don't leak into the agent's context even when project read access is granted. The same policy runs every shell command of Claude Code in its [sandbox](https://code.claude.com/docs/en/sandboxing). There a script can't read those files at the top of the project either, and it writes only to the project, the `--add-dir` directories, its temp directory and the caches in `~/.cache`, `~/.npm` and `~/go`. The policy is Claude Code's own - codex has no read-deny to set, so it reads what the mount gives it.

| Boundary | Container (default) | `cjx run --vm` |
|---|---|---|
| Kernel | Shared with the host (on macOS, with the Podman machine) | A guest kernel of its own in a [libkrun](https://github.com/containers/libkrun) microVM |
| Project | Read-only unless `--rw`, not mounted with `--clone` | Read-only unless `--rw`, not mounted with `--clone` |
| Network | Squid allowlist, port 443 only | Squid allowlist, port 443 only |
| Privileges | No capabilities, read-only root, capped CPU / memory / PIDs | The same, inside the VM |
| Credentials | Placeholder in the agent, value added by Squid | Placeholder in the agent, value added by Squid |
| Engine | Podman | Podman with `crun-krun` |

As a container it's a *practical* boundary, not a defence against a kernel exploit. [MicroVM](docs/engines.md#microvm) covers what `--vm` needs.

## Quick start

### 1. Install Podman

cjx drives [Podman 4+](https://podman.io/docs/installation) rootless.

- **Linux:** `sudo dnf install podman` / `sudo pacman -S podman` / `sudo apt install podman`
- **macOS (Apple Silicon):** `brew install podman`, then `podman machine init && podman machine start`
- **Windows:** Native Windows is not supported. cjx is untested on WSL2 but should work in theory: install podman inside the WSL distribution and keep project files inside the WSL filesystem rather than under `/mnt/c/...` for usable bind-mount performance. Reports welcome.

Verify with `podman info` - it should print without errors.

### 2. Install cjx

**Option A - pre-built binary.** Grab the latest tarball from the [releases page](https://github.com/hornc-greedy/cjx-sandbox/releases) (`cjx-installer-linux-amd64.tar.gz` or `cjx-installer-darwin-arm64.tar.gz`), then:

```bash
tar -xzf cjx-installer-linux-amd64.tar.gz
./cjx install
```

**Option B - build from source** (needs Go 1.27+):

```bash
git clone https://github.com/hornc-greedy/cjx-sandbox.git
cd cjx-sandbox
go build -o cjx ./cmd/cjx
./cjx install
```

This copies the binary to `~/.local/bin/cjx`. Images are built on the first `cjx run`.

`cjx install` prints the line below when `~/.local/bin` is not on your `PATH`. Add it to `~/.bashrc` or `~/.zshrc`:

```bash
export PATH="$HOME/.local/bin:$PATH"   # also append to ~/.bashrc or ~/.zshrc
```

### 3. Run an agent

```bash
cd ~/code/my-project
cjx run
```

cjx asks which agent to start, then brings it up. The answer is remembered, so
the next `cjx run` goes straight in, and `--select` brings the question back when
you want to switch. Running `cjx` with no arguments opens a menu that does the
same thing - see [Commands](#commands).

The variables that name your terminal, such as `TERM_PROGRAM` and `COLORTERM`,
reach the sandbox, so an agent uses its colors and clickable links as it would
outside. Nothing else from your shell reaches a built-in agent.

### 4. Sign the agent in, once

Each agent signs in on its own first start, and the login lands in that mode's
home volume - every later run starts signed in. Claude Code opens Anthropic's
browser OAuth by itself. pi.dev and codex cannot take a browser callback inside
the sandbox. [Signing in](docs/sign-in.md) walks through both.

Every agent also has a mode *Local models* that talks to Ollama or LM Studio on
your machine and needs no sign-in. The servers stay bound to 127.0.0.1, see
[Reach local model servers](docs/customize.md#reach-local-model-servers).

## Common run flags

[`settings.toml`](docs/customize.md#set-defaults-for-every-run) can turn switches such as `--vm` and `--clone` on for every run, and `--vm=false` turns one off again.

| Flag | What it does |
|---|---|
| `--rw` | Mount your project read-write so the agent can edit files |
| `--clone` | Let the agent commit to a Git clone of your project instead of mounting it, see [Working in a clone](docs/clone.md) |
| `--branch NAME` | With `--clone`, work on the branch `NAME` in a worktree of its own, for a second session in the same project |
| `--shell` | Drop into bash inside the sandbox (handy to inspect the home volume) |
| `--no-firewall` | Drop the allowlist so the agent reaches any host. Squid still adds credentials, and cjx asks you to confirm first |
| `--vm` | Run the agent in a microVM with a kernel of its own; needs Podman with `crun-krun`, see [MicroVM](docs/engines.md#microvm) |
| `--cpus N`, `--memory SIZE`, `--pids-limit N` | Set the agent's CPUs, memory and processes for this run. With `--vm`, `--cpus` and `--memory` size the VM |
| `--shm-size SIZE`, `--tmp-size SIZE` | Set the size of `/dev/shm` and `/tmp` for this run |
| `--select` | Re-prompt for agent and mode instead of reusing your last selection |
| `--add-dir PATH` | Mount an extra host directory into the sandbox at the same path (repeatable), read-only unless `--rw` is set. For Claude it is also passed through as `--add-dir` so the agent works with it |

## Commands

Run `cjx` with no arguments on a terminal and it opens a menu. Pick a command,
tick its flags with space and run it with Enter. `run` asks for the agent first.
Redirected or in CI, `cjx` prints the command list instead.

| Command | When to use it |
|---|---|
| `cjx install` | Once - copies the binary to `~/.local/bin/cjx` and says so if that directory is not on your `PATH`. Images build lazily on first `cjx run`. |
| `cjx run [agent]` | Each time you want to start the agent. |
| `cjx update` | To pull newer base/firewall images and `--no-cache` rebuild your tools, the MCP layer when an agent you have built uses it, and every agent you have built. |
| `cjx clone ls` | List the clones of `--clone` with their project, status and the branches not fetched yet. |
| `cjx clone rm [name...]` | Remove clones and their remotes, asking first when work is not fetched yet. |
| `cjx prune` | Remove the containers, network and state of sessions whose cjx process is gone, remove per-agent images no agent maps to any more, then offer to remove home volumes nothing maps to either and clones whose project is gone. |
| `cjx status` | Show whether base/tools/MCP/firewall/per-agent images exist, list home-volumes and running sessions. |
| `cjx config` | Interactive menu for the allowlist, MCP servers and stored credentials, plus a view of the configuration cjx would load. |
| `cjx export [volume]` | Write one agent home volume to a `.tar.gz` archive; with no argument it asks which volume. |
| `cjx import [archive]` | Restore a home volume from such an archive, asking first when the volume is already there. |
| `cjx uninstall` | First lets you tick which of cache-dir / volumes / clones / config to delete as well, then removes session containers, networks, images, the remotes of the clones and `~/.local/bin/cjx`. |

## Documentation

| Page | What it covers |
|---|---|
| [Signing in](docs/sign-in.md) | First login for Claude Code, pi.dev, codex and OpenCode, and their local model modes |
| [Working in a clone](docs/clone.md) | Letting the agent commit to a clone, fetching its work, parallel sessions, managing the clones |
| [Volumes, archives and the microVM](docs/engines.md) | Home volumes, moving logins between machines, the microVM |
| [Customize](docs/customize.md) | Defaults for every run, your own agents and modes, credentials, netrc logins, local model servers, the allowlist, MCP servers |
| [Update and uninstall](docs/update-and-uninstall.md) | Rebuilding images, removing cjx |
| [Troubleshooting](docs/troubleshooting.md) | Error messages and what to do about them |
| [CONTRIBUTING.md](CONTRIBUTING.md) | How cjx works inside and how to work on it |

## Contributing

Bug reports and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md)
covers the build, the tests, the commit format the release depends on, and how cjx
is put together.

## License

Apache License 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE).
