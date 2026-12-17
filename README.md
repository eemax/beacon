# beacon

What's happening on a box, served read-only to a hub.

beacon knows the box's **components**: the things you care about on it (a nightly
integration, a report job, a backup, the host itself). For each it keeps the **state**
(gauges, checks, the schedule, a run in progress) and an append-only **log** of every
**run** (outcome, duration, exit code, the error, per-run stats) and **event** (reboots,
deploys, config and other changes, notes; who made a change and what it points to). A hub
([lookout](https://github.com/eemax/lookout)) polls every box's beacon, keeps the history,
draws the dashboard and sends the alerts. The box
needs no credentials for anything outside itself and accepts no writes from outside.

```
 box ──────────────────────────────────────────────────────────────────────┐
 │ systemd units, timers ──────┐                                            │
 │ adapters (components.d) ────┼─▶ beacon collect ─▶ components/*.json ──┐  │
 │ beacon exec (launchd, cron) ┘   (every minute)    log.jsonl ──────────┼─▶ beacon serve
 │ beacon event deploy|config|change|note ──────────────────────────────┘  │  (read-only)
 └──────────────────────────────────────────────────────────────────────────│─┘
                                                Cloudflare Tunnel (outbound only)
                                                                            │
                                                                         lookout
```

The data model and the HTTP API are in [SPEC.md](SPEC.md). **Building an app?**
[APPS.md](APPS.md) says what it should expose and which numbers to report (point your AI
agent at it).

## Describing a component

One file per component in `/etc/beacon/components.d/<id>.json`. For a job that runs as a
systemd unit, naming the unit is all it takes:

```json
{
  "id": "nightly-sync",
  "title": "Nightly sync",
  "group": "Integrations",
  "description": "Pulls yesterday's orders from the ERP.",
  "systemd": { "units": ["nightly-sync.service"], "timers": ["nightly-sync.timer"] },
  "schedule": { "every": "daily at 01:00", "grace": "1h" },
  "run": "/usr/local/lib/beacon/nightly-sync-run",
  "state": "/usr/local/lib/beacon/nightly-sync-state"
}
```

`beacon collect` (every minute) then logs **every invocation** of the unit as a run, with
no change to the job: start and end, outcome (`success`, `failure`, `cancelled` when it
was stopped; a time limit, `TimeoutStartSec`, is a failure), exit code, what started it
(`timer`, `manual`, `boot`, `dependency`), and the journal's last lines when it failed (an
`ExecStartPre` that fails is a failed run too). A unit the definition names that systemd
doesn't have (uninstalled, renamed, masked) is a failing `active` check, "no such unit". While it runs, the component shows the run in
progress. The timers give the next run (`schedule.next_at`), so the hub sees a run that
didn't happen (`schedule.grace` after it was due).

| Field | |
|---|---|
| `id` | the file name without `.json`; `[a-z0-9][a-z0-9._-]*` |
| `class` | what the component is for, so what a hub makes of it: `service` (the default: something people rely on; `fail` pages), `advisory` (advice: a doctor's findings, outdated software, a cost note; only ever a suggestion) or `list` (things to do or waiting on someone, in `items`; only ever a suggestion) |
| `title`, `group`, `description` | for the hub. `group` puts related components together |
| `systemd.units` | units whose invocations are runs of this component |
| `systemd.timers` | timers that start them: the schedule, and the `timer` trigger |
| `systemd.trigger` | trigger for runs no timer started: `manual` (default) or `dependency` (started by another unit) |
| `schedule.every` | how often it should run, in words, for people |
| `schedule.grace` | how late a run may be before it counts as missed (default `1h`) |
| `schedule.interval` | without timers: next run = last start + this |
| `expect_every` | how stale the component may get before the hub says so (default `10m`) |
| `probes` | checks as a client would see the service (see Services below) |
| `run` | **run adapter**: an executable run once per finished run (see below) |
| `state` | **state adapter**: an executable run every minute (see below) |
| `state_every` | run the state adapter at most this often (e.g. `5m`) and reuse its last result in between: for adapters that are slow or call an API. Runs, services and probes still update every minute |

### Adapters

Adapters are how a component says what only it knows. Each is an executable (no
arguments, run as root (on macOS as the user), 30 s limit) that prints one JSON object:

- the **run adapter** gets the finished run in its environment (`BEACON_COMPONENT`,
  `BEACON_RUN_ID`, `BEACON_RUN_UNIT`, `BEACON_RUN_OUTCOME`, `BEACON_RUN_EXIT_CODE`,
  `BEACON_RUN_STARTED_AT`, `BEACON_RUN_ENDED_AT`) and prints what that run did:
  `{"summary", "stats": [Metric], "artifacts": [Link], "error"}`;
- the **state adapter** prints what the component is now:
  `{"status", "summary", "gauges": [Metric], "checks": [Check], "links": [Link], "items": [Item]}`.
  `class` is the definition's and `reporting` is beacon's: both are invalid in what an
  adapter prints, as is any unknown field.

Every field is optional. Shapes are in SPEC.md. beacon checks what adapters print.

**reporting**: when a state adapter fails, times out or prints an invalid document, the
component keeps the adapter's **last good output** (kept beside beacon's state file, in
`good/`) and gets `reporting: {error, since, last_good_at}`; its status is never `fail` on
that account, and a hub reads it as "reporting broken", not as the app down (lookout: a
suggestion, and a failure once it has lasted 2 h). The last good output stands in only
until `last_good_at` + `expect_every`: after that, and with none yet, the status is
`unknown` with none of the adapter's gauges, checks or summary, so an old reading is never
served as current (`last_good_at` is `null` when it never worked). The first good output
clears it. A definition that turns invalid (a typo in a deploy) keeps its component the
same way, `unknown` with `reporting: "definition invalid: …"`, until the file is fixed or
deleted: only a deleted definition removes its component (and its `good/` and `cache/`). Runs, schedule, services and probes keep updating meanwhile (except while the definition is invalid: then only its runs in the log). A failing or
invalid run adapter never costs the run (it's logged as systemd saw it, and the component
warns until the adapter works again). A timer listed in the definition that isn't
scheduled (stopped, disabled) is a warning too, since without it nothing can be missed
(while the unit it starts is running, systemd shows no next run: that counts as scheduled).

**Check an adapter before it goes live** (a deploy should refuse one that would break a
report): `beacon check --adapter FILE|-` checks a document an adapter printed, and
`beacon check --definitions DIR [--only ID,...]` runs each definition's state adapter
(checked as an adapter) and run adapter (its document merged into a made-up finished run
and checked as a run) once, with `BEACON_COMPONENT` set and the collect timeout, and
prints `ok <id>` or `BAD <id>: <why>` for each. The ok line shows what the state adapter
said, `ok books (status fail: couldn't read the books)`: a valid document can still say the
app is down. `--strict` makes a state adapter saying `fail` or `unknown` a `BAD` line. It exits 1 when any is bad, an `--only`
id has no definition, or DIR can't be read or holds no definition (`BAD DIR: …`: a gate
that checked nothing never passes); it needs no systemd and writes nothing.

