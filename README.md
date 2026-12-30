# baton

[![ci](https://github.com/jigsmiths/baton/actions/workflows/ci.yml/badge.svg)](https://github.com/jigsmiths/baton/actions/workflows/ci.yml)

baton runs commands one at a time, saves how long each one took, and compares the timings. It stops builds in several terminals or Claude Code sessions from slowing each other down. It is made for macOS.

- `dotnet` and `npm` each have a queue. Any other command runs alone, because it can start anything.
- Compares two variants of a build with alternating runs.
- Warns when a run makes no progress for 5 minutes.
- Shows how busy other processes kept the machine during a run.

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
baton --a "main=git checkout -q main" --b "mine=git checkout -q mine" dotnet build App.slnf
```

Start dev servers and other commands that keep running without baton. Run `baton --help` for everything else.

## Claude Code hook

`baton hook` blocks `dotnet` commands that build or test without baton. It does not see dotnet inside scripts or `just` recipes. Add it to `~/.claude/settings.json`:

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
just check     # what CI runs: format, lint, tests
```

## License

MIT
