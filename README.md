# baton

baton runs commands one at a time, saves how long each one took, and compares the timings. It is made for macOS.

```bash
baton dotnet build App.slnf        # waits until no other dotnet command runs
baton just build                   # a recipe can start anything, so it runs alone
baton queue                        # what is running and waiting
baton history                      # the latest runs with their timings
```

This compares two branches. baton alternates between them, five builds each:

```bash
baton --a "main=git checkout -q main" --b "mine=git checkout -q mine" dotnet build App.slnf
```

`baton --help` lists every command and explains which run goes first.

## Queues

| Command | Queue |
|---|---|
| `dotnet` | `dotnet` |
| `npm`, `npx`, `pnpm`, `yarn` | `npm` |
| anything else, and every `--a`/`--b` comparison | `alone`, which waits for all queues and blocks all of them |

The `dotnet` and `npm` queues run at the same time. `--queue NAME` picks another queue. Use it only for a command that
does not start something from a different queue. Start dev servers and other commands that keep running without baton.

baton prints a warning when a run makes no progress for 5 minutes, and `baton queue` shows the run as stalled. baton
does not stop it. `baton --help` explains what counts as progress.

baton also measures how many cores other processes keep busy during a run. `baton history` shows the average, and
`baton show ID` lists the busiest programs, so you can see what slowed a run down.

## Install

You need Go and [just](https://github.com/casey/just).

```bash
just install                              # builds into ~/.local/bin
ln -s baton ~/.local/bin/dn               # optional: 'dn build' is short for 'baton dotnet build'
```

## Claude Code hook

`baton hook` blocks `dotnet` commands that build or test without baton. Add it to `~/.claude/settings.json`:

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "baton hook", "timeout": 5 }] }
    ]
  }
}
```

It does not see dotnet inside scripts or `just` recipes.

## Development

```bash
just check      # formatting, linter, and tests with the race detector
```

## Background

baton replaces `dn`, a Python script that ran one dotnet command at a time and saved how long each one took. Several
Claude Code sessions on one Mac had started builds at the same time, and the builds slowed each other down.

`dn` had one queue, for dotnet and for commands that call dotnet. baton has a queue for dotnet, one for npm, and runs
every other command alone. The name comes from relay races, where only the runner who holds the baton runs. baton can
read the `runs.db` file that `dn` saved.
