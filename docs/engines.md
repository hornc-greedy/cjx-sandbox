# Engines, volumes and archives

Which runtime cjx drives, what that means for your images and logins, and how to
carry a home volume to another engine, another machine or a backup.

## Engine selection

cjx uses Podman when it is installed and falls back to Docker. Override with
`--engine podman` / `--engine docker`, or set `CJX_ENGINE` in your shell.

Two Docker configurations are **refused**, not worked around:

- **rootless Docker** maps you to uid 0 inside the container and everything else
  into a subuid range, which is the reverse of what the sandbox needs.
- **`--userns-remap`** shifts every container uid into the `dockremap` range, so
  the agent cannot own the bind-mounted project.

Both print one line naming the reason and pointing at Podman.

**Images and volumes are per engine.** Podman and Docker keep separate stores, so
switching engines means a second set of images and a second set of home volumes.
`cjx update`, `cjx prune`, `cjx status` and `cjx uninstall` act only on the
engine they are run with, and each of them names that engine in its output.

**Switching in the menu holds.** Pick the `engine` line in the menu and cjx
remembers it: the next run uses that engine too, until you pick the other one
or name one with `--engine` or `CJX_ENGINE`, which both still win.

**A run brings its home along.** Starting an agent on an engine that has no home
volume for it yet, while the other engine does, copies that volume over first -
the same tar stream `cjx migrate` uses, for this one volume. So the agent is
signed in on both sides, whichever way you switch.

**`cjx migrate --to <engine>` carries your login across.** It lists the home
volumes of the engine that is not `--to` and copies the ticked ones into `--to`.
A volume the target already has is replaced after you confirm, and the source
volumes are never touched. From then on the two copies are independent, so a
login you renew under one engine reaches the other only with another `migrate`.

```bash
cjx migrate --to docker    # or: cjx migrate --to podman
```

**`cjx export` and `cjx import` move a volume through a file**, to another
machine or into a backup:

```bash
cjx export cjx-home-claude-subscription    # asks where to save cjx-home-claude-subscription.tar.gz
cjx import cjx-home-claude-subscription.tar.gz
```

Without arguments both ask, `export` for the volume, `import` for the archive.
`export` also asks for the directory to save into unless `--file` names the
archive. Redirected or in CI, it writes to the current directory rather than
asking.
`import` restores into the volume the archive is named after unless `--volume`
names another, and asks before it unpacks over an existing one. The archive's
files win, anything it does not carry stays. End a running session before
importing, since the agent has that volume mounted.

## Editing a home archive

A home archive from `cjx export` is a plain gzipped tar, so you can unpack it,
change what you like, and pack it again - on Linux and macOS alike:

```bash
mkdir home && tar -xzf cjx-home-claude-subscription.tar.gz -C home
# edit under home/
cd home && COPYFILE_DISABLE=1 tar -czf ../cjx-home-claude-subscription.tar.gz .
```

Two details decide whether the result imports. Pack **from inside** the unpacked
directory, with the trailing `.`: the entries have to be relative to the home
root, and `tar -czf archive.tar.gz home` would put everything under
`/home/agent/home/`. And keep the file named after its volume, or name the volume
yourself with `cjx import archive.tar.gz --volume cjx-home-claude-subscription`.
`COPYFILE_DISABLE=1` is the macOS part: without it bsdtar packs its `._*`
attribute files, which then land in the volume.

## MicroVM

`cjx run --vm` starts the agent in a [libkrun](https://github.com/containers/libkrun)
microVM instead of a plain container. The agent then runs on a kernel of its own,
separate from the host's, and keeps its sandbox inside the VM. It still runs as
`agent` on a read-only root. The VM takes the agent's memory limit as its RAM
and, from crun 1.27 on, its CPU limit as vCPUs. Squid stays an ordinary
container. cjx supports this only with Podman, through crun and the `crun-krun`
package, and refuses `--vm` under Docker. The VM has a network and a loopback of
its own, so tests and dev servers that pick a free port work as in a container.
In a mode with local models it shares the container's network instead, where a
server on a port the system picks cannot be reached.

- **Fedora Workstation:** `sudo dnf install crun-krun`
- **Fedora Silverblue / Kinoite:** `rpm-ostree install crun-krun`, then reboot
- **macOS:** needs an M3 or newer with macOS 15, since the microVM runs inside
  the Podman machine. Install the package into the machine with
  `podman machine ssh sudo rpm-ostree install crun-krun`, then
  `podman machine stop && podman machine start`
