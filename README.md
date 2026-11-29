# opcom

*Named after OPCOM, the console where a VMS operator watched the whole system. It was called vakt until November 2026.*

**The control center for a small fleet: every machine's health, the apps on it, and the builds behind them, in one terminal UI.**

opcom asks every machine in your tailnet what it looks like right now, compares the answers with what you declared, and joins them with [Punchcard](https://github.com/vt100io/punchcard)'s builds and vulnerability audits. It's built to stay open in a terminal while you work.

```sh
go install github.com/vt100io/opcom/cmd/opcom@latest

opcom                          # the tailnet as it is
opcom -fleet fleet.json        # compared with what you declared
opcom -fleet fleet.json -text  # the inventory as a table, once
```

## It only asks

opcom reads three things, all read-only, all over the tailnet:

| Source | What | How |
|---|---|---|
| each machine's **unit-status** ([ipl](https://github.com/vt100io/ipl)) | load, CPU, memory, disks, uptime, apt runs, reboot required, the apps ipl runs and their deploys | `GET machine:7979/` |
| **Punchcard** | builds and audits, joined to what runs by the binary's checksum; what builds right now; build logs | `GET /api/builds`, `/api/audits`, `/api/state`, `/builds/{id}` |
| **your fleet** | which machines should exist | a JSON file |

It has no SSH, no keys and no secrets, so it can't change a machine and can't be made to. Deploying, configuring and reading logs stay with the tools that have the rights: ipl and [sysgen](https://github.com/vt100io/sysgen), run by a person.

## Screens

Four screens, switched with `1`–`4` like tmux windows; the bar at the bottom marks the ones that need you (`✗`, `!`) and `●` while CI builds. What CI does right now sits at the top right of every screen.

| | Screen | |
|---|---|---|
| `1` | **Fleet** | What needs you, from every screen, each line saying where the details are (`→ 2`). Then the machines, apps and the timeline, in panels you move between with `tab`. |
| `2` | **CI** | The queue, the builds (the running one first) and the selected build's log: the end of it, read every 2s while the build runs, so you watch it go. |
| `3` | **Deploys** | Every app in one table: the release that runs, the newest build that passed, and whether it's deployed. |
| `4` | **Security** | Every app's audit: findings the code calls first, and what fixes them. |

`esc` goes back to the fleet. The first screen is the one to keep open: quiet when nothing needs you.

## What it tells you

- **Machines:** answering or not, load, CPU, memory, disks, uptime, apt runs, a reboot waiting.
- **Apps:** what ipl runs where, its release, memory against its limit, its deploys, and whether the last one went live.
- **Builds:** what Punchcard builds right now and how many wait; finished builds in the timeline (nightly rebuilds only when they fail); a repo whose newest build of its default branch failed is on the first screen.
- **Deployed or not:** an app whose repo has a newer passed build of the same binary says so: `⇡ b222222 passed 2h ago, not deployed`. Matched by checksum, so a nightly rebuild of the same commit isn't "newer".
- **Vulnerabilities:** the audit of the exact binary that runs. A finding the code calls is an alarm, with what fixes it: a newer build that's clean of it, or which package to bump.

## The fleet

What you declared, as data. opcom imports nothing from the program that declares your machines; that program prints this:

```json
{
  "machines": [{"host": "halfdome"}, {"host": "vt100"}, {"tag": "web"}],
  "punchcard": "vt100:8081"
}
```

A machine is one host by name, or every machine with a tag (without `tag:`). A declared machine that isn't in the tailnet shows as missing; a tagged machine nobody declared shows too, so nothing runs unseen. Untagged, undeclared devices (phones, laptops) are counted, not asked.

## Contracts

opcom keeps its own copy of what it reads (`status/`), and checks the version each source sends. A source may add fields; a new meaning gets a new version, and opcom says which one it can't read instead of guessing.

## History

opcom started as its own repo (vakt), moved into smed (now [sysgen](https://github.com/vt100io/sysgen)) as its watch mode, and moved out again when it started showing builds and deploys too and reading the fleet as data. It got its name when the tools got theirs: sysgen sets machines up, [ipl](https://github.com/vt100io/ipl) loads the apps, [Punchcard](https://github.com/vt100io/punchcard) builds them, and opcom is where you watch.
