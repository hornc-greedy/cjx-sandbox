# Customize

Everything user-facing lives in `~/.config/cjx/`:

```
~/.config/cjx/
|-- agents.local.toml       Optional: agents of your own, or more modes for a built-in one
|-- allowlist               Extra firewall hostnames beyond the agent defaults
|-- ca/                     The firewall's CA, made the first time a mode uses a credential
|-- credentials/            Stored credentials, where no system keyring answers
|-- netrc                   Optional: HTTP Basic logins for hosts, for every agent
|-- settings.toml           Optional: what every run defaults to, such as --vm and the limits
|-- tools/
|   \-- Containerfile       Optional: container layer with tools for every agent
\-- mcp-server/             Applied to agents with mcp = true
    |-- mcp.json            Optional: MCP servers (tools your agent can use)
    \-- Containerfile       Optional: extra container layer for those tools
```

`cjx config` edits the allowlist and `mcp.json` for you and validates what you type. A hostname with a port, a duplicate, or one that overlaps an entry Squid would see in the same session - your own or an agent built-in - is rejected before Squid ever sees it. `agents.local.toml` and the two `Containerfile`s stay hand-edited files.

cjx never overwrites these without asking. The agents themselves are built into cjx, so every release brings its changes along. `agents.local.toml` only adds to them. An `[[agent]]` with a new name is added whole, and for a built-in agent it takes `[[agent.mode]]` blocks only. The built-in modes stay as they are, so a mode of your own needs a name of its own and a home volume of its own. Install, hosts and limits of a built-in agent stay with the release, so an old copy of them can never hold back a fix.

## Set defaults for every run

`~/.config/cjx/settings.toml` sets what `cjx run` does when you pass no flag for
it. Every key is optional:

```toml
vm = true          # start every agent in a microVM, as --vm does
clone = true       # work in a clone, as --clone does
cpus = 4           # built in: 2
memory = "8g"      # built in: 4g
pids = 1024        # built in: 512
shm_size = "1g"    # /dev/shm, built in: 512m
tmp_size = "2g"    # /tmp, built in: 512m
```

`memory`, `shm_size` and `tmp_size` take a number with `b`, `k`, `m` or `g`, as
`podman run` does. `/tmp` lives in memory and counts toward `memory`. Swap is
off, so `memory` is all the agent gets.

A flag wins over the file for one run. Turn a switch off with `=false`, such as
`cjx run --vm=false`, and set a limit with `--cpus`, `--memory`, `--pids-limit`,
`--shm-size` or `--tmp-size`. The menu of `cjx` ticks `--vm` and `--clone` when
the file turns them on.

A mode or an agent that sets `cpus`, `memory` or `pids` itself wins over the
file, and a flag wins over both. None of the built-in agents sets them.

cjx refuses the file when a key is unknown or a value would remove a limit,
such as `cpus = 0` or `pids = -1`. With `vm = true` a run fails where the
microVM cannot start, and with `clone = true` it fails outside a Git repository.
It never falls back to a weaker sandbox. `--vm=false` or `--clone=false` turns
the setting off for that run. `cjx config` shows the values under *Show
configuration*.

`enforced_plugin = "/path/to/plugin"` makes every Claude Code session run the
hooks of that plugin, read-only, and no other hooks. The path must be absolute.
With `--rw` cjx refuses a project or `--add-dir` path that holds the plugin.

## Add an agent

Add to `~/.config/cjx/agents.local.toml`. The block below is an illustrative template, not a working agent - replace the install URL and adjust env/allowlist for the real agent you want to add:

```toml
[[agent]]
name = "acme"                                               # used for image/volume names; must match [a-zA-Z0-9][a-zA-Z0-9_.-]*
display = "Acme Agent"                                      # human-readable label in the cjx run menu
binary = "acme"                                             # command run inside the container
install = "curl -fsSL https://example.invalid/install.sh | bash"  # replace with the agent's real installer
env_prefixes = ["ACME_"]                                    # host env vars with these prefixes are forwarded into the container
allow_hosts = ["api.example.invalid"]                       # firewall allowlist hosts (CONNECT-only, port 443)

  [[agent.mode]]
  name = "default"                                          # mode name (required)
  display = "Default"                                       # mode label
  volume = "acme-default"                                   # per-mode home volume (cjx-home-acme-default); required
```

The agent image is built lazily on the first `cjx run acme`. `cjx update` only rebuilds agents whose images already exist, so a never-run agent stays unbuilt until you run it.

## Add a mode to a built-in agent

Name the agent and give only its modes. The block below adds a second Claude Code login with a home volume of its own.

```toml
[[agent]]
name = "claude"

  [[agent.mode]]
  name = "Work"
  display = "Anthropic Subscription (work)"
  volume = "claude-work"
```

Keys cjx does not know are refused by name rather than ignored - a misspelled `allow_host` would otherwise leave you with a firewall that quietly blocks more than you meant.

## Add a credential

A credential is a secret the agent never holds. The agent gets the placeholder
`proxy-managed` in `env`. For the listed hosts, Squid opens the TLS connection
with a CA of its own, which the agent trusts, drops
what the agent sent in `header` and sends `format` with the stored value instead.
Every other host keeps its own certificate and gets the request untouched.

The block below adds a Claude Code mode that uses an Anthropic API key:

```toml
[[agent]]
name = "claude"

  [[agent.mode]]
  name = "Key"
  display = "Anthropic API key"
  volume = "claude-key"

    [[agent.mode.credential]]
    name = "anthropic-api-key"     # entry in the keyring or under credentials/
    env = "ANTHROPIC_API_KEY"      # variable that holds the placeholder
    hosts = ["api.anthropic.com"]  # where the value goes; joins the allowlist
    header = "x-api-key"
    format = "%s"                  # header value, %s stands for the secret
```

cjx asks for the value the first time a mode needs it and keeps it in the system
keyring, or in `~/.config/cjx/credentials/<name>` with mode 0600 where no keyring
answers. `cjx config` enters a new value or removes it. A value holds no spaces,
quotes, backslashes, percent signs or control characters. Squid adds it only to
requests inside TLS, never to plain HTTP. It refuses a git push to these hosts.
Other requests that write, such as a call to a host's REST API, still get the
credential, so give a mode only credentials it may use for everything. `hosts`
names each host exactly, because a `*.` wildcard could cover a subdomain someone
else runs, and that host would receive the secret. Programs on Node.js trust the CA through
`NODE_EXTRA_CA_CERTS`. curl, git, Python and Go read `SSL_CERT_FILE`,
`CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` or `REQUESTS_CA_BUNDLE`, which point at
`/tmp/cjx-ca-bundle.pem`, the system's CAs together with the firewall's.

## Sign in to hosts with a netrc file

`~/.config/cjx/netrc` holds HTTP Basic logins, one host each, in the format of
`~/.netrc`:

```
machine npm.example.com login me password s3cret
machine git.example.com login build password other
```

For every agent and mode, Squid adds `Authorization: Basic` with the login on
the way to its host, and the agent sees neither the user nor the password. Each
host joins the allowlist. `machine *.example.com` sends the login to example.com
and every host below it, so name a whole domain only where every host under it
is yours. A password holds no spaces. cjx warns when other users can read the
file, so give it mode 0600.

## Reach local model servers

A mode with `local_ports` reaches model servers on your machine, such as Ollama
on 11434 or LM Studio on 1234, while they stay bound to 127.0.0.1. The block below
adds such a mode to OpenCode:

```toml
[[agent]]
name = "opencode"

  [[agent.mode]]
  name = "MyLocal"
  display = "My local models"
  volume = "opencode-mylocal"
  local_ports = [11434]
```

