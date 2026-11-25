# Working in a clone

`cjx run --clone` does not mount your project. The agent works in a Git clone of
it on a volume of its own, and nothing it writes reaches your project until you
fetch it.

## Start

```bash
cd ~/code/my-project
cjx run --clone
```

On every start cjx copies the checked-out branch with its history into the
clone, where it arrives as `host/<branch>`. The agent's own branches stay as they
are. Only commits travel. Uncommitted and ignored files, `.env`, the stash, hooks
and `.git/config` never reach the sandbox.

The clone lives in a volume named `cjx-work-<agent>-<project>-<hash>`, so the
agent's commits survive the session. The next `cjx run --clone` in the same
project picks them up again.

The agent finds the project at `/work/<project>-<hash>`, with and without
`--clone`, as long as you start cjx at the top of the repository. Claude Code
sorts its sessions by that path, so `/resume` lists the same ones either way.

The agent commits with your `user.name` and `user.email`. Signing stays on your
machine, so sign the commits when you take them over.

## Fetch the agent's work

The first start adds a remote named after the agent, such as `cjx-claude`, to
your project. Fetch from it like from any other remote:

```bash
git fetch cjx-claude
git log main..cjx-claude/main
git merge cjx-claude/main
```

Fetching works while the session runs and after it ended. It needs
`git-remote-cjx`, which `cjx install` puts next to `cjx`. Tags of the clone stay
out of your project.

## Send newer commits to the agent

```bash
git push cjx-claude main
```

The branch arrives in the clone as `host/main`, also during a session. The
agent's `main` stays as it is, so the agent merges or rebases on `host/main`
itself. Git moves `cjx-claude/main` to your commit at the push and shows the
agent's branch again after the next fetch.

## Parallel sessions

One session works in a worktree at a time. A second `cjx run --clone` in the
same project is turned away and asked for a branch of its own:

```bash
cjx run --clone --branch retry
```

It works in a worktree of its own below the clone, in `.worktrees/retry`, on the
branch `retry`, which starts at the branch you have checked out. Git ignores
`.worktrees` in the clone. Both sessions share one clone, and one
`git fetch cjx-claude` brings back every branch.

## Manage the clones

```bash
cjx clone ls
```

| Column | Shows |
|---|---|
| `NAME` | The volume of the clone |
| `AGENT` | The agent that works in it |
| `PROJECT` | The project it was cloned from |
| `STATUS` | `running` while a session works in it, `prunable` when the project directory is gone, `broken` when the clone or its project cannot be read, `-` otherwise |
| `UNFETCHED` | The branches whose commits your project does not have yet |

`cjx clone rm` removes clones by name, or offers a list to tick when you name
none. It removes the volume, the remote in your project and the clone's lock
files. A clone with work not fetched yet asks again first, and `--force` skips
that question. A clone a session works in stays until the session ends.

`cjx prune` offers the clones whose project directory is gone. `cjx uninstall`
offers to remove every clone and always removes the remotes, since they stop
working without cjx.

## Limits

- The project has to be a Git repository with a checked-out branch.
- `--clone` and `--rw` exclude each other, since the clone is always writable.
- Submodules and Git LFS objects are not copied.
- `--add-dir` directories are still mounted directly.
- The agent cannot push from the sandbox. Squid refuses a git push to every host
  it adds a credential for, and other hosts get no credentials.
