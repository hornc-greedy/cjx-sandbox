# Troubleshooting

**`credential <name> is not stored yet`.** A mode with a
[credential](customize.md#add-a-credential) needs its value, and cjx can only ask
for it on a terminal. Run `cjx run` once in an interactive shell, or enter the
value with `cjx config`.

**`cjx run` fails with Squid log output.** Squid rejected something in your allowlist. The last 50 lines of its log are shown - fix the listed line in `~/.config/cjx/agents.local.toml` or `~/.config/cjx/allowlist` and run `cjx run` again.

**`Error: no podman machine is running`.** macOS only. The Podman VM is stopped; start it with `podman machine start`. cjx checks this before it touches anything else, so you get this line instead of a raw podman error further in. A macOS setup with no local machine at all - a remote `CONTAINER_HOST`, for instance - is left alone.

**`Error: docker daemon not reachable`.** The Docker CLI is installed but the
daemon is not answering - start it (`sudo systemctl start docker`, or Docker
Desktop) and check your user is in the `docker` group.

**`rootless Docker maps you to root inside the container`** or **`docker with
userns-remap cannot give the agent your uid`.** cjx refuses these two Docker
setups rather than half-sandboxing under them. Install Podman, or run cjx against
a plain rootful daemon.

**`Codex Linux sandbox uses bubblewrap and needs access to create user
namespaces`.** Docker only. codex wraps every command it runs in a bubblewrap
sandbox, which needs a user namespace, and Docker's default seccomp profile
denies one to a container without `CAP_SYS_ADMIN`. `needs_userns = true` in the
agent block takes the seccomp filter off that agent's runs; `--cap-drop=ALL`,
no-new-privileges, the read-only rootfs and the allow-listed proxy stay. The
built-in codex sets it. Podman gives a rootless container its own user namespace
and ignores the key.

**Clock drift inside the container.** Podman on macOS runs a VM whose clock stops
while the Mac sleeps, and TLS then fails with a certificate that is "not yet
valid". cjx re-syncs it on every run. Docker Desktop has the same failure mode but
no equivalent hook - restart Docker Desktop if you see it.

**Container builds fail with network errors.** Image builds run on your host network. Under Podman cjx passes `--http-proxy=false` to the build, so host proxy env vars are *not* forwarded into it - set proxies inside the build itself (e.g., `ENV http_proxy=...` in the Containerfile) if your build needs them. Docker has no such switch and takes its build proxies from `~/.docker/config.json`.

**Behind a corporate HTTP proxy at runtime.** cjx auto-detects `https_proxy` / `http_proxy` from the shell that launches it and, if the proxy is reachable (1s TCP probe), wires it into the firewall as a Squid `cache_peer parent` so the sandbox can reach the allow-listed hosts through it. When the same env vars are set but unreachable (e.g., a `.zshrc` entry while you're working from home), the probe falls back to direct out.

**Want to inspect what's inside the home volume?** `cjx run --shell` drops you into a bash inside the sandbox, mounted with the same home volume.