Adapters describe, the hub presents (SPEC.md → How a hub presents it): mark the headline
numbers `primary`, give metrics a `unit`, and put **labels** on metrics and checks that
are about one of several things (`endpoint=styles`): the hub turns those into a table
with a row per thing, without any display code anywhere.

### Services

`systemd.units` may also name long-running services (any unit that isn't `Type=oneshot`):
Caddy, a database, a daemon of your own. For each, the component gets an **active** check
and its uptime, automatic restarts and memory, labelled `unit=<name>` (a table in the
hub). When systemd restarts one after a crash, or it fails, beacon logs a `service` event
with the journal's last lines. Restarts you made (a deploy, `systemctl restart`) stay quiet:
log a deploy event for those.

**Probes** check a service the way a client would, from the box:

```json
{
  "id": "files",
  "title": "File store",
  "systemd": { "units": ["caddy.service", "dufs.service"] },
  "probes": [
    { "url": "https://files.example.com/", "expect": [200, 401] },
    { "name": "ssh", "tcp": "127.0.0.1:22" }
  ]
}
```

A `url` probe (`http://` or `https://`, redirects not followed) reports a **reachable**
check (the status must be in `expect`, default 200-399) and the response time; over HTTPS
also the **certificate** actually served: how long until it expires (warn under 14 days,
fail under 7) and whether clients would accept it. A `tcp` probe connects and reports
reachable and the time it took. Rows are labelled `probe=<name>` (default: the host). The
first probe's numbers are the component's headline. Every collect runs them (10 s limit
each).

### Jobs that aren't systemd units

Wrap them in `beacon exec`, from launchd, cron or by hand. It runs the command as it
would have run (output, exit code and signals pass through) and logs the run, with the
output's tail as the error when it fails (the run's `unit` is the command's name, never its
arguments):

```bash
beacon exec backup --trigger timer --limit 2h -- /usr/local/bin/backup.sh --full
```

