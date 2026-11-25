# Update and uninstall

`cjx update` pulls newer base images and rebuilds your tools, the MCP layer when an agent you have built uses it, and every agent image you have already built, without the layer cache, so each install step fetches the current release. Agents you have never run are skipped - no `cjx update` ever pre-bakes images for them. Each rebuild is announced as it starts, and the run closes with a summary naming what was rebuilt and what was skipped, so a long `--no-cache` run stays legible.

`mcp.json` edits don't need `cjx update` - the container entrypoint adds them to `~/.claude.json` on every `cjx run`. A server you delete from `mcp.json` stays in `~/.claude.json` until you remove it there with `claude mcp remove <name> --scope user`, from `cjx run --shell`.

`cjx uninstall` first offers a checklist of up to four things to delete as well, with nothing preselected:

- the cache directory - `~/.cache/cjx/`, on macOS `~/Library/Caches/cjx/` (firewall-session dirs, flock files and the remembered selection - fine to delete)
- the per-mode home volumes (your OAuth tokens, history, caches - leave them if you'll reinstall)
- the [clones](clone.md) of `cjx run --clone` (the line counts those with work not fetched yet, so fetch it first)
- the config directory `~/.config/cjx/` (your edits - leave it if you'll reinstall)

Then it removes every `cjx-firewall-*` and `cjx-session-*` container, every `cjx-net-*` network, every per-agent image (`cjx-agent-*`, `cjx-user-*`), the MCP, tools, base and firewall images, what you ticked, the `cjx-<agent>` remotes of the clones in your projects and the binary at `~/.local/bin/cjx`. The remotes go even when you keep the clones, since they stop working without cjx. Aborting the checklist removes nothing.
