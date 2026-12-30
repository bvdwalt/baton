# baton

[![ci](https://github.com/jigsmiths/baton/actions/workflows/ci.yml/badge.svg)](https://github.com/jigsmiths/baton/actions/workflows/ci.yml)

baton runs builds and other commands one at a time, saves how long each one took, and compares the timings. Builds that you start in several terminals or Claude Code sessions then do not slow each other down. baton is made for macOS.

- `dotnet` has a queue, and `npm`, `npx`, `pnpm` and `yarn` share one. The two queues run at the same time. Any other command runs alone, because it may start a build.
- A queue runs one command at a time by default. `baton limit dotnet 2` lets two checkouts build at the same time, if your machine has the cores and memory for it.
- baton can alternate between two variants of a build and compare their times.
- baton prints a warning when a run makes no progress for 5 minutes.
- baton measures how many CPU cores other processes used during a run.

## Install

You need Go and [just](https://github.com/casey/just).

```sh
just install                    # builds into ~/.local/bin
ln -s baton ~/.local/bin/dn     # optional: 'dn build' is short for 'baton dotnet build'
```

## Use

```sh
baton dotnet build App.slnf     # waits until no other dotnet command runs
baton queue                     # what is running and waiting
baton history                   # the latest runs with their timings
baton limit dotnet 2            # lets two dotnet commands run at once in every session

# compares two branches, five alternating builds each
baton --a "main=git checkout -q main" --b "mine=git checkout -q mine" dotnet build App.slnf
```

Do not use baton for dev servers or other commands that keep running. `baton --help` lists every command and option.

## Claude Code hook

`baton hook` blocks `dotnet` commands that build or test without baton. It does not see `dotnet` inside scripts or `just` recipes. To use it, add this to `~/.claude/settings.json`:

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "baton hook", "timeout": 5 }] }
    ]
  }
}
```

## Development

```sh
just check     # format, lint, tests
```

## License

MIT