`--limit D` is the job's time limit: the job runs in its own process group, and past D all
of it (a script and what it started) gets SIGTERM (SIGKILL 10 s later), and
the run is a failure, "timed out after D", exit 124. Give a job its limit here rather than
with `timeout(1)`. A SIGINT or SIGHUP to `beacon exec` (Ctrl-C, a closed terminal) logs the
run `cancelled`; a SIGTERM (`timeout`, systemd's `TimeoutStartSec`, `systemctl stop`) logs a
failure that says so: beacon can't tell a watchdog's from a stop, and a hung job read as
cancelled would reach nobody.

A definition for `backup` is optional (add one for a title, a schedule
(`schedule.interval`) or adapters). A run whose process vanished is logged as failed.

### Events

Reboots are logged by `beacon collect` (a new boot id). Log the rest where they happen:

```bash
beacon event deploy --component nightly-sync --title "v1.4.2" --detail "fix retry backoff"
beacon event config --title "raised the API quota"
beacon event note --title "ERP down for maintenance until 06:00"
beacon event change --title "rotated the ERP API key" --actor-kind person --actor max
beacon event deploy --component nightly-sync --title "v1.4.3" \
  --actor-kind agent --actor deploy-bot --ref "Commit=commit:4e1a2b7" \
  --link "Changes=https://example.com/compare/v1.4.2...v1.4.3"
```

`change` is a change to the box's setup that isn't a deploy or a config change (a key
rotated, an access allowed, a rule edited). `--actor-kind person|agent|unit --actor NAME`
says who made it; `--link TITLE=URL` and `--ref TITLE=KIND:ID` (kind `commit`, `alert`,
`incident`, `conversation` or `other`) say what it points to, at most 10 together. A value
over its limit (SPEC.md → Event) is refused, never cut short.

### The host

The built-in **`host`** component (Linux and macOS): load, memory, swap, disk, uptime,
with checks (warn at 85 % disk / 90 % memory, fail at 95 / 98). On Linux also: failed
systemd units that no component watches (warn, by name), kernel OOM kills in the last 24 h
(warn), and a pending reboot (`/var/run/reboot-required`: ok, warn once it has been
pending through 3 midnights UTC). The levels are in SPEC.md → The built-in host component.
`BEACON_HOST_FEED=off` turns it off.

## The box in short

`beacon brief` prints the box as a short Markdown summary for people and AI agents working
on it: each component's status with the reason (derived as the hub derives it, problems
first), its headline numbers, what's running, the next scheduled runs, and the last day's
runs and events (`--since 72h` for more). Times are RFC 3339 UTC. Point an agent's
instructions at it ("for the box's current state, run `beacon brief`") instead of pasting
status into its prompt.

## The API (schema 3)

`GET /v3/state` answers `{schema: 3, source, beacon, generated_at, box, log, components,
invalid}` with an `ETag`; `GET /v3/log?after=N&limit=N` the runs and events after a seq. Every
component carries its `class`, its `items` (at most 200: things to do or waiting, shown
and never judged) and, only while its state adapter fails, `reporting`. Schema 3 replaced
schema 2 outright (beacon v3.0.0): `/v2/*` is `404`, and a component file written by an
older beacon (without a class) is listed as invalid until its next collect or `beacon put`
rewrites it. SPEC.md has the shapes and the rules a hub applies.

## Install

### Linux (systemd)

```bash
git clone https://github.com/eemax/beacon /opt/beacon
/opt/beacon/install.sh --source <box-name> [--tunnel-token FILE --tunnel-address 10.249.x.y]
beacon token add lookout > /path/for/the/hub   # shown once
```

`install.sh` downloads the release binary (checksum-verified) for the box's architecture,
creates the `beacon` user, `/var/lib/beacon`, `/etc/beacon/{beacon.env,tokens,components.d}`
and the units, and starts them. Re-run it to update; it never touches tokens, definitions
or the log. `--binary ./beacon` installs a local build instead.

| Unit | What |
|---|---|
| `beacon.service` | `beacon serve` as user `beacon`, sandboxed (read-only filesystem, no capabilities) |
| `beacon-collect.timer` | `beacon collect` every minute, as root |
| `beacon-tunnel.service` | with `--tunnel-*`: cloudflared, outbound only, so the hub reaches the box with no open port; plus a drop-in that puts beacon on the tunnel address |

The tunnel is the only way in. The hub (a Cloudflare Worker) reaches beacon through the
box's tunnel over Workers VPC: one VPC Network binding, and per box one private `/32`
(from `10.249.0.0/16`) routed to that box's tunnel. No public hostname, no inbound port,
no DNS, works behind NAT. Cloudflare won't connect a Worker to loopback, so in tunnel mode
beacon listens on that private address, which exists only on the box (added to `lo`;
nothing routes to it from outside). On the hub, `lookout source tunnel <box>` creates the
tunnel, assigns the address and prints the token: pass them as `--tunnel-token` and
`--tunnel-address`.

### macOS (launchd)

