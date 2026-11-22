# Contributing to cjx

Bug reports and pull requests are welcome. This page covers how to report a bug,
how to build and test cjx, what a pull request needs, and how cjx is put together.
Using cjx is covered in the [README](README.md) and under [docs/](docs/).

## Reporting a bug

Open an [issue](https://github.com/hornc-greedy/cjx-sandbox/issues) with:

- the output of `cjx --version`
- the engine and its version (`podman version` or `docker version`)
- your operating system
- the command you ran and its complete output

## Development

You need Go in the version `go.mod` names, Podman or Docker to try a change, and
pre-commit.

```bash
go build -o cjx ./cmd/cjx
go vet ./...
go test ./...
```

CI also vets the macOS build with `GOOS=darwin GOARCH=arm64 go vet ./...` and
checks for known vulnerabilities with `go tool govulncheck ./...`. It lints the
Containerfiles with hadolint (`.hadolint.yaml`).

Lint and file hygiene run as [pre-commit](https://pre-commit.com) hooks: `golangci-lint` (it reads `.golangci.yml`), shellcheck on the container scripts, gitleaks, and the YAML/JSON/TOML and whitespace checks. CI runs the same set as its own `pre-commit` job; run `pre-commit install` once after cloning to get them on each commit instead of in CI.

## Pull requests

- **One concern per commit.** The header follows
  [Conventional Commits](https://www.conventionalcommits.org/) (`type: description`).
  The release reads it, so the type decides the next version.
- **Tests with the change.** A change in behaviour comes with a test that fails
  without it.
- **Docs with the change.** A new flag, command or setting is documented in the
  same pull request, in the README or under `docs/`.
- **CI passes.** CI runs the pre-commit hooks and the checks above.

## Releases

A release starts from the Release workflow in the Actions tab. After the CI passes, [svu](https://github.com/caarlos0/svu) takes the next version from the commits since the last tag (`fix` raises the patch, `feat` the minor, `!` the major version), tags `main` with it, and GoReleaser publishes the archives on the GitHub releases page. A tag `v*` pushed by hand releases that version instead.

Dependabot proposes updates to the Go modules, the GitHub Actions and the pre-commit hooks every weekday.

## Source layout

```
cmd/cjx/            one file per command (main, install, run, config, migrate, export, import, update, prune, status, uninstall) plus menu.go, the menu bare `cjx` opens, and sandbox.go, which assembles the agent container invocation
internal/config/    paths, built-in and local agents, allowlist, remembered selection
internal/engine/    the container runtime cjx drives
internal/image/     the four image layers and their drift hashes
internal/firewall/  per-session Squid and its config, network, allowlist file, CA
internal/credential/ stored credentials, in the system keyring or a file
internal/ui/        terminal output and prompts
container/          container.go (//go:embed), Containerfile, entrypoint.sh, managed-settings.json, default-agents.toml, firewall/{Containerfile,entrypoint.sh}
examples/           Drop-in user-config samples (mcp-server/Containerfile + mcp.json)
docs/               user documentation the README links to
```

`container` holds only `//go:embed` declarations; everything under `internal/` is
private to this module by the Go toolchain's own rule.

## How it works

### Image layering

Four image kinds, all `localhost/`-tagged (no registry pull):

| Image | Built from | Rebuild trigger |
|---|---|---|
| `cjx-base:latest` | `container/Containerfile` - Debian + bubblewrap/curl/fd/git/jq/less/ripgrep + Node.js 26 (NodeSource) + agent user (uid 1000) + Claude Code managed-settings at `/etc/claude-code/managed-settings.json` | Drift-Hash mismatch (embedded build context changed); `cjx update` also pulls a newer Debian |
| `cjx-firewall:latest` | `container/firewall/Containerfile` - Debian + Squid built with OpenSSL (`squid-openssl`) | Drift-Hash mismatch (embedded build context changed); `cjx update` also pulls a newer Debian |
| `cjx-agent-<name>:latest` | Dynamically-generated Containerfile (FROM `cjx-base` + apt packages + agent install) | Drift-Hash mismatch (any of `Agent.Name`, `Binary`, `Install`, `Packages`, generated Containerfile, base-digest changed) |
| `cjx-user-<name>:latest` | Tag-alias of `cjx-agent-<name>` unless the agent sets `mcp = true` and a `mcp-server/Containerfile` exists; then FROM `cjx-agent-<name>` wrapped with that Containerfile | Drift-Hash over the build-context tree + agent-image digest |

Drift hashes are stamped on as the OCI label `cjx.drift-hash`. Each lazy `cjx run` reads the label and rebuilds if it does not match the freshly computed hash.

Build contexts (`container/Containerfile`, `container/entrypoint.sh`, `container/managed-settings.json`, `container/firewall/*`) and the built-in agent list (`container/default-agents.toml`) are baked into the cjx binary via `//go:embed`. The binary is self-contained - no separate build assets to ship. Because the drift hash covers that embedded context, installing a cjx release whose image sources changed rebuilds the base and firewall images on the next `cjx run`; you do not have to remember `cjx update`.

### What cjx update builds

`cjx update` does, in order:

1. `image.BuildBase` with the engine's pull flag (`--pull=newer` under Podman, `--pull` under Docker) - rebuild `cjx-base`, layer cache OK.
2. `image.BuildFirewall` with the same flag - rebuild `cjx-firewall`, layer cache OK.
3. For every agent image you have already built: `image.BuildAgent --no-cache` then `image.BuildUser --no-cache`, both with the pull flag. `--no-cache` because the install step pulls fresh installer versions that the layer cache would freeze.
4. Remove the dangling images those rebuilds leave behind.

### Per-session firewall

Every `cjx run` provisions its own Squid container and network, `--no-firewall` included:

- Container: `cjx-firewall-<engine>-<agent>-<mode>-<pid>`
- Network: `cjx-net-<engine>-<agent>-<mode>-<pid>` (`--internal`, L2-isolated; Podman also gets `--disable-dns`, which Docker has no equivalent for - the network has no way out either way). Under `--no-firewall` it is an ordinary network with a route out.
- Cache dir: `~/.cache/cjx/firewall/<engine>-<agent>-<mode>-<pid>/` (`~/Library/Caches/cjx/...` on macOS) with `owner.lock` (kernel-flock), `allowlist` (Squid `dstdomain`) and `squid.conf`, which `squidConfig` writes for the session and Squid reads from `/etc/cjx`

The agent container joins the session network, and Squid joins both the session network and the default outbound one (`podman` or `bridge`) so it can reach the upstream. Podman attaches both at `run`; Docker takes one there and gets the second through `network connect`. Squid serves only clients from the session network's subnets (`acl session src`, read with `NetworkSubnets`), so no other container on the default network can use it. `HTTP_PROXY` / `HTTPS_PROXY` env vars inside the agent container point at Squid by IP (`http://<inspected-IP>:8080`). Under `--no-firewall` the session's `squid.conf` lets every host through, and whatever ignores those variables goes out directly.

When `cjx run` exits, `defer session.Stop()` removes the container, the network and the session dir. The engine is part of the name because the cache directory sits on the host, where both engines can see it, while the container and network it names live in one engine's store - a sweep run under the other engine skips it. If the process is `kill -9`'d, the kernel releases the flock and the next `cjx run` on the same engine sweeps the orphan dir (`pruneDeadSessions`).

### Upstream HTTP proxy

If `https_proxy` / `http_proxy` are set on the host and reachable within 1s (TCP probe), the session's `squid.conf` gets `cache_peer <host> parent <port> 0 no-query default` + `never_direct allow all` instead of the public `dns_nameservers` line (corp networks usually block 1.1.1.1/8.8.8.8). Requests Squid opens to add a credential go through that parent as well.

When the env vars are set but unreachable (e.g. a `.zshrc` entry while working from home), the probe falls back to direct out.

### Credentials

A mode's `[[agent.mode.credential]]` blocks become `firewall.Secret`s, each the
definition plus the value `credential.Get` reads from the system keyring
(`github.com/zalando/go-keyring`, service `cjx`) or from
`~/.config/cjx/credentials/<name>`. A value that is not stored yet is asked for
before any image builds. Each login in `~/.config/cjx/netrc` becomes one more
`Secret` for its host, an `Authorization` header with `Basic` and the base64 of
`login:password`, and its host joins the allowlist.

With at least one secret, the session's `squid.conf` opens its port with
`ssl-bump`. A tunnel whose CONNECT target is not a credential host is spliced
before Squid looks at it, so any protocol passes. The others are peeked at and
bumped only when the TLS server name is a credential host too. For each
credential it denies the agent's own `header` towards its hosts and includes
`/run/cjx/credentials.conf`, where a `request_header_add` per credential contains
the value, so two credentials on the same header but different hosts never
overwrite each other. Both rules also require `proto HTTPS`, so plain HTTP and the
CONNECT Squid sends to a parent proxy never get a value.

A CONNECT that `http_access` denies is bumped as well. On a bumping port Squid
serves every error that way, before it checks the `ssl_bump` rules. It answers
`200 Connection established`, completes TLS with a certificate made from the
host name alone and sends its `403` page through the tunnel. It never contacts
the denied host.

The values never touch the session directory or a command line. `RunDetached`
passes `CJX_CA` (the CA from `EnsureCA`, under `~/.config/cjx/ca/`) and
`CJX_CREDENTIALS` as `-e NAME` and sets them in the engine's own environment.
The firewall entrypoint writes both into the `/run` tmpfs with umask 077, creates
the certificate database there, unsets them and starts Squid. The engine keeps
the container's environment for as long as the container exists, so whoever can
inspect the user's containers can read them. The agent gets the
placeholder `proxy-managed` in each credential's `env`, the CA certificate at
`/tmp/cjx-ca.pem` and `NODE_EXTRA_CA_CERTS` pointing at it. The agent's
entrypoint writes `/tmp/cjx-ca-bundle.pem`, the system's CAs and that
certificate, for `SSL_CERT_FILE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and
`REQUESTS_CA_BUNDLE`.

### Local model servers

A mode with `local_ports` starts `firewall.Start` on loopback instead of a session
network. Squid runs with `--network pasta` and `-p 127.0.0.1::8080`, Podman picks
the host port, and `PublishedPort` reads it back. The agent runs with
`--network pasta:--splice-only,-T,<squid port>,-T,<model port>` and `--dns=none`,
so it has only the loopback with those forwards, no route and no DNS. IPv6 is off
in its namespace, because pasta would forward `::1` to the host's `::1`, where a
server bound to 127.0.0.1 does not listen, and `localhost` then fails. Its proxy URL
contains a user and a password made per session, which reach Squid as
`CJX_PROXY_AUTH`. The entrypoint hashes the password with `openssl passwd -apr1`
for `basic_ncsa_auth`, since every local process can reach that port. The agent's
run line names only `HTTP_PROXY` and `HTTPS_PROXY`, and `RunInteractive` passes
their values through the engine's environment.

On macOS a forward ends in the Podman machine, not on the Mac. There Squid also
listens on each model port as an accelerator in front of
`host.containers.internal`, which gvproxy maps to the Mac's 127.0.0.1. Those
ports are published as well, and the agent's forward becomes
`-T,<model port>:<published port>`. Under `--no-firewall` the agent's pasta keeps
its tap device, leaves out `--splice-only` and runs with `-4`, since it would
otherwise set IPv6 routes in a namespace where IPv6 is off.

### How your uid reaches the container

The agent has to read and write the bind-mounted project as you. Rootless Podman
gets there with `--userns keep-id:uid=1000,gid=1000`; rootful Docker already runs
containers with host uids, so cjx passes `--user <your uid>:<your gid>` instead.
Under Docker, if your uid or gid is not 1000, a home volume the agent cannot write
is handed over with a one-off `chown`, because the engine seeds it from the image
with owner 1000. A volume the agent can already write is left alone - that is
where its login lives. Podman's keep-id needs no chown.

### MicroVM

`--vm` adds the runtime and two annotations to the agent's `run`:

- `--runtime=krun` makes crun start the container through libkrun. `krun` is
  crun with the libkrun handler always on, so a host without libkrun fails the
  run. The annotation `run.oci.handler=krun` would let a runtime that lacks the
  handler start a plain container instead.
- `krun.cpus` sizes the VM from the agent's CPU limit. crun takes the VM's
  memory from `--memory` on its own.
- `krun.use_passt=1` gives the VM a network interface through passt and a
  loopback of its own. Without passt libkrun relays every guest socket to the
  container's network, and a listener on port 0, as Go's `httptest` opens,
  cannot be reached. A mode with `local_ports` keeps the relay, since pasta
  forwards the model ports to the container's loopback.

The image, the home volume and the session network are the same as without
`--vm`, so nothing is rebuilt, and Squid keeps running as a plain container.
Under Docker `runAgent` refuses `--vm` before it asks the engine for anything.

The socket relay, TSI, is crun's default. `krun.use_passt` is its documented
alternative, and passt is the network Podman gives rootless containers, so on
the network a `--vm` run behaves like one without it.
