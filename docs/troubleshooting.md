# Troubleshooting

**`credential <name> is not stored yet`.** A mode with a
[credential](customize.md#add-a-credential) needs its value, and cjx can only ask
for it on a terminal. Run `cjx run` once in an interactive shell, or enter the
value with `cjx config`.

**`cjx run` fails with Squid log output.** Squid rejected something in your allowlist. The last 50 lines of its log are shown - fix the listed line in `~/.config/cjx/agents.local.toml` or `~/.config/cjx/allowlist` and run `cjx run` again.

**`Error: no podman machine is running`.** macOS only. The Podman VM is stopped; start it with `podman machine start`. cjx checks this before it touches anything else, so you get this line instead of a raw podman error further in. A macOS setup with no local machine at all - a remote `CONTAINER_HOST`, for instance - is left alone.

**Clock drift inside the container.** Podman on macOS runs a VM whose clock stops
while the Mac sleeps, and TLS then fails with a certificate that is "not yet
valid". cjx re-syncs it on every run.

**Container builds fail with network errors.** Image builds run on your host network. cjx passes `--http-proxy=false` to the build, so host proxy env vars are *not* forwarded into it - set proxies inside the build itself (e.g., `ENV http_proxy=...` in the Containerfile) if your build needs them.

**Behind a corporate HTTP proxy at runtime.** cjx auto-detects `https_proxy` / `http_proxy` from the shell that launches it and, if the proxy is reachable (1s TCP probe), wires it into the firewall as a Squid `cache_peer parent` so the sandbox can reach the allow-listed hosts through it. When the same env vars are set but unreachable (e.g., a `.zshrc` entry while you're working from home), the probe falls back to direct out.

**Want to inspect what's inside the home volume?** `cjx run --shell` drops you into a bash inside the sandbox, mounted with the same home volume.