No installer: on a Mac beacon runs as **the user**, as LaunchAgents, so it needs no root
except for one address. The binary is the release's `beacon-darwin-<arch>` (checked against
`SHA256SUMS`); the data and definitions live in the user's folders, set by the environment
(`BEACON_DATA`, `BEACON_ETC`, `BEACON_SOURCE`, `BEACON_LISTEN`), which a small wrapper on
`PATH` sets for every caller, so `beacon brief`, `put`, `run` and `exec` work from any shell
or job. The templates in `deploy/launchd/`:

| Job | What |
|---|---|
| `xyz.beacon.collect` (LaunchAgent) | `beacon collect` every 60 s: the `host` component (load, memory, disk, swap, uptime) and the definitions' state adapters |
| `xyz.beacon.serve` (LaunchAgent) | `beacon serve` on the tunnel address, kept alive |
| `xyz.beacon.addr` (LaunchDaemon, root) | only `ifconfig lo0 alias <address>/32` at boot: Cloudflare won't connect a Worker to loopback, and only root can add the address |
| cloudflared (LaunchAgent) | `cloudflared tunnel run` with `TUNNEL_TOKEN` in its environment from a secret store (never a file), outbound only |

Differences from Linux: there's no systemd, so a component's runs come from `beacon exec`
(wrap the job's `ProgramArguments`) or `beacon run --json` from the job itself, never from
`systemd.units`; adapters run as the user, not root, with the user's `HOME`, so they can use
the user's tools (a keychain-backed secret store, a CLI in `~/.local/bin`); LaunchAgents run
from the user's login on, so a Mac rebooted to the login window is unreachable until someone
logs in (the hub sees the box unreachable, its components as they last were).

## Commands

```
beacon collect [-v]                    update components and log new runs (every minute)
beacon exec <component> [--trigger T] [--limit D] -- <command> [args]
beacon event deploy|config|change|note --title T [--component C] [--detail D]
             [--actor-kind person|agent|unit --actor NAME] [--link TITLE=URL]... [--ref TITLE=KIND:ID]...
beacon run <component> --json FILE|-   log a finished run from a JSON document
beacon put <component> [flags]         write a component's state by hand (--class, --item;
                                       never reporting: that's beacon's)
beacon check --envelope|--served|--component|--adapter|--run|--definition FILE|-
                                       check a document of that kind (exit 0 valid, 1 invalid
                                       with the reason)
beacon check --definitions DIR [--only ID,...] [--strict]
                                       run each definition's adapters once and check them
beacon serve                           serve state and log (read-only HTTP API)
beacon log [--after N] [--limit N]     print log entries
beacon brief [--since 24h]             the box in short, as Markdown (for people and AI agents)
beacon token add|list|revoke [NAME]
beacon validate                        components, definitions and the log (class and reporting shown)
beacon version
```

Settings come from flags or the environment (`BEACON_DATA`, `BEACON_ETC`, `BEACON_LISTEN`,
`BEACON_SOURCE`, `BEACON_HOST_FEED`); the systemd units read `/etc/beacon/beacon.env`.
`beacon help` lists the defaults.

| Path | |
|---|---|
| `/etc/beacon/components.d/*.json` | definitions (root's) |
| `/etc/beacon/tokens` | SHA-256 hashes of the tokens that may read this box |
| `/var/lib/beacon/components/*.json` | each component's state |
| `/var/lib/beacon/log.jsonl` | runs and events (kept 90 days, at most 20,000 entries) |
| `/var/lib/beacon/state.json` | beacon's bookkeeping (seen invocations, runs in progress, boot id) |
| `/var/lib/beacon/good/*.json` | each state adapter's last good output (what a component shows while the adapter fails) |
| `/var/lib/beacon/cache/*.json` | a `state_every` adapter's last result |

## Security

- `serve` answers only `GET`/`HEAD` on `/healthz`, `/v3/state` and `/v3/log` (`/v2/*` is `404`), and reads
  only beacon's own files: regular files, no symlinks. Every request but `/healthz` needs
  a token; the tokens file stores only SHA-256 hashes.
- State and runs are status, not storage: never put secrets in them. A failed run's error
  is the journal's last lines, so keep secrets out of your jobs' output. As a net, beacon
  masks what looks like one (URL passwords, `Bearer …`, `password=…`, `api_key=…`, well-known
  key shapes, its own `bcn_` tokens) in output tails, journal lines and adapters' stderr
  before it stores them (`internal/redact`).
- Writing is local only (`collect`, `exec`, `event`, `run`, `put`). Adapters run as root,
  so only root can add definitions.

## Develop

```bash
go test -race ./...
go vet ./... && GOOS=linux go vet ./... && gofmt -l .
go build ./cmd/beacon
```

Releases: push a `vX.Y.Z` tag; CI builds linux/darwin × amd64/arm64 with `SHA256SUMS`.

## License

MIT, see [LICENSE](LICENSE).
