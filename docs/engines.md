# Volumes, archives and the microVM

Where an agent's login lives, how to carry it to another machine or into a
backup, and what `--vm` needs.

## Home volumes and archives

Each mode keeps its login, history and caches in a home volume of its own, such
as `cjx-home-claude-subscription`. `cjx status` lists them, and `cjx prune`
offers to remove the ones no mode uses any more.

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
container. It needs crun with the `crun-krun` package. The VM has a network and a loopback of
its own, so tests and dev servers that pick a free port work as in a container.
In a mode with local models it shares the container's network instead, where a
server on a port the system picks cannot be reached.

- **Fedora Workstation:** `sudo dnf install crun-krun`
- **Fedora Silverblue / Kinoite:** `rpm-ostree install crun-krun`, then reboot
- **macOS:** needs an M3 or newer with macOS 15, since the microVM runs inside
  the Podman machine. Install the package into the machine with
  `podman machine ssh sudo rpm-ostree install crun-krun`, then
  `podman machine stop && podman machine start`

Without `crun-krun` a `--vm` run fails. It never starts a plain container in
its place.

A long session that touches many files can run out of file descriptors. The VM
reads every file through libkrun, which keeps one descriptor open on the host
for each file the guest kernel holds in its cache. When the host's limit of open
files is reached, no program in the VM can open a file any more, and each fails
with `Error 24`. This is a known limit of libkrun,
[libkrun#505](https://github.com/libkrun/libkrun/issues/505). End the session and
start a new one. A higher limit of open files on the host raises the ceiling.

### M1 and M2

An M1 or M2 Mac cannot start a VM inside the Podman machine, so `--vm` does
not work there. The Podman machine is then the one VM between the agent and
macOS, and every session shares it. An agent that breaks out of its container
reaches the other sessions, every volume with its logins, and what the machine
mounts from the Mac. By default that is all of `/Users`, `/private` and
`/var/folders`, writable, as
[containers.conf](https://github.com/containers/container-libs/blob/main/common/docs/containers.conf.5.md)
says under `volumes`.

To narrow it down, give the machine only what cjx mounts:

- `~/.config/cjx` and `~/Library/Caches/cjx`, which cjx itself mounts
- the projects you start without `--clone`, and your `--add-dir` directories

A clone needs no mount, so with `--clone` your projects can stay out of the
machine. The mounts are set when the machine is created, so this takes a new
machine. Save the logins with `cjx export` first, since the volumes live in the
machine, and bring them back with `cjx import`:

```bash
podman machine rm
podman machine init -v "$HOME/.config/cjx:$HOME/.config/cjx" \
  -v "$HOME/Library/Caches/cjx:$HOME/Library/Caches/cjx" \
  -v "$HOME/code:$HOME/code"
podman machine start
```
