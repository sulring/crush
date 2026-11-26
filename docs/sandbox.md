# Command Sandbox

Crush can run every command the agent executes inside a
[bubblewrap](https://github.com/containers/bubblewrap) (`bwrap`) sandbox. The
sandbox makes the filesystem read-only except for the project and a short list
of writable paths, and can optionally cut off the network. It is off by
default and Linux only.

Without it, the block list in the bash tool is a guardrail, not a boundary:
`bash -c`, `python`, `make` and any other program can run whatever it likes
with your full user permissions.

## Configuration

```json
{
  "options": {
    "sandbox": {
      "enabled": true,
      "network": true,
      "writable_paths": ["~/.gradle", "$HOME/.m2"],
      "read_only_paths": [".git/hooks", ".env"]
    }
  }
}
```

- `enabled` (default `false`): turn the sandbox on.
- `network` (default `true`): when `false`, commands get an empty network
  namespace with only loopback, so downloads, package installs and API calls
  fail. Unix sockets on the filesystem are not affected (see below).
- `writable_paths`: extra paths commands may write to.
- `read_only_paths`: paths kept read-only even inside a writable path, such
  as `.git/hooks` to stop a command from planting a hook that later runs
  outside the sandbox.

Paths expand `~` and `$VAR`; relative paths resolve against the working
directory. Paths that do not exist are skipped. Changes take effect on the
next start.

If the sandbox is enabled but cannot run (not Linux, `bwrap` not on `PATH`,
or unprivileged user namespaces disabled), Crush prints a warning at startup,
logs it, and runs commands **unsandboxed**. The `crush_info` tool reports the
sandbox state (`active`, `unavailable` or `disabled`).

## What is writable

- The working directory (bound read-write).
- `/tmp` and `$TMPDIR`: shared with the host so files a command leaves there
  can be read back by Crush's file tools and by the next command.
- Build and package caches: `$XDG_CACHE_HOME` (or `~/.cache`), `$GOCACHE`,
  `$GOMODCACHE` (or `$GOPATH/pkg/mod`, default `~/go/pkg/mod`), `~/.npm`,
  `~/.cargo/registry`.
- The repository's common git directory, when the working directory is a git
  worktree whose `.git` lives elsewhere (found with
  `git rev-parse --git-common-dir`), so commits work.
- Everything in `writable_paths`.

Everything else is mounted read-only. Each command also gets its own PID
namespace (it cannot see or signal host processes, nor reach their
filesystems through `/proc/PID/root`), a fresh `/dev`, and
`--die-with-parent`. The D-Bus session bus and Docker/Podman API sockets are
covered with `/dev/null`, since they would let a command start processes
outside the sandbox (`systemd-run --user`, `docker run -v /:/host`).

## Other tools

- The `edit`, `multiedit`, `write` and `download` tools write from Crush's own
  process. With the sandbox on, a write outside the writable paths always
  asks for permission, flagged as dangerous, even in yolo mode and even when
  the tool is on the allow list. Sysadmin mode (`-yy`) still approves it
  without asking; non-interactive runs (`crush run`) deny it.
- Redirections (`echo x > file`) are opened by Crush's shell interpreter
  in-process; they are checked against the same writable paths.
- In-process core utilities and the integrated GPG pinentry are switched off
  so `rm`, `cp`, `gpg` and friends run as real programs inside the sandbox.

## Known gaps

- **Reads are not restricted.** Commands can read anything you can, including
  `~/.ssh`, cloud credentials and browser profiles. With the network allowed
  they can send it anywhere.
- **Other Unix sockets stay reachable**, e.g. `ssh-agent`, `gpg-agent`, or a
  rootful Docker socket at a non-default path. Abstract Unix sockets are only
  cut off with `"network": false`.
- **Localhost services** on the host are reachable while the network is
  allowed.
- **Project configuration can turn the sandbox off.** A `crush.json` in the
  project is merged like any other config, so a repository you do not trust
  can set `"enabled": false` or add writable paths. Enable the sandbox in your
  global config and review project configs.
- **Hooks, MCP servers, LSP servers and `!` commands typed by you** are not
  sandboxed; only commands the agent runs through the bash tool are.
- **LSP rename/replace edits** are applied by Crush without the forced
  prompt.
- Linux only; there is no macOS or Windows sandbox.