The agent then has no network of its own. Podman's pasta network mode forwards
only these ports and Squid's port from the agent's loopback to yours, and every
other request still goes through Squid and the allowlist. On macOS, Squid passes
the ports on to your Mac through the Podman machine. In both cases the agent finds
each server at 127.0.0.1 on its usual port.

Squid's port sits on your loopback too, so the agent signs in to it with a
password cjx makes for each session. Under `--no-firewall` the agent also reaches
the internet directly and resolves names. The mode needs pasta 2026_01_20 or newer. Like any program on your machine, the agent can use
the whole API of the model server.

## Set variables and arguments for a mode

`env` gives the agent variables in one mode, and `args` puts arguments after its
command. The block below points Claude Code at a local Ollama, with the variables
Ollama's docs name:

```toml
[[agent]]
name = "claude"

  [[agent.mode]]
  name = "MyOllama"
  volume = "claude-myollama"
  local_ports = [11434]
  env = { ANTHROPIC_BASE_URL = "http://localhost:11434", ANTHROPIC_AUTH_TOKEN = "ollama", ANTHROPIC_API_KEY = "" }
```

For codex the same works with `args = ["-c", "model_provider=ollama"]`. A
variable a credential fills with its placeholder keeps the placeholder.

`host_env` names variables your own environment may set instead. When one of
them is set where you start cjx, the agent gets that value in place of the one in
`env`, and otherwise the value in `env`.

`model_flag` hands the agent a model from the server on the mode's first local
port. On the first run cjx lists the models the server offers, the same list
`ollama list` shows, and puts the one you pick after the flag, such as
`model_flag = "--model"` for Claude Code. Later runs take the saved model, and
`cjx run --select` asks again.

## Extend the allowlist

Built-in hosts of the selected agent are merged in automatically. The `allowlist` file is for extras you actually need. Most setups need just the npm registry so `npx`-launched MCP servers can fetch their packages:

```
registry.npmjs.org
```

`*.example.com` matches subdomains and the apex. The firewall accepts `CONNECT` on port 443 only - no plain HTTP, no other ports.

## Add tools for every agent

Put a `Containerfile` into `~/.config/cjx/tools/` to give every agent compilers,
linters and other tools. cjx builds it once, below all agents. It builds it again
when a file there changes, when a new cjx brings another base image, and on
`cjx update`. `examples/tools/` holds one with Go, Python, TypeScript, Java,
Kotlin and Rust.

Install to `/usr/local` or `/opt` and link what should be on `PATH` into
`/usr/local/bin`. A home volume in use hides what the image has below `/home/agent`.
cjx puts its own `FROM` line first and drops every line that starts with `FROM`,
so the file has one stage, and other images come in with `COPY --from=`.

Java does not read `HTTPS_PROXY`, so Maven and Gradle download nothing in the
sandbox unless you configure the proxy for them.

## Add MCP servers

[MCP servers](https://modelcontextprotocol.io/) are tools your agent can call (file readers, browsers, shell wrappers ...). Drop a `mcp.json` into `~/.config/cjx/mcp-server/`:

```json
{
  "mcpServers": {
    "playwright": {
      "command": "npx",
      "args": ["@playwright/mcp", "--headless"]
    }
  }
}
```

The `mcp-server/` layer is opt-in per agent: set `mcp = true` on an agent (the built-in `claude` already does). Agents without it, such as pi.dev and codex, skip the layer entirely, so it's never built for them. The agents that use it share one build, which lies below the agent, so its `Containerfile` cannot run the agent. For Claude Code the entrypoint adds the servers in `mcp.json` to `~/.claude.json` on every `cjx run` through `claude mcp add-json` (idempotent, preserves OAuth credentials). Another agent with `mcp = true` gets the container layer only. For browser-based MCP servers, also drop a `Containerfile` next to it that installs the runtime - see `examples/mcp-server/` for a ready-made Playwright + Chrome-DevTools setup. Copy both files into your `~/.config/cjx/mcp-server/` and run `cjx update`.
