# beacon v3: what a box tells its hub

A **box** runs beacon. beacon knows the box's **components** (the things you care about on
it: a nightly integration, a report job, a backup, the host itself) and keeps:

- **state**: what each component is now (gauges, checks, items, a schedule, a run in
  progress), a snapshot that's overwritten;
- **a log** of **runs** (every execution of a component's job) and **events** (reboots,
  deploys, config changes, other changes, notes), append-only.

A hub ([lookout](https://github.com/eemax/lookout)) reads both over beacon's read-only HTTP
API: the state on every poll, the log from where it left off, so it sees every run exactly
once. The design behind this is lookout's `docs/design.md`.

For people and agents building apps: [APPS.md](APPS.md) (what to expose, which numbers).

**Producers describe, hubs present.** Nothing here says how to draw anything; it says what
things are (a class, units, labels, headline numbers, outcomes, schedules, items), and the
hub derives the display and what reaches a person from that, the same way for every
component.

## The levels

A status (a component's own, or a check's) is one of `ok`, `warn`, `fail`, `unknown`.
Two of them carry a promise, the same for every component:

> `fail` means what this component is for is not happening now; `warn` means it works, and someone should look within days; anything else is a metric.

So a producer marks `fail` only when the thing people rely on is broken right now (the
backup didn't happen, the site is down), and `warn` for what can wait a few days (an
outdated dependency, a certificate expiring in two weeks, a cost over its usual). A number
that is merely interesting (a size, a count, a spend) is a gauge, never a status. `unknown`
means it couldn't tell; a hub shows it as it is.

## Classes

Every component has a **class**, which says what its levels mean to a hub:

| Class | What it is | Leads to a failure (the owner is told) | Leads to a suggestion (someone looks within days) |
|---|---|---|---|
| `service` (the default) | something people rely on: a job, a service, a backup, the host | a `fail` status or check · the latest run failed (until a later run succeeds) · a missed run · stale state · `reporting` past the hub's bound | every `warn` · a cancelled run · `reporting` |
| `advisory` | advice about the box: a doctor's findings, outdated software, a cost note, a coverage gap | never | anything not ok: a `fail` or `warn` status or check, a failed, cancelled or missed run, stale state, `reporting` |
| `list` | a list of things (work to do, things waiting on someone), held in `items` | never | as `advisory` |

Items are never judged: they're shown as a list on any class, and the ones marked
`waiting` are what waits on the box's owner. The class is the producer's to say (in a
definition, or in what it writes through `beacon put`); left out, it's `service`.

## Common shapes

**Metric** (a gauge of the state, or a stat of a run):

| Field | Required | Rules |
|---|---|---|
| `key` | yes | `[a-z0-9][a-z0-9._-]*`, at most 64 characters |
| `value` | yes | a finite number |
| `label` | no | at most 100; sentence case, without the component's name (`New records`). Hubs fall back to the key |
| `unit` | no | at most 16: `count`, `percent` (0-100), `bytes`, `s`, `ms`, a currency code (`usd`, ISO 4217), or anything else (shown after the value) |
| `labels` | no | at most 4 `{"name": "value"}`: which of several things it's about (`{"endpoint": "orders"}`). Names like keys, values 1-64 characters without `, = { }` |
| `primary` | no | `true` for a headline number (at most 6 per list) |

A metric's identity is its key plus its labels (`records.new{endpoint=orders}`); each may
appear once per list.

**Check:** `name` (1-100), `status` (`ok`, `warn`, `fail`, `unknown`), optional `detail`
(at most 500) and `labels`.

**Link:** `title` (1-100) and `url` (`http(s)://` with a host, at most 500).

**Item** (one thing in a component's list):

| Field | Required | Rules |
|---|---|---|
| `id` | yes | 1-64 code points with no control characters; unique within the component; stable, so a hub can follow the item from one state to the next |
| `title` | yes | 1-200 |
| `since` | no | when it began (RFC 3339) |
| `status` | no | `ok` or `warn` (`warn` = flagged) |
| `url` | no | where to act on it, by the Link rules (`http(s)://` with a host, at most 500) |
| `waiting` | no | `true`: it waits on a person, the box's owner (leave it out otherwise; `false` is refused) |
| `detail` | no | at most 500 |

**Lengths** ("at most 100") count Unicode code points, not bytes. A document beacon reads
(a component, an adapter's output, a run, a definition) is at most 256 KiB.

**Times** are RFC 3339 strings; **durations** are like `90s`, `5m`, `26h`, `1h30m`. A time
inside free text (a summary, a check's detail, an error) is also written as RFC 3339 UTC
(`2026-10-23T06:58:12Z`), never as an age: hubs show it like their own times ("2 min ago",
the exact time in the reader's time zone on hover).

**Never put secrets in anything beacon serves.**

## Component (state)

```json
{
  "id": "nightly-sync",
  "class": "service",
  "title": "Nightly sync",
  "group": "Integrations",
  "description": "Pulls yesterday's orders from the ERP into SQLite.",
  "updated_at": "2026-10-22T11:02:00Z",
  "expect_every": "10m",
  "schedule": { "next_at": "2026-10-23T01:00:00Z", "grace": "1h", "every": "daily at 01:00 UTC" },
  "running": { "id": "4f1c…", "started_at": "2026-10-22T01:00:02Z", "trigger": "timer" },
  "status": "ok",
  "summary": "12 endpoints, 364,972 records",
  "gauges": [ { "key": "records", "label": "Records", "value": 30538, "unit": "count", "labels": { "endpoint": "orders" } } ],
  "checks": [ { "name": "healthy", "status": "ok", "labels": { "endpoint": "orders" } } ],
  "links": [ { "title": "Files", "url": "https://example.com/files/" } ],
  "items": [ { "id": "order-1042", "title": "Order 1042 has no customer", "since": "2026-10-21T08:00:00Z", "status": "warn", "waiting": true } ]
}
```

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | `[a-z0-9][a-z0-9._-]*`, at most 64; stable |
| `class` | served: yes; written: no | `service`, `advisory` or `list` (Classes above). What a producer writes may leave it out (`service`); beacon always serves it |
| `title` | no | display name (at most 100) |
| `group` | no | a heading to group components under (at most 50), e.g. `Integrations`, `System` |
| `description` | no | one sentence: what it is (at most 300) |
| `updated_at` | yes | when this state was written |
| `expect_every` | no | longest normal gap between state updates; past it the state is **stale** |
| `schedule` | no | for components that run on a schedule: `next_at` (the next expected start), `grace` (how late a start may be before it counts as **missed**, default `1h`), `every` (human description, at most 100) |
| `running` | no | a run in progress: `id`, `started_at` (required), `trigger` |
| `status`, `summary` | no | the producer's own verdict (The levels) and one line (at most 500) about the state |
| `gauges` | no | at most 100 metrics: values now |
| `checks` | no | at most 50 |
| `links` | no | at most 10 |
| `items` | no | at most 200, on any class |
| `reporting` | served only | written only by beacon, below |

**`reporting`** says the component's own reporting is broken, not the component:

```json
"reporting": { "error": "state adapter failed: exit status 1: database is locked",
               "since": "2026-10-22T10:41:00Z", "last_good_at": "2026-10-22T10:40:00Z",
               "seq": 813 }
```

| Field | Required | Meaning |
|---|---|---|
| `error` | yes | why, 1-500 |
| `since` | yes | when it first failed, this time |
| `last_good_at` | yes | when the adapter last printed a valid document, or `null` if it never has |
| `seq` | no | positive integer: this box's log sequence of the failure note for this component's current reporting error (`state_adapter_failed` or `definition_invalid`) |

The note's `at` can be later than `since`, e.g. when beacon first logs an outage
already in progress at upgrade. Use `since` for duration and `seq` for the link,
never a run adapter's sequence or a timestamp match. Older components and those
whose note is still pending can omit `seq`. A later collect can supply it for
the same outage; the hub may also read the matching note after the component.

`reporting` is present only while the component's state adapter fails (an error, a timeout, a
non-zero exit) or prints an invalid document, or while its definition is invalid, and gone
at the next valid one. Meanwhile beacon's own parts stay current: the runs, `schedule`,
`running`, the services' and the probes' gauges and checks.

The rest of the component is the adapter's last good output (`status`, `summary`, its
gauges, checks, links and items) only until `last_good_at` + `expect_every`: a reading no
older than the component may go without an update. After that, and when there was none, it
is `status: unknown` with none of the adapter's parts, so an old reading is never served as
current. An invalid definition is the same: the component stays (its id, class, title,
group, description and `expect_every` as they were), `unknown`, with `reporting` saying why,
until the file is fixed or deleted.

A hub reads `reporting` as "reporting broken": a suggestion, not the component failing, for
a bound of the hub's own (lookout: 2 h from `since`, as for a source's reporting broken).
Past it, on a component of class `service`, it is a failure: a report that has been broken
that long may be hiding an outage.

beacon adds its own check `beacon` (`warn`) while a run was logged without its run
adapter's part or a timer in the definition isn't scheduled, with the reason in its detail.

## Log entries

The log's entries are as in schema 2. Every entry has `seq` (a positive integer, increasing
by one per entry on this box, never reused) and `type`.

**Run** (written when the run ends):

```json
{
  "seq": 812, "type": "run", "component": "nightly-sync", "id": "4f1c…",
  "started_at": "2026-10-22T01:00:02Z", "ended_at": "2026-10-22T01:02:06Z",
  "outcome": "success", "trigger": "timer", "exit_code": 0, "unit": "nightly-sync.service",
  "summary": "delta fetch: 1,851 records, 697 new, 927 changed",
  "stats": [
    { "key": "records.new", "label": "New records", "value": 697, "unit": "count", "primary": true },
    { "key": "records.new", "label": "New", "value": 17, "unit": "count", "labels": { "endpoint": "orders" } }
  ],
  "artifacts": [ { "title": "Report", "url": "https://example.com/report.xlsx" } ]
}
```

| Field | Required | Meaning |
|---|---|---|
| `type` | in the log | `run` |
| `seq` | in the log | the entry's place in the log |
| `component` | in the log | the component's `id` (`beacon run` takes it from its command line) |
| `id` | in the log | unique per box (systemd's InvocationID, or a random id): `[A-Za-z0-9][A-Za-z0-9._:-]*`, at most 64 (`beacon run` makes one up when it's missing) |
| `started_at`, `ended_at` | yes | `ended_at` not before `started_at` |
| `outcome` | yes | `success`, `failure` or `cancelled` (stopped by someone: `systemctl stop`, Ctrl-C). A job a time limit stopped (it hung) is a `failure` |
| `trigger` | no | `timer`, `manual`, `boot`, `dependency`, `other` |
| `exit_code` | no | the process's exit status, an integer (128 + the signal when killed); absent when its main command never ran (an `ExecStartPre` failed) |
| `unit` | no | the systemd unit or command that ran (at most 200) |
| `summary` | no | one line (at most 500) |
| `stats` | no | at most 100 metrics: what the run produced |
| `error` | no | why it failed, at most 2000 characters (the end of its output if nothing better; beacon masks what looks like a secret in what it took from output) |
| `artifacts` | no | at most 10 links: what it made |

**Event:**

```json
{ "seq": 813, "type": "event", "id": "b7…", "at": "2026-10-22T00:00:41Z", "kind": "reboot",
  "component": null, "title": "Rebooted", "detail": "kernel 6.8.0-146 → 6.8.0-147" }
{ "seq": 814, "type": "event", "id": "c9…", "at": "2026-10-22T09:14:03Z", "kind": "deploy",
  "component": "nightly-sync", "title": "nightly-sync 4e1a2b7", "detail": "retry on 429",
  "actor": { "kind": "agent", "name": "deploy-bot" },
  "links": [ { "title": "Commit", "ref": { "kind": "commit", "id": "4e1a2b7" } },
             { "title": "Changes", "url": "https://example.com/compare/3f0c9d1...4e1a2b7" } ] }
```

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | unique per box, at most 64 |
| `at` | yes | |
| `kind` | yes | `reboot`, `deploy`, `config`, `note`, `service` (a long-running service crashed, or failed), `change` (a change to the box's setup that isn't a deploy, a config change or a service event: a key rotated, an access allowed, a rule edited) |
| `component` | no | the component it's about, or null for the whole box |
| `title` | yes | at most 200 |
| `detail` | no | at most 2000 |
| `actor` | no | who made the change: `kind` (`person` a human, `agent` an AI agent or automation acting for someone, `unit` a systemd unit or job) and `name` (at most 100). Leave it out when nobody did (a reboot, a crash) or nobody knows |
| `links` | no | at most 10: what the event points to, each with a `title` (at most 100) and exactly one of `url` (`http(s)://` with a host, at most 500) or `ref` (`kind`: `commit`, `alert`, `incident`, `conversation` or `other`; `id`: at most 200), for things that live elsewhere and have no URL of their own |

A ref names a thing in the producer's world (a commit hash, a hub's alert or incident id, an
agent's conversation); a hub that knows where such things live may turn it into a link, and
shows it as text otherwise. An event kind is always a token, `[a-z][a-z0-9-]{0,31}`: a hub
accepts any such token and shows an unknown one as it is, while beacon writes only the
kinds listed here.

The box keeps the log for 90 days (at most 20,000 entries).

## Adapters and definitions

A **definition** (`/etc/beacon/components.d/<id>.json`, root's) says what a component is
and where its data comes from:

| Field | Required | Rules |
|---|---|---|
| `id` | yes | a component id, the file's name without `.json`; not `host` |
| `class` | no | `service` (the default), `advisory` or `list` |
| `title`, `group`, `description`, `expect_every` | no | as in the component |
| `systemd` | no | `units` (required, at least one), `timers`, `trigger` (`manual`, the default, or `dependency`, for runs no timer started) |
| `schedule` | no | `every` (words, at most 100), `grace` (a duration), `interval` (a duration: without timers, the next run is the last start plus this) |
| `probes` | no | at most 10, each a `url` (`http(s)://`, no credentials; `expect`: HTTP statuses that count as up, default 200-399) or a `tcp` (`host:port`), with an optional `name` (1-64 characters without `, = { }`, unique) |
| `state` | no | the **state adapter**: an executable, run every collect |
| `state_every` | no | a duration: run the state adapter at most this often (needs `state`) |
| `run` | no | the **run adapter**: an executable, run once per finished run |

The **state adapter** prints one JSON object, what the component is now: `{"status",
"summary", "gauges", "checks", "links", "items"}`, each optional, by the component's rules.
`class` and `reporting` are invalid there (the class is the definition's, reporting is
beacon's), as is any other field.

The **run adapter** gets the finished run in its environment (`BEACON_COMPONENT`,
`BEACON_RUN_ID`, `BEACON_RUN_UNIT`, `BEACON_RUN_OUTCOME`, `BEACON_RUN_EXIT_CODE`,
`BEACON_RUN_STARTED_AT`, `BEACON_RUN_ENDED_AT`) and prints what that run did: `{"summary",
"stats", "artifacts", "error"}`, each optional (`{}` when it has nothing for this run).
beacon adds that to the run systemd saw, and the result is checked as a run. **A run adapter
only reads**: it may be run again for the same run, or for a made-up one, without harm (so a
check may run it once).

Every adapter runs with no arguments, as root, within 30 s. What it prints is checked: a bad
state adapter's document is the component's `reporting`; a bad run adapter's never costs
the run (it's logged as systemd saw it, and the `beacon` check warns until the adapter
works again).

## Documents and how to check one

Each document beacon reads or serves is of one **kind**, and `beacon check` validates one
document of a kind:

| Kind | What it is | Flag | Read by a hub | Written by a producer |
|---|---|---|---|---|
| envelope | a whole `/v3/state` answer | `--envelope` | yes | |
| served | a component as a hub is served it: `class` required, `reporting` allowed | `--served` | yes | |
| component | what a producer writes through `beacon put`: `class` optional, `reporting` refused; `id` and `updated_at` may be left to `beacon put` (the command's id, the time now) | `--component` | | yes |
| adapter | a state adapter's output | `--adapter` | | yes |
| run | a run: a log entry, a run adapter's output added to the run it was given, or `beacon run --json`'s document | `--run` | yes | yes |
| definition | a `components.d` file | `--definition` | | yes |

```
beacon check --envelope|--served|--component|--adapter|--run|--definition FILE|-
beacon check --definitions DIR [--only ID,...]
```

`beacon check --<kind> FILE|-` reads the document from FILE (or stdin for `-`), exits 0 when
it is valid and 1 when it isn't, printing the reason. For `--definition` with a FILE, the id
must also match the file's name. A run may leave out `type`, `seq`, `component` and `id`
(what `beacon run` takes; it fills them in); every entry in the log has them.

`beacon check --definitions DIR [--only ID,...]` checks each definition in DIR (only the
listed ids with `--only`): the file as a definition, then it runs its state adapter once and
checks what it prints as adapter output, and its run adapter once, for a made-up successful
run that started and ended now, and checks the result as a run. It prints `ok <id>` or
`BAD <id>: <why>` per definition, writes nothing (no component, no log entry), and exits 1
on any BAD or an `--only` id with no definition. An app runs `beacon check --adapter` in its
own tests and the box runs `beacon check --definitions` at deploy, so a change that would
break a report is refused before it's installed. The check has to run against the staged new
definitions, adapters and app (a DIR holding them, whose commands call the staged app), not
the installed ones: those call the old version and would pass whatever the new one breaks.

Unknown fields are invalid in every kind beacon checks, so a typo fails loudly. A hub
ignores fields it doesn't know in what it reads (envelope, served, run), so a new optional
field can appear within schema 3 (Versioning).

## The built-in host component

Every box has a component `host` (class `service`, group `System`; Linux and macOS) for the
box itself. Its gauges are load, memory, swap, disk and uptime, plus on Linux
`units.failed` and `oom.kills` (since boot). Its checks, each read cheaply on every collect
(once a minute):

| Check | Where | ok | warn | fail |
|---|---|---|---|---|
| `disk` | all | below 85 % used | from 85 % | from 95 % |
| `memory` | all | below 90 % used | from 90 % | from 98 % |
| `units` | Linux (systemd) | no failed unit | a failed unit no component watches, named in the detail | — |
| `oom` | Linux | no kernel OOM kill in the last 24 h | one or more in the last 24 h: how many, when the last was seen, what was killed when the kernel log says | — |
| `reboot` | Linux (`/var/run/reboot-required`) | none pending, or pending for fewer than 3 nights | pending through 3 midnights (UTC) or more: the box's own reboots aren't happening | — |

`units` leaves out the units a component's definition names (`systemd.units`,
`systemd.timers`): their component already shows them failing. It also leaves out the
transient units `systemd-run` makes (`run-*.service` and `run-*.scope`): they belong to
whoever ran them, not to the box. A reboot's `detail` gives when it became pending (RFC
3339) and the packages asking for it.

## HTTP API

`beacon serve` listens on `127.0.0.1:7600` (in tunnel mode on the box's private tunnel
address). Every request except `/healthz` needs `Authorization: Bearer <token>`; only
`GET`/`HEAD` are answered.

**`GET /v3/state`** (with `ETag`; `If-None-Match` → `304`), an envelope:

```json
{
  "schema": 3,
  "source": "box-1",
  "beacon": "v3.0.0",
  "generated_at": "2026-10-22T11:02:10Z",
  "box": { "os": "Ubuntu 24.04.5 LTS", "kernel": "6.8.0-147-generic", "arch": "amd64",
           "boot_at": "2026-10-22T00:00:30Z" },
  "log": { "first_seq": 1, "last_seq": 813 },
  "components": [ { "id": "host", "class": "service", "...": "..." } ],
  "invalid": [ { "file": "broken.json", "error": "…" } ]
}
```

| Field | Required | Meaning |
|---|---|---|
| `schema` | yes | `3` |
| `source` | yes | the box's name, as the hub knows it (1-64) |
| `beacon` | yes | beacon's version (1-64) |
| `generated_at` | yes | when this answer was made |
| `box` | yes | `os`, `kernel`, `arch` (each optional), `boot_at` (optional) |
| `log` | yes | `first_seq` and `last_seq`: the log's bounds (0 and 0 while it's empty) |
| `components` | yes | served components, each id once |
| `invalid` | yes | files beacon couldn't read as a component or definition: `file` and `error` |
| `desk` | no | one deployment's aggregate telemetry and observed collect times (below) |

**Desk (opt-in).** A local adapter publishes `components/desk.snapshot` by atomic
replacement. It is one UTF-8 JSON object, at most 1 MiB (1,048,576 bytes), in a regular
file, never a symlink. Only the deployment with this adapter opts in. Missing, unreadable,
oversize or malformed snapshots simply omit `desk`; they do not become invalid components.
The object contributes to the state ETag, never to `/v3/log`.

The adapter owns the contents: typically `services` and `timers` (unit observations),
`mail` (counts), `disk` (space by category), `host` (resource use) and `at` (sample time,
Unix seconds). Only aggregates, never paths, personal data or payloads: beacon forwards
these and any extension fields without filtering. Two keys are reserved and replaced by beacon:

- `ticks`: up to 90 actual `beacon collect` start times in Unix seconds, oldest first.
  Collect persists the latest observation per UTC minute in `components/.desk.ticks`
  under its bookkeeping lock. Missed minutes stay missing. Neither polls nor estimates
  add ticks.
- `next`: the next `beacon-collect.timer` due time in Unix seconds as observed at collect,
  or the last tick plus 60 when unavailable. It can be overdue. Before the first observed
  collect (or with unreadable history), `ticks` is empty and `next` is 0.

**`GET /v3/log?after=<seq>&limit=<n>`**: entries with `seq > after`, oldest first, at most
`limit` (default and maximum 500):

```json
{ "entries": [ { "seq": 812, "type": "run", "...": "..." } ], "first_seq": 1, "last_seq": 813 }
```

A hub keeps the last `seq` it stored and asks for more while `last_seq` is ahead. If its
`after` is older than `first_seq - 1`, entries were pruned before it saw them (a gap it
can note).

`GET /healthz` → `ok`. Anything else is `404`, `/v2/*` and `/v1/*` included.

## How a hub presents it (what producers can rely on)

- **Lanes**: what a component's class and levels lead to (Classes): a **failure** reaches
  the owner; a **suggestion** waits for someone (a person or an agent) to pick it up within
  days; everything else is shown and charted, and never reaches anyone. Each is shown with
  its reason.
- **Reporting broken**: a component's `reporting` reads as its reporting broken, a
  suggestion, not the component failing, until the hub's bound (lookout: 2 h); past it, a
  `service` component's is a failure. Its runs, services and probes are judged meanwhile. An answer that isn't schema 3 reads as the whole source's reporting broken.
- **Status per component**, worst of: latest run failed (until a later run succeeds) ·
  **missed** (`schedule.next_at + grace` passed with no run started) · a check failing or
  warning · **stale** state · the producer's `status`. Always shown with its reason.
- **Items** as a list per component, never judged; the `waiting` ones as what waits on the
  owner, `warn` ones flagged, each with its link.
- **Headline numbers**: `primary` metrics (stats of the latest run first, then gauges), as
  tiles; with none marked, the first unlabelled ones.
- **Tables from labels**: metrics with labels group by label *names* into a table: a row per
  label value, a column per key (header = its `label`); checks with the same labels become
  that table's status column.
- **History**: run stats chart one point per run, compared with the median of earlier runs
  ("3× usual"); gauges chart over time.
- **Units** decide formatting everywhere; `links` and `artifacts` become buttons.
- **Events** go on the timeline with their actor ("deploy by agent deploy-bot"); their links
  are clickable (a ref where the hub knows where it points, else its text). Events can be
  filtered by kind and by actor, so "what changed in the 2 h before this broke" and "what
  did this agent do" are one filter each.
- **Group** headings order the components; within a box, problems first.

## Versioning

`schema` changes only when a reader would break. New optional fields, and new values of an
enumeration such as an event's `kind`, may appear within schema 3: a hub shows a kind it
doesn't know as it is, and ignores fields it doesn't know.

Schema 3 since beacon v3.0.0: classes, items, `reporting`, the document kinds and
`beacon check`, under `/v3/state` and `/v3/log`. It replaced schema 2 (`/v2/state`,
`/v2/log`) outright: no hub reads 2, and beacon v3 serves only `/v3`. Schema 2 replaced v1
(`/v1/feeds`, feed documents) in beacon v2.0.0.

## Activity v1 · the journal

This is independent of the v3 state feed. The existing
runs, events, schedules and telemetry remain readable. No new writer in the middle.
Logically each machine owns a complete local journal. A producer's durable native
record remains authoritative. Adopt an existing write or project it once by stable
identity, including old history. Retain local journal segments independently of
the bounded poll feed. The hub is a rebuildable index. Never expand what serve
may open.

One UTF-8 JSON object per line, one event per id, below 4 KiB. Same envelope as
hindsight.telemetry/1. A tool keeps its native identity across hook and backfill.
The public projection is a strict subset plus operational fields.

| Field | Meaning |
|---|---|
| v, id | 1 and a globally stable event id, derived from the original machine, producer, stream generation and native record identity. Never the receive time or a relay's sequence. |
| ts, machine, src | UTC RFC 3339 milliseconds when it happened, original box, original reporter. |
| component, kind, outcome, code | Stable subject, event kind, result and producer reason code. Readers localise codes. No free text. |
| ref | Native stream alias and positive line number within an immutable generation. No path or contents. |
| cause | Optional event id for direct evidence. A nearby timestamp is never a cause. Return broken links as missing. |
| run, intent, session, incident, agent | Optional opaque references to the work, diagnosis or narrative. The same ids work as filters. |
| slot, reset | Optional due time or pool reset as UTC instants. A miss is a fact about one due slot. A later success does not erase it. |

An adapter projects only validated identifiers, enumerated codes, bounded numbers
and times, masks before writing and rejects unknown payload fields. Never include
commands, arguments, prompts, mail, paths, raw errors, secrets or arbitrary verdict
text. Rejects leave a safe gap reason. Private records stay at source.

Each append stream has a generation and contiguous sequence, independent of ts.
Readers acknowledge only durable contiguous prefixes. A repeated identical id
is a no-op. A different payload under the same id is a conflict, never an
overwrite. Interrupted tail writes wait. Recover by replay from the source, never
by discarding through the last timestamp. Expose coverage separately per source
(from, through, holes and reason), clipped to the requested half-open interval.
Through comes from an explicit producer checkpoint, never the newest event.
Unknown prefixes, missing sources and unrecoverable spans stay visible even on
an empty answer. An inactive laptop is incomplete without becoming a failure.

A read returns items sorted by (ts,id), next, more, coverage and gaps. Pagination
pins a snapshot. A trace follows ids across boxes and beyond the selected window
with missing edges explicit. Local and combined reads use exactly the same fields.
Schedules name the owner, original clock, zone, cadence, next (exact, estimate or
unknown), last observed result, last failure and outstanding late or failed slot.
Activity summaries group by subject and explicit incident or run, retain counts
and drill back to these same records. Summary folding never drops a journal entry.

### Ownership and retention

The telemetry/1 envelope fields shared on both sides are v, id, ts, machine,
src and kind. Private local extensions never cross the projection. Preserve
telemetry identity through merge before mapping it to the journal id. Never
derive an actor from the collector, credentials or temporal proximity. Where
the source explicitly records one, actor is an optional enumerated role.
A trace returns items only by cause edges. Separately return nearby changes
(land, deploy, config, restart and other recorded changes) within five minutes
either side of the chain, with that search's own bounds and gaps. Exclude
the chain itself. An incomplete neighbourhood cannot invalidate a known edge.

Rolling budgets at the checkpoint clock are 30 days of journal and
local index on each machine, 30 days of detail in the hub, 180 days of daily
counts by machine, component and outcome in the hub. Expire immutable segments
only after their summary is durable or an unrecoverable gap is recorded. No
deletion from the original producer records. An interval wholly before detail
retention is gone (410, CLI not_found with exit 3 and the earliest instant).
A straddling read includes a gone gap. Summaries cannot restore individual
events or certify continuous coverage. A never-seen source is unknown.

### Activity/1 contract

All times are RFC3339 UTC strings with milliseconds. Event JSON is exactly
`{v:1,id,ts,machine,src,component,kind,outcome,code,ref:{stream,line}}`
plus optional string fields run, intent, session, incident, agent, actor, cause,
slot, reset, monitor and supersedes. Stream is a stable public alias, line a positive integer.
Identifiers are restricted to ASCII letters, digits and . _ - : @ (up to 160
characters, 64 for component/src/code). id is opaque and globally unique.
Machines are mini, macbook, ysera, cloudflare. Actor is a recorded role from
max, operator, agent, conductor, harness, mind, session, ccmd, system, lookout.
Kinds are run, change, miss, page, edit, check, start, pause, resume, tool, land,
adapter, deploy, drift, config, restart, prompt, compact, subagent, session, end,
decision, recovery, event. Outcomes are ok, stopped, missed, sent, restored,
recovered, started, paused, resumed, landed, warning, failed, deployed, unknown,
cancelled, dispatched, running, held and skipped. Codes are producer constants (lowercase identifiers only).
Lookout incident ids retain the condition key and opened_at. A hub page
points at a specific observed failure, never at a nearest neighbour guessed
from its timestamp. A missing edge remains unknown.

A producer returns its safe observations together with the schedules it owns.
A job is `{id,machine,component,src,owner,cadence,tz,next,estimated,last,failure,state}`.
id is machine.component or a stable variant for parallel schedules. next is
nullable, last and failure are nullable Activity events, state is late, failed,
ok, never, dispatched, running, held, skipped or unknown. A known late job retains its expected slot on failure.
Owner and cadence are safe public labels, never user-entered reminder text.
Coverage entries are `{machine,src,from,through,holes:[{from,until,reason}]}`.
Gaps flatten this into `{machine,src,from,until,reason}` for the requested span.

Lookout exposes GET /api/v1/activity and /api/v1/schedule on both read doors.
Lists return {since,until,items,complete,coverage,gaps,next,more}. Event list
parameters are since, until, around, within, box, src, component, run, intent,
incident, agent, actor, session, kind, outcome, cursor, limit and all=1. A
single id= returns its event, trace= returns a list plus missing ids and a
separate nearby list. Schedule takes box and component. The CLI mirrors these
as lookout event list|get|trace and lookout schedule list, all with --json
and --local. The hub ingest door is separate, scoped to a single machine,
and never reads through a write credential. Beacon serve is unchanged.

### Installed producers and projection rules

- The two Macs and ysera project Beacon schema 3 runs and events into
  Activity/1. A ref line in this stream is the Beacon sequence. A change in
  a component's local health is a state observation with the update instant
  in milliseconds as its receipt. Check codes come from a fixed dictionary.
  State, definition and run adapter failure and recovery edges are ordinary
  v3 note events with constant title and detail pairs (APPS.md). Pair only
  within a particular adapter on one component.
- On a Mac the journal adopts author, conductor, dreaming, hindsight
  (record and telemetry/1), ccmd (log, ledger and dispatch receipts) and
  portal (gate, test receipts, worktree warnings and report snapshot).
  These sources keep their own native records. The journal writes the
  public envelopes and per-source checkpoints in one local transaction.
  A clock observation is a direct Activity/1 write with a local receipt
  number. Schedules remain owned by launchd, systemd, ccmd and the conductor.
- On Cloudflare the hub projects deploys, condition observations, sends,
  edits, closes and accepts. A ref line here is the source table's row id.
  Incident ids alone may include a slash between the source and component
  in a Lookout condition key. A mutable upstream condition is sampled at
  open and at page time. Recovery never rewrites that evidence.
- The transport sends an ordered array of envelopes (one compact JSON
  value per journal row). A batch names machine, generation, after, seq,
  stamp, events, jobs and sources. A sender retries the identical pending
  page until acknowledged, including after a restart. Only the final page
  carries the inventory and coverage. No report advances past a lost page.
  Expiry uses occurrence time, including on replays. An old generation
  never replaces the current generation automatically.

### Evidence and replay

A durable clock invocation uses one opaque run id across its start, dispatch
and result. Dispatched means handed to the worker. It is never evidence that
work finished. Outcomes and job states also admit dispatched, running, held
and skipped. A hold belongs to a slot. A receipt stream has a durable position
committed with the facts. A lost cursor or missing result is unknown. Inventory
and the last forecast cannot certify history. A missed slot is a single clock
fact. A Lookout condition about it is a check which can point to that fact
by explicit machine, clock, job and slot. A systemd miss can carry monitor,
the single Beacon component id explicitly bound to the timer. Ambiguous
matches cannot supply a cause. A suggestion has no incident id.
A pending close is not recovery. Only positive evidence establishes recovery.

A cursor includes a fingerprint of the clipped coverage as well as the
append ceiling. A changed fingerprint invalidates it with conflict. The hub's
summary=1 response provides counts and notable rows together and a snapshot
for opening the full window. Invalidated reads restart from the first page.
The reporter stays in src. For a deployment component identifies the
validated app that changed, even if its owner also deployed another app.

Telemetry corrections alone can include supersedes, the preceding immutable
event id for the same native identity and machine. Retain each version for
id reads. Lists, filters and counts select only the version current at the
snapshot ceiling. Retain the replacement link until the older occurrence
expires even when the corrected event moves earlier. An identity cannot fork.

### Expired corrections and large checkpoints

A transport receipt in events may instead be `{"retire":"<prior telemetry id>"}`.
This is a suppression marker for a correction whose own occurrence has aged
out before its predecessor. It counts once in wire order. It carries no
expired detail and may suppress only that sender's own telemetry. Receipt
watermarks never decrease when details expire.

An oversized tail may send a checkpoint in numbered parts. Each page carries
an empty inventory and sources, plus `checkpoint` with an opaque id, zero-based
part, final flag and a validated fragment with sources and jobs. Repeated
source headers share identical bounds and partition their holes. The sender persists the next part and replays the identical
pending page after lost acknowledgement. Only complete, validated assembly
can replace inventory or advance coverage. Parts do not consume event sequence.
