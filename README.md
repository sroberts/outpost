<p align="center">
  <img src="docs/outpost-header.jpg" alt="Outpost: supervise your own services" width="100%">
</p>

# Outpost

Run your own apps from one binary, behind one login.

Pre-1.0 and changing quickly · macOS and Linux, arm64 and amd64 · [MIT](LICENSE) · [project page](https://sroberts.github.io/outpost/)

You run a handful of apps on a Mac mini or a Linux box. You want them
restarted when they crash, backed up, kept up to date and reachable from your
phone. That usually means Docker, a reverse proxy, an identity provider and a
few cron jobs. Outpost does it with one TOML file per app and one static
binary that is the daemon, the CLI, a terminal dashboard and the login front
door.

The manifest is the source of truth: you declare services as TOML files, and
`outpost` reconciles what is running to match. Process supervision is Outpost's
own code; `launchd` or `systemd` only keeps the Outpost daemon itself alive.

## Why

- **One file to copy onto a machine.** The supervisor, CLI, dashboard and
  login gateway are one statically linked binary. The SQLite driver is pure Go,
  so there is no cgo, and there is no container runtime: each app runs as a
  plain process in its own process group.
- **Updates that undo themselves.** `outpost update` backs up the app's data,
  checks the release against its checksums and swaps the binary in. If the
  healthcheck doesn't pass twice in a row, the old binary and manifest go back.
- **Your apps never write a login page.** People sign in once at the portal.
  Each request an app receives names the user in `X-Outpost-*` headers and an
  Ed25519-signed token valid for 60 seconds. Outpost strips any identity
  headers a client sends before anything else.
- **A tailnet address per app, with no way around the login.** With Tailscale
  on, each app gets its own node, in its own child process, and with the
  gateway on, every request to that node goes through the login first.

## Features

- **Supervision:** restarts after a crash or a failed healthcheck, with backoff
  up to five minutes and a grace period for slow starters.
- **Install and update from GitHub:** `outpost add owner/repo` picks your
  platform's release asset and checks its checksum; `outpost update` does one
  app or all of them, and Outpost itself, with rollback.
- **Backups:** plain `tar.gz` archives of each app's data, scheduled with a
  launchd job or systemd timer.
- **Login gateway:** one sign-in for every app, per-app allow rules, security
  keys, and scoped access tokens for scripts and MCP clients.
- **Tailscale and Funnel:** a tailnet address per app, or put only an app's
  webhook paths on the internet.
- **Event bus:** embedded NATS JetStream with CloudEvents 1.0, per-app
  credentials, durable consumers and a dead-letter queue.
- **Shared services:** encrypted secrets, an AI model endpoint, mail and Web
  Push that apps can use without their own keys.
- **Dashboard and logs:** `outpost tui` and the portal show every app, and you
  can filter any app's logs by level, time or text.

## Install

Releases include static binaries for `darwin-arm64`, `darwin-amd64`,
`linux-arm64` and `linux-amd64`, with a `SHA256SUMS` file. For an Apple
Silicon Mac:

```sh
curl -fsSLo outpost https://github.com/sroberts/outpost/releases/latest/download/outpost-darwin-arm64
chmod +x outpost
mkdir -p ~/.local/bin && mv outpost ~/.local/bin/
```

For another platform, change the last part of the URL. This assumes
`~/.local/bin` is on your `PATH`. Each binary carries a build provenance
attestation, which the GitHub CLI checks:

```sh
gh attestation verify ~/.local/bin/outpost --owner sroberts
```

The binary is ~36 MB, most of which is the `tailscale.com` dependency.

### From source

Go 1.26 or newer. No cgo: the SQLite driver is pure Go, so the result is a
static binary.

```sh
make build      # ./outpost, stamped with its version
make install    # into ~/.local/bin (set PREFIX to change it)
make check      # everything CI runs
```

`make build` stamps the version into the binary; a bare `go build` works but
reports a pseudo-version.

## Quick start

Install an [Outpost-ready app](#outpost-ready-projects) and run the daemon:

```sh
outpost add sroberts/yarr
outpost serve
```

`outpost add` downloads Yarr's latest release, checks its checksum, and writes
`~/.outpost/services/yarr.toml` with a free port and a data directory. Then,
from another shell:

```sh
outpost list
```

```
NAME  RUNTIME  STATUS   UPTIME  RESTARTS  TAILSCALE  VISIBILITY
yarr  process  running  1s      0         -          tailnet
```

`outpost serve` runs in the foreground and stops every service it started when
it exits, so nothing is left orphaned holding a port. To keep it running across
logins and reboots, run `outpost install --enable`; see
[Running at startup](#running-at-startup). To run a binary of your own, see
[Adding and removing services](#adding-and-removing-services) and the
[manifest schema](#manifest-schema).

The login gateway and Tailscale are off until you turn them on; see
[The login gateway](#the-login-gateway) and [Tailscale](#tailscale).

## Ways to use it

| Interface | Start it | Use it for |
|---|---|---|
| CLI | `outpost <command>` | Everything; see [CLI](#cli) |
| Terminal dashboard | `outpost tui` | Watch and control every app; see [Dashboard](#dashboard) |
| Portal | `[gateway]` in `~/.outpost/config.toml` | Sign in to apps, and manage them from a browser; see [The login gateway](#the-login-gateway) |
| MCP servers | `POST /.outpost/mcp` on the portal | Let an AI assistant read logs and the event bus with an access token; see [Logs](#logs) and [Event bus](#event-bus) |
| JSON APIs | `/.outpost/api/` on the portal | Scripts; see [Logs](#logs) and [Event bus](#event-bus) |

## Status

Built and tested: manifest loading and validation, process supervision with
restart policies and backoff, SQLite state, the CLI, the daemon and its control
socket, autostart under launchd and systemd, backup/restore, the dashboard,
[updating a service](#updating-a-service) from its GitHub releases, users, the
[login gateway](#the-login-gateway) with its [app catalog](#the-catalog) and
per-app access rules, and the [event bus](#event-bus).

Not built: container services (`runtime = "container"` is rejected at apply
time), Hermes `SKILL.md` generation, and app icons in the catalog.

**Tailscale integration has been checked against a real tailnet,** on macOS
with interactive logins, alone and behind the login gateway; see
[Tailscale](#tailscale). New installs start with it off; see
[Configuration](#configuration).

**Apps run as your user, with no sandbox.** Adding one means trusting its
author with the machine; [What Outpost trusts](#what-outpost-trusts) sets out
the boundaries.

Design rationale, and the parts not built yet, live in [`spec.md`](spec.md).
See [Deviations from the spec](#deviations-from-the-spec) for where this code
and that document disagree.

## Contents

- Running services: [adding and removing](#adding-and-removing-services) ·
  [updating](#updating-a-service) · [manifest schema](#manifest-schema) ·
  [CLI](#cli) · [dashboard](#dashboard) · [logs](#logs) ·
  [configuration](#configuration)
- Shared services: [secrets](#secrets) · [AI models](#ai-models) ·
  [mail](#mail) · [notifications](#notifications) · [event bus](#event-bus) ·
  [themes](#themes)
- Access: [the login gateway](#the-login-gateway) ·
  [what Outpost trusts](#what-outpost-trusts) · [Tailscale](#tailscale) ·
  [running without Tailscale](#running-without-tailscale)
- Operating it: [layout](#layout) · [running at startup](#running-at-startup) ·
  [backups](#backups) · [development](#development)
- For app authors: [the service contract](#the-service-contract) ·
  [Outpost-ready projects](#outpost-ready-projects)

## Adding and removing services

`outpost add` writes the manifest you would otherwise hand-write, allocating a
free port and filling in the defaults:

```sh
outpost add plumbline --binary /opt/outpost/bin/plumbline \
    --args "serve,--port,8081" --port 8081
outpost add plumbline --binary ... --print   # render it without writing
```

Or install from a GitHub release, which needs no local build:

```sh
outpost add https://github.com/sroberts/plumbline
outpost add sroberts/plumbline --name pl     # shorthand, with a chosen name
```

This fetches the latest release, picks the asset matching your platform —
unpacking a `.tar.gz` or `.zip` if that is how the release ships, and
understanding the usual spellings like `macos` and `x86_64` — verifies it
against the release's checksums when it publishes any (and refuses to install
on a mismatch), and installs it under `~/.outpost/bin/`. If the
repository ships an `outpost.toml`, its declared args, healthcheck and so on
become the manifest's defaults — see [outpost-service-spec.md](outpost-service-spec.md)
§14 for what a service can declare. Flags you pass override it.

Outpost never builds from source; it only ever unpacks what the release
published. A repository with no usable release gets a clear error pointing back
at `--binary`. Private repositories work if you have
the `gh` CLI authenticated or `GITHUB_TOKEN` set; Outpost stores no credentials
of its own.

It validates the result against every other declared service *before* writing,
so a port or name collision is an error rather than something the next `apply`
discovers.

With the [login gateway](#the-login-gateway) on, an admin can do the same from
the portal: **Add an app** on the catalog opens `/add`, which takes a repository
link in any of the forms above. **Look it up** runs `outpost add --print`
inside the daemon and shows the manifest it would write and the asset it would
install, with nothing downloaded; **Add** then runs `outpost add <owner/repo>`.
The page takes no flags, so the release's `outpost.toml` decides the rest, and
it never passes `--force`, so it can't replace a service that's already
declared. Anything else, including a name clash, stays on the CLI.

```sh
outpost remove plumbline            # delete the manifest, keep the data
outpost remove plumbline --purge    # delete its storage and backups too
```

With the daemon running, `remove` stops the service straight away and clears its
record and history. `--purge` asks for confirmation unless given `--yes`.

Deleting a manifest file by hand works too. The daemon stops the service, but
keeps its record and history, and `outpost list` shows it as `removed` (also
for a manifest deleted while the daemon was down). `outpost start` refuses it.
Put the manifest back to run it again, or clear it with `outpost remove <name>`,
which works without the file. With `--purge` it then deletes the service's
backups, though not its storage: only the manifest said where that was. If the
record names a process that is still alive, left by a daemon that died, `remove`
refuses until you have stopped it, since without the manifest Outpost cannot
tell whether it is the old service.

## Updating a service

`outpost add <github-url>` records where the binary came from, as `source` and
`release` in the manifest, and `outpost update` installs a later release from
there:

```sh
outpost update --check                 # every service: what is installed, what is latest
outpost update plumbline --check       # one service; changes nothing
outpost update plumbline               # install the latest release
outpost update plumbline --to v1.4.0   # a particular release, which is also how to go back
outpost update --all                   # every service with a newer release, one at a time
```

An update:

1. backs up the service's storage, because a new release may migrate its data
   on first start (`--no-backup` skips it);
2. downloads and verifies the release exactly as `add` does, keeping the binary
   it replaces as `<binary>.previous`;
3. records the new `release` in the manifest, and whether it was `verified`,
   changing only those lines;
4. restarts the service and waits for its healthcheck to pass twice in a row,
   for up to 30 seconds plus `start_grace_seconds` (or `--wait`).

**If the new release does not come up healthy, the old binary and manifest are
put back** and the service is restarted on them. Data is not rolled back: if
the new release changed it before failing, `outpost restore` puts back the
backup from step 1.

Update never goes back to an older release unless you name it with `--to`.
GitHub's "latest" skips prereleases, so after `--to v2.0.0-rc1` the latest is
older than what is installed; `outpost update` says so and changes nothing.
Tags are compared as semantic versions, with or without a leading `v`, so
`1.2.0` and `v1.2.0` are the same release.

If the binary has gone missing there is nothing to roll back to, so update asks
for `--force`, and with it puts the binary back from the release.

A service whose installed release was checked against its checksums isn't
updated to one that publishes none for its asset: update refuses before
downloading, and `--allow-unverified` installs it anyway.

Only the binary changes. Args, env and the rest of the manifest are yours by
now, so if a release's `outpost.toml` asks for something new, compare it with
`outpost add <url> --print` and edit the manifest yourself. Update only ever
replaces a binary under `~/.outpost/bin/`, never one declared with `--binary`
from somewhere else. A service you stopped gets the new binary and stays
stopped; one the supervisor halted after a crash loop is restarted, since an
update is a likely fix. With no daemon running, the binary and manifest are
updated and nothing is restarted, backed up or checked.

A service added before Outpost recorded sources, or whose binary you put in
`~/.outpost/bin/` yourself, has no `source`. Name it once and it is recorded:

```sh
outpost update yarr --from github.com/sroberts/yarr
```

A release that has just been published may not have its binaries attached
yet, while its build uploads them; update says so and changes nothing. Nothing
updates on its own: automatic updates remain out of scope (spec.md §1).

### Knowing when there's one to install

The daemon asks GitHub about each service with a `source` once a day, and again
when the installed release changes, and remembers the answer in memory. It is
one request per service, and it sends the last `ETag`, so with a token (`gh auth
login`, or `GITHUB_TOKEN`) an unchanged answer doesn't count against GitHub's
rate limit; without one each still counts, out of 60 an hour. A failed check
keeps the last answer, and it and a release still uploading its build are tried
again an hour later. It only finds things out, and there is no setting to turn
it off: on a machine with no route to GitHub, all that happens is a line in the
log each hour.

`outpost list` adds an `UPDATE` column when something is waiting, as its last
column, `outpost status <service>` says what's installed and what's available,
and `outpost tui` shows both. The catalog counts the same answers.

### Updating everything

`outpost update --all` runs the same update for each service with a newer
release, in name order, and **stops at the first that fails**, including one
that rolled back, since that's a reason to look before anything else changes. It
finishes by saying what was updated, what failed and what wasn't tried, and
exits non-zero on a failure.

It asks GitHub afresh rather than trusting the daemon's answer. A service it
can't ask about is reported and makes the exit non-zero, but doesn't stop the
others. One with no `source`, or one update wouldn't touch, is noted and
skipped. `--no-backup` and `--wait` apply to each service; `--to`, `--from` and
`--force` are about one service and are refused, as is naming one. `outpost
update --all --check` is the same list as `outpost update --check`, and changes
nothing.

### From the portal

With the [login gateway](#the-login-gateway) on, an admin can do the same from
a phone. When an update is waiting, the catalog says so and links to
`/updates`; with nothing to install there's no link, but the page is still there.
The page puts the apps with a newer release first, each with a button to
update it, then any it couldn't check, then the ones already up to date, a line
each. With two or more waiting, **Update all** does what `outpost update --all`
does: one at a time, each backed up first, stopping at the first that doesn't
come up healthy. Outpost isn't one of "all", since restarting it would cut the
rest short; it has its own row, after the apps: see
[Updating Outpost itself](#updating-outpost-itself).

That button runs `outpost update <service>` inside the daemon, over its own
socket: the same backup, lock, health wait and rollback, and the same manifest
edit. It only installs the latest release of the `source` already in the
manifest. `--to`, `--from`, `--force` and `--no-backup` stay on the CLI, so the
portal can't go back to an older release or change where an app comes from.

The page shows what the daemon's daily check found. Opening the portal also
checks for new releases at most once an hour, in the background, at one GitHub
request per app, and **Check now** asks straight away. Nothing installs until an admin presses the button. The result of the last
update stays on the page until the daemon restarts, and `outpost gateway
activity` records which admin started each one and how it ended.

Restarting the daemon during an update ends it where it stands, with no
rollback, just as killing `outpost update` would, so `outpost daemon restart`
refuses to while one is running unless given `--force`. Restarted any other way,
check `outpost status <service>` afterwards.

## The service contract

Outpost does not care what a service does internally. It requires that the
service:

- listens on one TCP port, given as `port`
- serves a healthcheck at `healthcheck` (default `/up`) returning 2xx when healthy
- takes configuration from environment variables or CLI arguments
- writes persistent state under one directory, handed to it as `OUTPOST_STORAGE_DIR`
- exits non-zero on unrecoverable failure

Outpost injects the manifest's `env` plus `OUTPOST_SERVICE` (the service's
own name) and `OUTPOST_STORAGE_DIR` into the process environment. Both are
appended last, so a manifest cannot accidentally override them.

## Outpost-ready projects

These open-source projects follow the service contract and ship an
`outpost.toml` descriptor, so Outpost knows how to run them. Each is also a
worked example for writing your own.

| Project | Description | Install |
|---|---|---|
| [Domestique](https://github.com/sroberts/domestique) | Training log for cycling and lifting, importing from Whoop, Wahoo, Zwift and Strava | `outpost add sroberts/domestique` |
| [Sous](https://github.com/sroberts/sous) | Household recipe manager with step-by-step cooking and timers | `outpost add sroberts/sous` |
| [Yarr](https://github.com/sroberts/yarr) | RSS reader with Instapaper and swipe triage; a fork of [nkanaev/yarr](https://github.com/nkanaev/yarr) | `outpost add sroberts/yarr` |
| [Soft Serve](https://github.com/sroberts/soft-serve) | Git server you browse and push to over SSH; a fork of [charmbracelet/soft-serve](https://github.com/charmbracelet/soft-serve) | `outpost add sroberts/soft-serve` |

All four also serve MCP, so AI agents can use them through the Outpost portal.

`outpost add` installs a project's latest release, checked against the
release's checksums, and writes a manifest from its descriptor. See
[Adding and removing services](#adding-and-removing-services). Soft Serve is
reached over HTTP until you add a `tcp` line for SSH to its manifest; its
README's [Running under Outpost](https://github.com/sroberts/soft-serve#running-under-outpost)
has the lines to add, and [Raw TCP forwards](#raw-tcp-forwards) explains them.

Have a project that runs under Outpost? `outpost-service-spec.md` is the
contract it has to meet, and §14 covers publishing releases `outpost add` can
install.

### Asking a running Outpost what it supports

When you're building an app, point it (or the coding agent writing it) at your
own Outpost rather than a copy of the docs. With the gateway on, the portal
serves two addresses:

- `/.well-known/outpost-service-spec.md` is the contract the running daemon
  implements. It's public, since it's the same text as in this repository.
  Its `ETag` is the contract's revision, so asking again with
  `If-None-Match` costs a `304` when nothing has changed.
- `/.well-known/outpost.json` names the build that's running, the contract's
  revision and address, the issuer and JWKS URL for identity tokens, and the
  features the contract offers, each with its section. It shows the
  version, which the portal shows only to signed-in users, so it takes a
  portal session or an access token. Any of the user's tokens will do,
  whatever apps it is scoped to.

```sh
export OUTPOST_TOKEN=$(outpost token create alice --name app-dev --expires 90d)
curl -H "Authorization: Bearer $OUTPOST_TOKEN" https://outpost.example/.well-known/outpost.json
curl https://outpost.example/.well-known/outpost-service-spec.md > outpost-service-spec.md
```

Keep the revision you built against with the app. When Outpost improves, fetch
`outpost.json` again: a different `contract.revision` means the contract has
changed and is worth reading again. `outpost spec` prints the same contract
from the binary on disk, and `outpost spec --revision` its revision, which is
handy with the gateway off. After an upgrade, until the daemon restarts, the
portal's copy is the one that matches what is actually running.

Starting an app from scratch with a coding agent?
[docs/new-app-with-an-agent.md](docs/new-app-with-an-agent.md) walks through
it: a token for the agent, the contract in the new repository, the agent
instructions that keep it in step, and how to check back after an upgrade.

## Manifest schema

One TOML file per service in `~/.outpost/services/`. The filename minus its
extension is the service name unless `name` overrides it.

```toml
# ~/.outpost/services/plumbline.toml
name           = "plumbline"        # optional; defaults to the filename
runtime        = "process"          # "process" | "container"

# runtime = "process"
binary         = "/opt/outpost/bin/plumbline"
args           = ["serve", "--port", "8081"]
env            = { LOG_LEVEL = "info" }
source         = "sroberts/plumbline"          # written by `outpost add <url>`
release        = "v1.3.0"                      # rewritten by `outpost update`

# runtime = "container" — not implemented yet, rejected at apply time
# image          = "koreader/kosync:latest"
# container_args = []

port           = 8081                          # required
storage        = "~/.outpost/data/plumbline"   # required, created 0700 if absent
tailscale_name = "plumbline"                   # required, unique on the tailnet
visibility     = "tailnet"                     # or "gateway": no node of its own; see Gateway-only apps
funnel         = false                         # answer public_paths from the internet; see Funnel
mcp_funnel     = false                         # answer mcp_path from the internet; see Claude's connectors
healthcheck    = "/up"
mcp            = true                          # informational only
mcp_path       = "/mcp"                        # where you serve MCP; see Access tokens
tcp            = { 22 = 23231 }                # raw TCP on the node; see Raw TCP forwards
hermes_skill   = true                          # informational until §11 is built
restart_policy = "on-failure"                  # "on-failure" | "always" | "never"
backoff_seconds     = 5
start_grace_seconds = 30
```

| Field | Default | Notes |
|---|---|---|
| `name` | filename | Must be unique |
| `runtime` | `process` | The only valid value; Outpost runs native processes |
| `port` | — | Required; must be unique across `process` services |
| `storage` | — | Required; `~` is expanded, created `0700` if missing |
| `tailscale_name` | — | Required unless `tailscale.enabled = false` or `visibility = "gateway"`; must be unique |
| `visibility` | `tailnet` | `tailnet` gives the app its own tailnet node, behind the gateway. `gateway` gives it none, so it's reached only through the gateway; `tailscale_name`, `funnel`, `mcp_funnel` and `tcp` are then refused. See [Gateway-only apps](#gateway-only-apps) |
| `healthcheck` | `/up` | Must start with `/` |
| `restart_policy` | `on-failure` | See below |
| `backoff_seconds` | `5` | Doubles per consecutive restart, capped at 300s |
| `start_grace_seconds` | `30` | Healthcheck failures do not count during this window |
| `funnel` | `false` | `true` answers `public_paths`, and only those, from the internet through Tailscale Funnel. Needs the gateway, a `tailscale_name` and at least one public path. An app's Internet access setting in the portal overrides it; see [Funnel](#funnel-webhooks-from-the-internet) |
| `source` | — | GitHub `owner/repo` the binary came from; what `outpost update` fetches |
| `release` | — | Release tag installed. Neither field changes what runs, so editing them restarts nothing |
| `mcp_path` | — | Where the service serves MCP (Streamable HTTP). Lets MCP clients with an access token reach it at `https://<portal>/mcp/<name>`; see [MCP clients](#mcp-clients) |
| `mcp_funnel` | `false` | `true` answers `mcp_path`, and nothing else of the app, from the internet through Tailscale Funnel, for access tokens made with `--internet` for this app. Needs the gateway, a `tailscale_name` and an `mcp_path`. An app's Internet access setting in the portal overrides it; see [Claude's connectors](#claudes-connectors-an-mcp-endpoint-from-the-internet) |
| `tcp` | — | Tailnet port to loopback port, for protocols that aren't HTTP, such as SSH. Needs a `tailscale_name`; not 80 or 443, and never the service's own `port`; see [Raw TCP forwards](#raw-tcp-forwards) |
| `[bus]` | — | Event bus declarations (`publishes` relative to `outpost.<app>.`, `subscribes` full `outpost.*` subjects). Outpost mints per-app NATS credentials and durable consumers; see [Event bus](#event-bus) |
| `secrets` | — | Shared secrets the app is started with, by name, e.g. `["openai-key"]`. Their values are set with `outpost secret set`, never in a manifest; a name with no secret yet is a warning, and the app gets it once it's set. See [Secrets](#secrets) |
| `[mail]` | — | `send = true` lets the app send mail as the account. Reading its own mail needs nothing. See [Mail](#mail) |
| `[ai]` | — | `llm = true` and `system1 = true` give the app those models, on top of whichever apps `config.toml` or the portal gives them to. See [AI models](#ai-models) |

**A manifest alone sets an app up.** Everything above takes effect on the
app's first start, whether it's added to a running daemon or there when the
daemon starts: its secrets, mail and AI are in place before it's launched,
and its routes, bus credentials and Funnel follow. `secrets`, `[mail]`,
`[ai]`, `funnel`, `public_paths` and `mcp_funnel` are defaults. A decision an
admin makes about one of them for the app, in the portal or the CLI, is kept
and wins over the manifest from then on, through restarts:
`outpost mail send <app> reset`, `outpost ai apps <kind> --reset` and
`outpost expose <app> --reset` hand the decision back. Removing an app
(`outpost remove`) forgets those decisions, so an app added again under its
name starts from its manifest. A key the daemon doesn't know is logged as a
warning, so a misspelt `funel = true` doesn't fail silently. A publisher's
`outpost.toml` can't declare any of these; only the operator's manifest can.
Funnel also needs the `funnel` attribute for the app's node in the tailnet
policy, which only the Tailscale admin console can grant.

`outpost apply` validates the whole set and fails loudly rather than
half-applying. It checks for duplicate names, ports and Tailscale names,
missing required fields, and runtime/field mismatches.

### Restart policies

| Policy | Behaviour |
|---|---|
| `on-failure` | Restart on a non-zero exit or a failed healthcheck |
| `always` | Also restart after a clean (zero) exit |
| `never` | Never restart automatically |

Backoff starts at `backoff_seconds`, doubles each consecutive restart, and caps
at 300s. It resets once a service has run healthily for 60 seconds, so a service
that crashes once an hour does not creep toward the cap.

A service the supervisor gives up on — `restart_policy = "never"`, or a health
failure under that policy — is marked **halted** and shows as such in
`outpost status`. Only an explicit `outpost start` or `outpost restart` resumes
it; a routine status update will not clear the halt.

### Startup grace

A service is not penalised for failing its healthcheck during the first
`start_grace_seconds` after it starts, and reports status `starting`. The window
ends at the first successful healthcheck, or when it expires. This exists so
that anything slow to bind its port — a database, a JVM service, anything
running migrations on boot — is not put into a permanent restart loop.

A crash during the grace window is still a crash, and is restarted per policy.
The grace covers slow healthchecks, not a process that exits.

## CLI

```
outpost serve [--tailnet=BOOL]   run the daemon (reconcile loop + control socket)
outpost add <name> --binary ...  declare a new service from a local binary
outpost add <github-url>         install from the latest GitHub release
outpost update <service>         install a newer release, rolling back if it fails
                                 its healthcheck (--check, --to TAG, --from REPO)
outpost update --all             update every service with a newer release, stopping
                                 at the first that fails (--check lists them)
outpost update --self            update Outpost itself and restart the daemon on it,
                                 rolling back if it doesn't come up (--check, --to TAG)
outpost remove <name> [--purge]  undeclare a service, optionally deleting its data
outpost apply                    validate manifests and reconcile
outpost list                     table of services and their status
outpost status <service>         health, restart count and recent events
outpost logs <service> [-f]      show or follow a service's output: --level warn,
                                 --since 10m, --grep text, --stream err, -n 500,
                                 --json, --raw (see Logs)
outpost logs --all [-f]          every service's output, interleaved by time
outpost logs <service> --events  show the service's recent activity
outpost logs --source <log> [service] [-f]
                                 one of Outpost's own logs: daemon, tailnet, access,
                                 events, or all of them with the apps'; --user,
                                 --status 4xx, --until (see Logs)
outpost start <service>          start a stopped service
outpost stop <service>           stop a running service
outpost restart <service>        restart a service
outpost backup [service]         archive a service's storage (all if omitted)
outpost backup --list <service>  list existing backups
outpost restore <service> [ts]   restore from a backup (newest if ts omitted)
outpost tui                      launch the dashboard
outpost config [--init]          show the global configuration, or write a starter
outpost config --tailscale on|off
                                 turn per-service Tailscale identities on or off
outpost config --authkey         save a Tailscale auth key, read from the terminal
                                 or stdin (--no-authkey removes it)
outpost version                  print the build identity of this binary
outpost install [--system]       install the launchd/systemd autostart service
outpost uninstall [--system]     stop that service and remove it
outpost daemon restart           restart the daemon through that service and wait
                                 for it to come back (--force, --wait D)
```

Users log in through the [login gateway](#the-login-gateway). They're managed
from the CLI, through the daemon:

```
outpost user add <name> [--admin] [--group G] [--email E] [--display-name N]
                                 add a user; prompts for a password, or takes
                                 --password-stdin or --no-password
outpost user invite <name> [--admin] [--group G] [--email E] [--display-name N] [--send]
                                 add someone with no password and print a link
                                 for them to choose one; named alone, a new link
                                 for someone who hasn't used theirs; --send
                                 emails it to them too
outpost user reset <name> [--send]
                                 print a link to choose a new password; --send
                                 emails it to them too
outpost user edit <name> [--display-name N] [--email E]
                                 change a name or email; only the flags given change
outpost user passwd <name>       set a password and end the user's sessions
outpost user rm <name>           remove a user
outpost user list                users, their groups, live sessions and emails
outpost user groups <name> +g -g add to and remove from groups
outpost user disable|enable <name>
outpost user sessions <name>     where the user is signed in
outpost user logout <name>       end every session and access token the user has
outpost user tailnet <name> <login>|off
                                 link a Tailscale login to the user, for tcp forwards
outpost user 2fa require|unrequire <name>
                                 require a security key of the user, or stop
outpost user 2fa reset <name>    remove the user's security keys and recovery codes
                                 and end every session and access token they have
outpost token create <user> [--name N] [--app A]... [--expires 90d]
                                 make an access token; prints the secret once
outpost token list [<user>]      access tokens: scope, expiry and last use
outpost token revoke <id>        end an access token
outpost auth rotate-key          replace the key that signs identity tokens
outpost gateway status           the portal address and the apps it routes
outpost gateway activity [-n N]  sign-ins, failures and refusals at the gateway
```

[Secrets](#secrets) are managed the same way:

```
outpost secret set <name> [--env VAR] [--service S]... [--global] [--value-stdin]
                                 create a secret, or rotate its value; prompts for
                                 it with no echo, or reads all of stdin
outpost secret list              secrets, their variables and who gets them
outpost secret bind <name> <service>|--global
outpost secret unbind <name> <service>|--global
outpost secret rm <name>         delete a secret
```

[AI models](#ai-models) too:

```
outpost ai                       the models in force, what Ollama has, and usage
outpost ai set llm|system1 <model> [--provider P]
                                 choose one, over config.toml's
outpost ai apps llm|system1 --all|--none|--reset|<app>...
                                 choose which apps may use it
outpost ai key <provider> [--value-stdin]
                                 save a hosted provider's API key, read hidden
outpost ai reset llm|system1     go back to config.toml's
outpost ai test llm|system1      send it one small request
outpost ai regenerate <service>  give an app a new token; it restarts
```

Mail, as the portal's Mail page and each app's Mail panel do:

```
outpost mail                     the Gmail account, and each app's addresses
outpost mail account <address> [--password-stdin]
                                 set the account; the app password is read
                                 hidden and tried with Gmail before it's saved
outpost mail check               read the inbox now
outpost mail alias add <service> [--note N]
                                 give an app another address
outpost mail alias rm <service> <+route>
outpost mail send <service> on|off|reset
                                 whether an app may send as the account;
                                 reset leaves it to its manifest
outpost mail token <service>     give an app a new mail token; it restarts
```

And what of an app skips the login or reaches the internet, over what its
manifest says, as each app's Manage menu in the portal does:

```
outpost expose <service>         its public paths, Funnel and MCP endpoint
outpost expose <service> --path P... [--funnel]
                                 set the paths that skip the login, and
                                 whether Funnel puts them on the internet
outpost expose <service> --reset go back to the manifest's
outpost expose <service> --mcp on|off|reset
                                 whether the internet reaches its MCP endpoint
```

The daemon holds an exposure setting to the manifest's own rules and applies
it before answering, so a refusal is said at once.

And the embedded event bus:

```
outpost bus streams              list JetStream streams and bus status
outpost bus events [subject]     browse and search CloudEvents (--user, --type, --contains, --since, --limit)
outpost bus tail [subject]       tail live events (default outpost.>)
outpost bus consumers [stream]   inspect durable consumers and lag
outpost bus dlq list [--app A]   view dead letters, with the app's reason if it gave one
outpost bus dlq replay <id>      replay a dead letter back onto the bus
outpost bus publish <subject>    publish a test CloudEvent (--user, --type, --data)
```

Passwords are typed at a prompt with no echo, never on the command line, and
cross only the owner-only control socket. Removing, disabling or demoting the
last enabled admin is refused.

Global flags:

| Flag | Default | Notes |
|---|---|---|
| `--home <dir>` | `$OUTPOST_HOME`, else `~/.outpost` | Outpost root |
| `-h`, `--help` | | Show usage |

`serve` also takes `--interval` (default 3s), `--tailnet`, `--tailnet-verbose`
and `--log-level` (see [Logs](#logs)). Flags may appear on either side of a service name:
`outpost status --events 20 web` and `outpost status web --events 20` both work.

Every command except `logs` talks to the running daemon over the control
socket, so the CLI and the daemon share one code path. `logs` reads the log file
directly — it is a local file, and streaming a follow over the socket would need
a framed protocol for no practical gain.

Commands that need the daemon fail with a clear error when none is running.
`apply` still validates manifests without one, since that is a pure function of
the files on disk.

## Dashboard

`outpost tui` is a Bubble Tea dashboard over the same control socket the CLI
uses — it goes through the daemon, not the state store, so there is one code
path to the supervisor. It fills the terminal the way btop does, as bordered
panels that resize with the window, and anything the CLI or the portal can do
can be done from it.

```
  Outpost  v0.9                                                       12 services
    Overview  ▸ Services    Users    Gateway    AI    Secrets    Tokens    Logs    Mail  (tab)
╭─ cpu · 31% ───────────────────────────────╮╭─ memory · 812 MiB ─────────────────────────╮
│ 40%│        ╭╯ │       ╭─╯│        ╭╯      ││ 1 GiB│      ╭──╯    ╭─╯      ╭───╯       │
│  0%├─╯      ╰──╯       ╰──╯        ╰──     ││   0 B├──────╯                           │
╰───────────────── last 30 min · every service ╯╰────────────────────────── peak 1.1 GiB ╯
╭─ services · live ─────────────────────────────────╮╭─ ● plumbline ───────────────────╮
│   NAME       RUNTIME  STATUS     UPTIME  CPU  MEM ││ port 8081 · /up · on-failure    │
│ ▸ plumbline  process  ● running  3h      4%   62M ││ address   https://plumbline.…   │
│   kosync     process  ▲ unhealthy -      -    -   ││ usage · last 30 min · g toggles │
╰──────────────────────────────────── 12 services ─╯╰──────────────────────── running ─╯
  ↑/k up • ↓/j down • s start • x stop • r restart • l logs • z zoom • : commands • tab views
```

The tabs are **Overview** (tiles for health, what needs attention, reach,
backups, activity and sign-ins), **Services**, **Users**, **Gateway**, **AI**,
**Secrets**, **Tokens**, **Logs**, **Mail** and **Bus**, each shown when the
daemon offers it. `:` opens a command palette with every action, filled in
through a form that starts from what's selected; anything that deletes, replaces or puts
something on the internet asks first, and only `y` goes ahead.

| Key | Action |
|---|---|
| `tab`, `1`–`9` | switch view |
| `:` | the command palette |
| `↑`/`k`, `↓`/`j` | move |
| `s`, `x`, `r` | start, stop, restart the selected service |
| `l`, `L` | the selected service's log in a panel, or full screen |
| `z`, `g` | zoom the selected service's detail; its graphs over 30 minutes or a day |
| `b`, `u`, `S` | back up, update, or show the status of the selected service |
| `a`, `c`, `n`, `d`, `s`, `t` (Mail) | account, check, new address, remove one, sending, token |
| `t`, `f`, `p`, `r` (Bus) | tail live events (again to stop), filter, publish a test event, replay the selected dead letter |
| `R` | refresh now |
| `?` | expand the help |
| `q`, `esc`, `ctrl+c` | quit |

A service's detail panel shows its catalog title and description, its gateway
address, who may open it (`allow`, `hidden`, `public_paths`), what the internet
reaches of it, and its usage drawn as tall as the panel allows. Secrets and app
passwords are typed as dots and never drawn. When `config.toml` has changed
since the daemon started, a line under the title says the daemon needs a
restart.

It refreshes every two seconds, and an action refreshes immediately rather than
waiting for the next tick. Status is carried by both colour and a glyph, so it
reads correctly without colour. With no daemon running it says so and explains
how to start one, then reconnects on its own once one appears.

## Logs

Outpost keeps its apps' output and four logs of its own, and every view of
them reads them all.

**Your apps' output.** Everything a service writes to stdout and stderr goes
to `~/.outpost/logs/<name>.log`, each line stored after the time it arrived
and the stream it came on. Outpost reads a level and a message from a JSON
line (`{"level":"warn","msg":"slow"}`), a logfmt line (`level=warn msg=slow`)
or a line that starts with a level word (`ERROR could not open db`), so lines
can be filtered by level; [the service contract](outpost-service-spec.md) §7
says what apps should write. The same lines, with the same filters, are in:

- **the CLI**: `outpost logs <name>`, or `--all` for every service by time,
  with `--level warn`, `--since 10m` (or a time), `--grep text`,
  `--stream err`, `-n 500`, `-f` to follow, and `--json` or `--raw` for the
  output. It reads the files directly, so it works with the daemon stopped.
- **the dashboard**: `L` on a service opens its full log; `a` shows every
  service's, `v` cycles the level filter, `/` searches. Lines are coloured
  by level.
- **the portal**: an admin's **Logs** page, linked from the catalog.
- **a JSON API**: `GET /.outpost/api/logs` on the portal, with `service`,
  `level`, `stream`, `q`, `lines` (up to 2000) and `since` (RFC 3339 or a
  length of time such as `15m`). It answers `{"logs":[...]}`, each line with
  its `time`, `service`, `stream`, `level`, `message`, `fields` and `line`
  as written.
- **an MCP server**: `POST /.outpost/mcp` on the portal, for an AI client,
  with the tools `list_services`, `read_logs` and `recent_errors`.

Logs can hold anything an app prints, so only admins read them. The page
takes an admin's portal session. The API takes an admin's session or an
admin's access token (`Authorization: Bearer opat_…`); the MCP server takes
only a token, since a cookie would let another site's form call it. A token
made for some apps reads only those apps' logs, and an internet token is
refused. A token that doesn't check out is refused outright, never retried
as the cookie.

**The daemon's own log** is in `~/.outpost/logs/outpost.log`, which the
daemon writes itself, so it's there whatever the service manager does. It's
rotated as a service's log is, at 10 MiB with 3 kept (`outpost.log.1` …
`.3`), and is why no service may be named `outpost`. The same lines still go
to stdout, where the service manager puts
them (`~/.outpost/logs/outpost.{out,err}.log` on macOS, the journal on
Linux), and the daemon's own trouble also goes to stderr.

Each line has a time, a level, the part of the daemon it came from
(`supervisor`, `gateway`, `ipc`, `ai`, `mail`, `tsnet` or `stats`), the
message, and fields such as `service=`, `user=`, `ip=`, `action=`, `err=`
and `took=`, so a file can be filtered down to one service or one request:

```
2026-11-24 09:14:02 INFO supervisor: started sous (id 4127) service=sous action=start id=4127
```

`[log]` in `config.toml` sets how much and in what form, and takes a daemon
restart. `[log.levels]` sets the level for one part of the daemon, so one
area can be turned up, or quietened, without the rest; a part it doesn't
name logs at `level`:

```toml
[log]
level  = "info"   # debug, info, warn or error
format = "text"   # text (coloured on a terminal), json or logfmt; the file
                  # gets the same, without the colour

[log.levels]
gateway = "debug" # supervisor, gateway, ipc, ai, mail, tsnet or stats
```

For one run, `outpost serve --log-level debug` or `OUTPOST_LOG_LEVEL=debug`
replaces `level`, the flag winning over the variable; a part named in
`[log.levels]` keeps its own level. At debug the daemon also logs:

- the supervisor's decisions: each start, stop, restart, backoff and
  reclaim, and each failed healthcheck short of a restart;
- every socket command, with its service, whether it succeeded and `took=`;
- every gateway request: `request_id=`, host, method, path (never the
  query), status, `took=`, the client's `ip=`, and the `user=` it went
  through as or why it was `refused=`;
- every AI request: the app, kind, provider, model, status, tokens and
  `took=`; never the prompt, the reply or a key;
- a node leaving the tailnet.

No log line carries a password, a session cookie, an access token, a
secret's value or a request's body.

**The gateway's access log** is in `~/.outpost/logs/outpost-access.log`, a
JSON object per request the gateway answers, from the tailnet, the LAN or,
through Funnel, the internet, whatever the daemon's level. It's rotated like
the rest, and is why no service may be named `outpost-access`:

```json
{"time":"2026-11-24T14:02:11.52Z","request_id":"9f3c1e0a7b2d4c66","method":"GET","host":"sous.example.ts.net","path":"/api/recipes","app":"sous","status":401,"bytes":21,"ms":0.84,"ip":"100.101.102.103","token":"7","refused":"access token rejected"}
```

Each entry has the time, the request's id, the method, host and path (never
the query, which can carry a sign-in code), the app it was for (none for the
portal), the status, the size of the body sent, how long it took in
milliseconds, the client's address, the `user` it went through as, the id of
the access token it presented (`outpost token list` shows it; never the
token), why it was `refused`, and `public` for a request from the internet.
Nothing is taken from a request's headers or body, so no cookie,
`Authorization` header, token or password can reach it.

**Following one request.** The gateway gives every request an id, returns it
in the `X-Outpost-Request-Id` response header, and passes it to the app in
the same header, beside the identity headers, so an app can log it ([the
service contract](outpost-service-spec.md) §3). A client can't choose it:
the gateway strips any `X-Outpost-*` a client sends, and sets its own on the
copy it forwards. The id is in the access log, in the daemon's debug line
for the request, and in whatever the app logs with it, so searching every
log for it (`outpost logs --source all --grep <id>`, or the id's link on the
portal) shows one request from the gateway into the app.

**The tailnet nodes' output** is relayed into the daemon's log under `tsnet`,
and **the activity feed** (starts, crashes, sign-ins, denials, token and
setting changes) is in `state.db`.

**One view of them all.** Every way of reading logs takes a source:

| Source | What it reads |
|---|---|
| `app` (the default) | the apps' output, one app's or every app's |
| `daemon` | Outpost's own log |
| `tailnet` | the daemon's lines from its tailnet nodes |
| `access` | the gateway's access log |
| `events` | the activity feed |
| `all` | all of these at once, interleaved by time |

and the same filters: the app a line is about, `level` (a request reads as a
warning for a 4xx and an error for a 5xx; the feed's failures as warnings),
`user` (a user name, or an access token's id), `status` (`404`, or `4xx`),
`since` and `until`, and text. `outpost logs --source access --status 5xx`,
`outpost logs sous --source all --since 1h` and `outpost logs --source
daemon -f` read the files directly, as `outpost logs <name>` does; the
activity feed alone needs the daemon. The portal's Logs page has the same
as a picker and **More filters**, a **Follow new lines** box that fetches new
lines as they come, and a **Download** link to the same lines as JSON; the
API takes `source`, `user`, `status` and `until` beside the rest, and
`download=1` to save them as a file, and the MCP server's `read_logs` and
`recent_errors` take `source` too. In the dashboard's logs view, `o` steps
through the daemon's log and the access log.

A token made for some apps reads, from every source, only the lines about
those apps: their output, their requests, their activity and the daemon's
lines that name one of them. Nothing about the portal, another app, or the
daemon as a whole reaches it.

## Configuration

Global settings live in `~/.outpost/config.toml`. Everything per-service belongs
in that service's manifest instead. The file is optional — Outpost works with no
configuration at all — and `outpost config --init` writes a commented starter.

```toml
[tailscale]
enabled  = false
# auth_key = "tskey-..."
```

| Setting | Default | Meaning |
|---|---|---|
| `tailscale.enabled` | see below | Whether services get a Tailscale identity |
| `tailscale.auth_key` | — | Registers nodes unattended; `TS_AUTHKEY` wins over it |
| `gateway.require_2fa` | `false` | Everyone signs in with a [security key](#security-keys) after their password; needs an https `public_url`, or `http://localhost` |

New installs start with Tailscale off: the first command to create
`~/.outpost` writes `enabled = false`, and `outpost install` asks (see
[Running at startup](#running-at-startup)). A home with no setting at all keeps
running with it on, since that was the default before, and existing installs
shouldn't lose their tailnet on upgrade. `outpost config --tailscale on|off`
changes it at any time; run `outpost daemon restart` afterwards.

`[gateway]` turns on the login gateway; its settings are in
[The login gateway](#the-login-gateway). `[ai]` chooses the models apps are
given; see [AI models](#ai-models).

The daemon reads the file only when it starts. Manifests reload by themselves,
but a change here waits for a restart, so `outpost list`, `status`, `config`
and `gateway status` say when the file no longer matches what the daemon is
running. Comments and layout don't count as a change.

The file may hold an auth key, so every save makes it `0600`, including a file
first written by hand. `outpost config --authkey` writes one without
reinstalling; it reads the key from the terminal or stdin, never an argument,
and `outpost config` shows only that one is set. `outpost install --authkey`
saves it to the same file, never to the unit, which other users can read.
`TS_AUTHKEY` in the daemon's own environment wins over the file. Services and
tsnet nodes never inherit it, nor `GITHUB_TOKEN`.

## Secrets

API keys and other credentials don't have to sit in a manifest's `env`, where
anything that reads `~/.outpost/services/` sees them and changing one means
editing files. A secret is kept by the daemon instead and handed to services as
an environment variable:

```sh
outpost secret set openai-key --service tasking   # prompts for the value
outpost secret set sentry-dsn --global --value-stdin < dsn.txt
outpost secret list
```

A secret has a name, the variable it becomes (by default the name in upper
case, `openai-key` → `OPENAI_KEY`) and a value. It reaches a service through a
binding: to that service by name, or `--global` to every service. A secret bound
to a service by name wins over a global one for the same variable, so one app
can have its own key while the rest share one. Two secrets for one variable
can't be bound at the same level. A secret also wins over the manifest's own
`env` for the same variable, and the daemon logs that it did; `OUTPOST_`
variables, and `PATH`, `HOME` and the like, can't be secrets.

**Rotating restarts what uses it.** `outpost secret set` on a secret that
exists replaces its value. The supervisor notices on its next tick and restarts
every running service that gets it, since a process only reads its environment
once and the point of rotating is that the old value stops working. Binding,
unbinding and removing restart the services they affect the same way; a service
you stopped stays stopped and picks the change up when it next starts.

**From the portal.** With the [login gateway](#the-login-gateway) on, an admin
sets an app's own secrets under that app's **Manage** menu in the catalog: add
one for it, replace a value by pasting a new one, or take one away. Secrets
given to every app are on the **Secrets** page, linked from the catalog, which
also lists any no app gets. Each change goes in the gateway's activity feed
with who made it, never with a value.

**Values go in, never out.** Nothing reads a value back: not the page, not
`outpost secret list`, not the control socket. To check one, look at what the
service received. Values are typed at a prompt with no echo or piped in, never
put on the command line.

Secrets live in `secrets.db`, sealed with AES-256-GCM under a key in
`secrets.key` beside it, both mode `0600`. That keeps a copy of the database on
its own, such as a stray backup, from giving the values away. It isn't a wall
between local processes: anything running as you can read both files, and every
service runs as you (see [What Outpost trusts](#what-outpost-trusts)). Back the
two files up together; without the key, the database is unreadable, and the
daemon refuses to start rather than make a new key and lose them.

## AI models

Apps can use AI without each one choosing a model, pointing at a server and
holding a key. Outpost has one **LLM**, which generates text, and one
**System 1** model, which answers typed questions about an input with
probabilities in a single pass. Each comes from one provider:

| Provider | LLM | System 1 | Key |
|---|---|---|---|
| [Ollama](https://ollama.com), on this machine | Gemma 4, Qwen 3, … | Laya | none |
| OpenAI | GPT models | `gpt-6-luna`, through its Decisions API | yes |
| Anthropic | Claude models | — | yes |
| OpenRouter | its 380 or so chat models | its decision models: Jev, Liquid d1, … | yes |
| TypeSafe | — | Jev | yes |

Every app reaches them through Outpost, never the provider directly:

```
OUTPOST_AI_URL=http://127.0.0.1:47901
OUTPOST_AI_TOKEN=oai_…            # each app its own
```

An app calls the API it already speaks, with its SDK's base URL pointed at
Outpost and the token as the API key, and asks for `llm` or `system1`:

| API | Base URL | Model |
|---|---|---|
| OpenAI Chat Completions | `$OUTPOST_AI_URL/openai/v1` | `llm` |
| Anthropic Messages | `$OUTPOST_AI_URL/anthropic` | `llm` |
| System 1 | `POST $OUTPOST_AI_URL/systemone/v1/systemone` | `system1` |

Outpost replaces the `model` an app sends with the one chosen now, adds the
provider's key, and sends the request on, so changing the model, or the
provider, reaches every app on its next request with nothing restarted. Two
combinations need more than that:

- **OpenAI doesn't take the Anthropic Messages API.** While the LLM is an
  OpenAI model, an app calling `/anthropic` gets a 400 telling it to use
  `/openai/v1/chat/completions`; the page and `outpost ai` warn about this.
  Every other LLM provider takes both APIs.
- **OpenAI's decision model speaks its own Decisions API.** Apps still send
  System 1; Outpost translates the questions there and the answers back.

`outpost-service-spec.md` §15 has the app's side: the endpoints, worked
calls, the System 1 request and answer, and errors.

**Choosing them.** Either in `config.toml`:

```toml
[ai]
llm              = "claude-haiku-5-5"
llm_provider     = "anthropic"          # unset is ollama
system1          = "laya:latest"
# system1_provider = "ollama"
# llm_apps       = ["sous", "tasking"]  # unset is every app; [] is none
# system1_apps   = ["tasking"]
# ollama_url     = "http://127.0.0.1:11434"
# listen         = "127.0.0.1:47901"

# Only to move a provider, or keep its key under another secret's name:
# [ai.openai]
# base_url       = "https://my-proxy.example/openai"
# api_key_secret = "openai-api-key"
```

or, with the [login gateway](#the-login-gateway) on, on the admin-only **AI
models** page, which wins over the file, the same as an app's Internet access
setting does for Funnel. What each app may use, its token and what it has asked
for are under the app's **Manage** menu in the catalog. For each kind it offers:

- **Ollama's models** each time the page loads, sorted by what Ollama says
  each can do: `completion` for an LLM and `decision` for System 1, so Laya
  can't be picked as the LLM or Gemma as System 1;
- **each hosted provider's models,** from its own model list, kept for ten
  minutes, to search and pick from. OpenAI's decision model and TypeSafe's Jev
  have no list, so their usual names are suggested and any model ID can be
  typed in.

Saving checks the model is in the provider's list, when there is one; if the
list can't be had, nothing is saved. **Test** sends the model one small
request and shows the reply. "Use config.toml's" forgets the page's choice.

From the CLI:

```sh
outpost ai key anthropic                         # prompts for the key, hidden
outpost ai set llm claude-haiku-5-5 --provider anthropic
outpost ai set system1 typesafe/jev-1.14 --provider openrouter
outpost ai apps llm sous tasking                 # or --all, --none, --reset
outpost ai test llm
```

**Keys.** A hosted provider's key is entered on the page's Providers section
or with `outpost ai key <provider>`, and kept as a secret in `secrets.db`
(`openai-api-key` and so on), so it's sealed, shown on the Secrets page and
replaceable there. It isn't given to any app: Outpost adds it to each request
itself, so a key never sits in an app's environment or logs. Replacing it
takes effect on the next request.

**Which apps may use each.** Hosted models cost money per request, so each
kind can be given to every app, which is the default, or to the apps you
choose, on the page's **Apps…** or with `outpost ai apps`. An app left out
gets a 403 saying so, and isn't shown the model in `/openai/v1/models`.
Every app still gets the variables either way.

Outpost doesn't pull Ollama models. Run `ollama pull` yourself; if a chosen
model is later removed, or a provider stops listing it, the page and
`outpost ai` say so, the daemon logs it at start, and apps get a 503 naming
it until you choose another.

**What's counted.** Each request is one line in the daemon's log: the app,
the kind, the provider and model, the status, the time taken and the tokens.
Prompts and replies are never logged. The page and `outpost ai` show each
app's requests, failures and tokens since the daemon started. Changes go in
the gateway's activity feed, a key only as having changed.

**Tokens.** An app's token is derived from its name and a key in `ai.db`, so
it is the same every time the app starts, across daemon restarts too, and
nothing that can be read back is stored. **New token** on the page, or
`outpost ai regenerate <app>`, replaces it and restarts that app; the old one
stops working at once. The token is how Outpost tells apps apart, for
counting and for who may use what.

The endpoint listens on loopback only. It isn't on the tailnet, behind the
gateway or reachable through Funnel. The design is in
`docs/design/ai-models.md`.

## Mail

Apps can get and send email through one Gmail account, each at its own
**plus address**: mail to `you+yarr@gmail.com` is Yarr's, and so is mail to
`you+k7q2@gmail.com` when `k7q2` is a random alias made for Yarr. Outpost
checks the inbox every minute over IMAP, keeps each routed message for its
app, labels it `Outpost/<app>` in Gmail and archives it. Mail to no route is
never opened or moved.

Every app is started with:

```
OUTPOST_MAIL_URL=http://127.0.0.1:47902
OUTPOST_MAIL_TOKEN=omail_…        # each app its own
```

and reads its mail at `GET $OUTPOST_MAIL_URL/v1/messages`, and sends at
`POST /v1/send` if it's been allowed to. Each address also has an **Atom
feed**, so a feed reader subscribes to the newsletters sent to it: give a
newsletter `you+k7q2@gmail.com`, paste that alias's feed link into Yarr, and
each issue arrives as an article, with no change to Yarr.
`outpost-service-spec.md` §16 has the app's side.

**Setting it up.** Turn on 2-Step Verification for the Google account, make an
[app password](https://myaccount.google.com/apppasswords), and enter the
address and app password on the admin-only **Mail** page, which tries the
login before saving it, and lists every app with who may send as you. The password is kept
as the secret `gmail-app-password` in `secrets.db`, never given to an app. Or,
without the portal:

```toml
[mail]
address = "you@gmail.com"
# password_secret = "gmail-app-password"   # set it with: outpost secret set gmail-app-password
# poll   = "1m"
# imap   = "imap.gmail.com:993"
# smtp   = "smtp.gmail.com:587"
# listen = "127.0.0.1:47902"
```

**Per app,** under its **Manage** menu in the catalog: its addresses and their
feed links, **New address…** to make an alias with a note saying what it's
for, **Remove…** to retire one, whether it may **send** (off by default; up to
100 messages a day, from its own address, so replies route back to it), and
its token. An app's inbox keeps its newest 500 messages.

## Notifications

With the login gateway on, Outpost and its apps can put a notification on
people's devices through standard Web Push: Safari on a Mac, Outpost added to
an iPhone or iPad's Home Screen, Chrome and Firefox. There's no Apple
developer account or Firebase project to set up.

**Turning them on** is each person's own doing, on their **Account** page:
**Turn on notifications** on each device, then choose which apps may send
them. On iPhone and iPad, add the portal to the Home Screen first (Share,
then Add to Home Screen), open it from there and sign in; iOS gives web
notifications only to an installed app. **Send a test notification** checks a
device end to end.

A device gets notifications while it's signed in. Signing it out, from the
account page's list of sign-ins or with **Sign out everywhere**, stops them.

**What sends them.** Outpost tells every admin when it gives up restarting an
app. Every app is started with:

```
OUTPOST_PUSH_URL=http://127.0.0.1:47903
OUTPOST_PUSH_TOKEN=opush_…        # each app its own
```

and sends with `POST $OUTPOST_PUSH_URL/v1/send`, naming users, not devices.
Apps can also publish CloudEvents under `outpost.<app>.notification.created`
on the [event bus](#event-bus), which the push service subscribes to with
deduplication on CloudEvents `id`.
Only users who can open the app receive its notifications, and an app may send
300 an hour. `outpost-service-spec.md` §17 and §19 have the app's side.

**Setting it up.** Nothing to do when `public_url` is https: push services are
given it as the contact for this server. With an http portal, give them an
address instead, though browsers only allow notifications on an https page
or `localhost`:

```toml
[push]
contact = "mailto:you@example.com"
# listen = "127.0.0.1:47903"
```

`push.db` holds the key every subscription was made against. Keep it in your
backups: if it's lost, everyone has to turn notifications on again.

## Event bus

Outpost embeds a NATS server with JetStream so managed apps can exchange
durable CloudEvents 1.0 messages without running an external broker. An app
declares what it publishes and subscribes to under `[bus]` in its manifest;
[the service contract](outpost-service-spec.md) §19 says how an app uses it,
and `docs/design/bus.md` how it's built.

Every app is started with:

```
OUTPOST_BUS_URL=nats://127.0.0.1:47904
OUTPOST_BUS_CREDS=~/.outpost/bus/creds/<app>.creds
OUTPOST_APP=<app>
```

Each app's `.creds` file lets it publish only the events declared under
`[bus] publishes` in its manifest, plus `outpost.<app>.notification.created`
for push notifications, and consume only from the subjects declared under
`[bus] subscribes`; undeclared publishes, undeclared subscriptions and
dynamic consumers are rejected by the broker. An app with no `[bus]` can send
notifications and nothing else.
New credentials are minted when the daemon restarts and when an app's `[bus]`
changes, and the app is restarted to pick them up. An app's name has to be
letters, digits, `-` or `_` (and not `dlq`) for it to get the bus.

Events are kept for 7 days. Each declared subscription gets a durable
consumer, which has 30 seconds to acknowledge an event before it's delivered
again. By default an event over 1 MiB is refused, the event stream is capped
at 1 GiB and the dead-letter stream at 256 MiB; past its cap, a stream drops
its oldest first. All three can be changed under `[bus]`, below.

**Dead letters.** An event an app fails to take in 5 tries, or refuses
outright with a reason (`TermWithReason`), moves to `outpost.dlq.<app>`. A
dead letter keeps the event as it was sent, which app and subscription
failed it, how many tries it had, when, and the app's reason if it gave one.
Replaying one puts the event back on the bus as it was sent and takes it
out of the dead letters. Every app subscribed to its subject gets it again,
not only the one that failed it; apps are expected to skip an event id
they've already handled (§19 of the contract), so the others should ignore
it. Fix whatever made the app fail it first, or it comes straight back. A
replayed event is marked as one on `/bus`, and carries `replayed_from` in the
API and `outpost bus events --json`.

Every bus capability (listing streams, browsing and searching events, live
tailing, inspecting subscriptions and how far behind they are, viewing and
replaying dead letters, and publishing a test event) is in each of:

- **the CLI**: `outpost bus …` (see [CLI](#cli)).
- **the dashboard**: the **Bus** tab, and the `Event Bus` commands in the
  `:` palette; `t` tails, `f` filters, `p` publishes, `r` replays the
  selected dead letter.
- **the portal**: an admin's **Event bus** page, `/bus`. It shows what
  needs attention first: dead letters grouped by subject and app, then each
  subscription with its waiting and being-handled counts (marked when it's
  behind), then the events, filtered by subject (`*` for one word, `>` for
  the rest), user, type, text and count, with a live tail. A test event and
  the streams' storage are folded below.
- **a JSON API** on the portal, under `/.outpost/api/bus/`:
  - `GET streams`: `{"running":…,"streams":[…]}`, each stream's subjects,
    events, bytes, subscriptions and retention.
  - `GET events`, with `stream`, `subject`, `user`, `type`, `q`, `since`,
    `until` (RFC 3339 or a length of time such as `15m`) and `limit` (default
    50, up to 500): `{"events":[…]}`, each with its `stream`, `sequence`,
    `subject`, `published_at`, `replayed_from` if it's a replay, and `event`,
    the CloudEvent.
  - `GET tail`, with `subject` (default `outpost.>`), `limit` (up to 500)
    and `timeout` (up to 30s): Server-Sent Events, one `cloudevent` per
    event, shaped like `events`'s.
  - `GET consumers`, with `stream`: `{"consumers":[…]}`, each with its
    `name`, `app`, `filter_subject`, `delivered`, `num_pending`,
    `num_ack_pending`, `num_redelivered` and `max_deliver`.
  - `GET dlq`, with `app` and `limit` (default 50): `{"entries":[…]}`, each
    with its `id`, `app`, `consumer`, `original_subject`, `deliveries`,
    `failed_at`, `reason` if the app gave one, and `event`.

    A browse of `events` or `dlq` reads for at most 5 seconds. If it runs out
    of time it answers with what it found and
    `"partial":{"stream":…,"through":N}`: messages older than sequence `N`
    weren't searched. A narrower subject or time range searches further.
  - `POST dlq/replay` with `{"id":"…"}`, a dead letter's `id` or its event's.
  - `POST publish` with `{"subject":…,"data":…}`, and optionally `user`,
    `type`, `source` and `subject_id`. The subject has to be an app's
    (`outpost.<app>.<object>.<action>`), never a wildcard or `outpost.dlq.*`.
- **an MCP server**: `POST /.outpost/mcp`, with the tools `bus_streams`,
  `bus_events`, `bus_tail` (up to 100 events or 30 seconds),
  `bus_consumers`, `bus_dlq_list`, `bus_dlq_replay` and `bus_publish`.

Events hold whatever apps send, and a test event reaches real apps, so only
admins use the bus from outside. The page takes an admin's portal session,
and its forms refuse a request from another site. The API's `GET`s take an
admin's session or an admin's access token; its `POST`s take only a token,
since a cookie would let another site's form send one. The MCP tools take
only a token. In each, a token made for some apps, or for the internet, is
refused: the bus carries every app's events.

Configure it in `~/.outpost/config.toml` if needed:

```toml
[bus]
# listen = "127.0.0.1:47904"   # loopback, with a fixed port
# retention_days = 7           # 1 to 365
# max_deliver = 5              # tries before a dead letter, 1 to 100
# max_events_mb = 1024         # disk for stored events, in MiB; the oldest go first past it
# max_dead_letter_mb = 256     # the same for dead letters
# max_event_kb = 1024          # the largest one event may be, in KiB, up to 8192
```

A changed cap takes effect at the next daemon restart.

If the bus can't start, for instance because its port is taken, the daemon
says so and runs on without it: apps get no `OUTPOST_BUS_*` variables until
it's fixed and the daemon restarts. Go apps can test against an in-process
bus with `github.com/sroberts/outpost/pkg/bustest`.

## Themes

With the login gateway on, the portal and every app that follows Outpost's
theme share one look. Pick it in `~/.outpost/config.toml`:

```toml
[theme]
name = "paper"   # night (the default), paper, graphite, ledger or terminal
mode = "auto"    # auto follows each device's light or dark setting; or light, or dark
density = "compact"  # comfortable (16px text, 44px controls) or compact (14px, 32px); default the theme's own

# Optional: change any token, in either rendition.
[theme.light]
accent = "#3b6fd4"
[theme.dark]
font-sans = '"Inter", system-ui, sans-serif'
```

Each theme has a light and a dark rendition. `night` is the portal as it
has always looked, and stays dark unless `mode` says otherwise. Each also
has a density: night and paper are comfortable, graphite, ledger and
terminal compact. Apps that follow the theme take their type sizes, spacing
and control heights from it. The gateway
reads `config.toml` when it starts, so restart the daemon after editing it.

An admin can also pick the theme, its light or dark, and its sizes on the
portal's **Theme** page, with a preview of each. That takes effect at once,
with no restart, and is kept in `~/.outpost/portal-theme.json` rather than
written into `config.toml`, so your file and its comments stay as you wrote
them. A pick on the portal wins over the file's `name` and `mode`, and over
its `density` when the pick names one; the file's `[theme.light]` and
`[theme.dark]` colours still apply on top. **Use config.toml's theme** on
that page forgets the pick.

Apps opt in. The theme is served on every app's own host at
`/.outpost/theme.css` and `/.outpost/theme.json`, and an app that links the
stylesheet and uses its `--op-*` variables follows whatever you pick. An app
that doesn't is unaffected. Beside them, `/.outpost/frame.json` gives an app
the portal's address and the signed-in user, so it can link home and offer
sign-out without hard-coding either. What an app has to do is in
[`outpost-service-spec.md`](outpost-service-spec.md) §18, and why it works
this way is in [`docs/design/themes.md`](docs/design/themes.md).

## Running without Tailscale

Tailscale is off for new installs and never required. To turn it off on an
existing install, run `outpost config --tailscale off`, or set:

```toml
[tailscale]
enabled = false
```

Then `tailscale_name` is no longer required in a manifest, `outpost add` stops
generating one, and the daemon never contacts Tailscale. Everything else —
supervision, health checks, restarts, backups, the dashboard — is unchanged, and
`outpost list` simply shows `-` in the tailnet column.

`outpost serve --tailnet=false` does the same for a single run without editing
the config; `--tailnet` forces it on.

Services still bind loopback, because that is what the service contract asks
for. Without Tailscale they are reachable from the machine itself; exposing them
further is between you and whatever you put in front of them — Outpost has no
`bind` setting, because it never binds the port itself.

## The login gateway

An optional HTTP front door in the daemon. People log in once at a portal and
reach each service at its own subdomain, `<name>.<domain>`, and every request
the service receives says who sent it. It's off unless you turn it on:

```toml
[gateway]
enabled    = true
public_url = "https://outpost.example"   # the portal, as browsers see it
# name            = "Home Outpost"       # what the portal calls itself; defaults to Outpost
# listen          = "127.0.0.1:8443"     # where the daemon listens
# domain          = "outpost.example"    # apps at <name>.<domain>; defaults to public_url's host
# tls_cert        = "/path/to/fullchain.pem"   # serve TLS directly; leave both unset
# tls_key         = "/path/to/privkey.pem"     # when something in front terminates it
# trusted_proxies = ["127.0.0.1/32", "::1/128"] # may set X-Forwarded-*
# allow_insecure  = false                # see below
# tailscale_name  = "outpost"            # the portal's own tailnet node; see below
# require_2fa     = false                # everyone needs a security key; see Security keys
```

With Tailscale on, that is all the setup it needs: each app is served at its
own node's tailnet address (below), with that node's certificate, and
`tailscale_name` puts the portal on the tailnet as a node of its own
([The portal on the tailnet](#the-portal-on-the-tailnet)). Without Tailscale, it needs a wildcard:
`*.outpost.example` resolving to the machine, and a certificate that covers
it, whether the gateway serves TLS itself or something in front of it does. A plain-http `public_url` is fine on loopback, behind a
proxy that terminates TLS, but with a network-facing `listen` Outpost rejects
the config unless `allow_insecure = true`, because passwords would cross the
network in clear.

With no users yet, `outpost serve` logs a one-time setup link that creates the
first admin; `outpost user add <name> --admin` does the same from a terminal.
The link stops working once anyone exists, or when the daemon restarts.

What a service receives on every request, once its user is logged in:

| Header | Example |
|---|---|
| `X-Outpost-User` | `alice` |
| `X-Outpost-Name` | `Alice Example` (may be empty) |
| `X-Outpost-Email` | `alice@example.com` (may be empty) |
| `X-Outpost-Groups` | `family,kids` |
| `X-Outpost-Identity` | an Ed25519-signed JWT, valid for 60 seconds, `aud` the app's host, `svc` the app's name |

Any `X-Outpost-*` header a client sends is removed first, and Outpost's own
cookie never reaches the service. The token verifies against the keys at
`/.well-known/jwks.json`, which `outpost auth rotate-key` replaces, keeping the
old key published for a day. With the gateway on, every service also gets
`OUTPOST_AUTH=gateway`, `OUTPOST_ISSUER` and `OUTPOST_JWKS_URL`; a running
service picks them up at its next restart.

With Tailscale on as well, a service's own tailnet address goes through the
gateway too, so there is no way in that skips the login. Its node serves
`https://<tailscale_name>.<tailnet>.ts.net` with the tailnet's certificate,
redirects plain http there, and hands every request to the gateway, which
treats that name as the app's address: the portal links to it and the login
sends you back to it. No wildcard DNS or certificate is needed for this. If
Tailscale gives the node a different name because the one asked for is taken
(`yarr-1`), the gateway uses the name the node actually got. Turning the
gateway on in an existing tailnet setup changes nodes from plain http on port
80 to this; `outpost daemon restart` picks it up.

### The portal on the tailnet

The gateway listens on loopback, so with nothing in front of it the portal
can't be reached from anywhere else, even when `public_url` names the
machine's tailnet address. `tailscale_name` gives the portal a tailnet node of
its own, run like a service's (`outpost __tsnet-node`, state in
`~/.outpost/tsnet/_portal/`), which serves HTTPS with the tailnet's
certificate and hands everything to the gateway:

```toml
[gateway]
enabled        = true
public_url     = "https://outpost.<tailnet>.ts.net"
tailscale_name = "outpost"
```

The node can't take the machine's own name, which the machine already has, so
it needs one of its own. It needs Tailscale on, and `public_url`'s host has to
be `<tailscale_name>.<something>`; Outpost refuses the config otherwise. No
service's `tailscale_name` may be the portal's. Like any node, it answers only
requests for its own name, so a peer can't name an app's host through it.

The portal's address is fixed when the daemon starts: its host, cookie names,
`OUTPOST_ISSUER` and the login links all come from `public_url`. So if
Tailscale gives the node another name because `outpost` is taken
(`outpost-1`), Outpost doesn't follow it. The daemon log says so in one line
naming both, and `outpost gateway status` shows a warning. Free the name in the
Tailscale admin console, or change `public_url` and `tailscale_name` to match,
and restart the daemon. `outpost gateway status` also shows the node's state
and, while it waits to be authorised, its login URL.

**Moving an existing setup over** is a one-time change by hand: set
`public_url = "https://outpost.<tailnet>.ts.net"` and
`tailscale_name = "outpost"` under `[gateway]`, then run
`outpost daemon restart`. Every service restarts with the daemon and picks up
the new `OUTPOST_ISSUER`. Browser sessions belong to the old host, so everyone
signs in again. If `tailscale serve` was forwarding the machine's name to the
gateway, it can be turned off with `tailscale serve reset`.

What the gateway decides goes in the activity feed, and `outpost gateway
activity` shows it: who signed in or out and from which address, failed and
throttled sign-ins, refused apps, password changes, use of the setup link,
security keys added, removed, used and refused, recovery codes used and
replaced, an admin's reset or requirement of a user's keys, access tokens
created, revoked and rejected, and updates, starts, stops, restarts and
backups done from the portal.
A failure is recorded the first time; repeats of the same one within ten
minutes become a single line, such as
`4 more failed sign-ins for "alice" from 192.0.2.7 since 21:14`. Throttled
attempts are counted by address alone, whatever name they try. A name
someone typed at the sign-in form is shown quoted, with control characters
escaped. `outpost user list` shows each user's last sign-in.

### The catalog

After signing in, the portal lists the apps you can open as stations on one
line, running apps first. An app that isn't up shows why ("Stopped after 3
crashes", "Stopped on purpose"), and an admin also sees the `outpost status`
command to look closer. Past a dozen apps a filter appears. The account page
adds and removes [security keys](#security-keys), and lists where you're signed in (the browser and system, when and from which
address you signed in, roughly when you were last active, and the apps you
opened there), and signs out any one of those devices, or every one but the
one you're using, along with every app they opened. It also changes your
password, which signs out every other device, and signs you out everywhere at
once. `outpost user sessions <name>` shows an admin the same list.

An admin also gets a **Manage** menu on each app: Start, Restart, Back up now
and Stop, whichever make sense for the state it's in, and Update when a newer
release is waiting. Everything but Start asks first and says what it will do,
since each takes the app away for a while. They go through the daemon's API,
as `outpost start` and the rest do. The row says what's under way, the page
refreshes until it's done (holding off while a menu is open), and the outcome
stays on the row for five minutes.
`outpost gateway activity` records who did what.

An open catalog keeps up with apps restarting on their own, and catches up when
you come back to its tab after 15 seconds or more away. It doesn't refresh on a
timer otherwise, or at all while its tab is out of view, because each load renews
the session and a forgotten tab should still sign out. So a crash that happens
while you're watching a quiet page shows once you reload.

Each app also shows what it's using, to everyone who can see it: a line such
as `2.0%  84 MB  1.2 GB`, with an icon for CPU, memory and storage, and under
**Last 24 hours** a small graph of each:

- **CPU** is a percent of one core, as `top` shows it, so a busy app on
  several cores can pass 100%. Each point is the busiest half minute in its
  quarter hour.
- **Memory** is the resident memory of the app's whole process group.
- **Network** is the bytes the gateway carried to (in) and from (out) the
  app. Only traffic through Outpost's gateway is counted; anything that
  reaches the app directly, on loopback or its own tailnet node without the
  gateway, isn't.
- **Storage** is the size of the app's storage directory, measured every ten
  minutes, whether or not it runs. A walk that stops short says "at least".

A gap in a graph is time the app wasn't running. The history is kept in the
daemon's memory, a day of it, and starts again when the daemon restarts; until
there's a full day, the graphs fill in from the right and say when they start.
CPU and memory are read with `/bin/ps` on macOS and from `/proc` on Linux.

What the catalog shows, and who may open an app, come from optional manifest
fields:

```toml
title        = "Yarr"                      # what the catalog calls it; defaults to the name
description  = "RSS reader"                # one line under the title
subdomain    = "rss"                       # serve at rss.<domain> instead of <name>.<domain>
hostname     = "yarr.tail1234.ts.net"      # or a full hostname instead (not both)
allow        = ["alice", "group:family"]   # who may open it; empty means everyone
hidden       = true                        # leave it out of the catalog (still reachable)
public_paths = ["/webhook/*", "/feed.xml"] # served without a login
```

- **`allow`** is checked on every request and before a sign-in link is
  issued; someone not on it gets a plain "No access" page. Admins reach every
  app and see every one, hidden ones marked. A name that matches no user or
  group yet is logged, not refused, so a manifest can come first. It also
  decides who may open the app's [raw TCP forwards](#raw-tcp-forwards).
  An app's **Who can open** setting, under its **Manage** menu in the
  portal, can set it instead: everyone who can sign in, or only the people
  and groups ticked. Like Internet access it wins over the manifest until
  **Use the manifest's setting** puts the manifest back, and it is held to
  the same rules. Ticking nobody is refused rather than read as everyone.
  From a terminal:

  ```
  outpost access <service>                 who may open it, and where that's set
  outpost access <service> --allow A...    only these usernames and group:<name>s
  outpost access <service> --everyone      everyone who can sign in
  outpost access <service> --reset         go back to the manifest's
  ```
- **`public_paths`** are for webhooks and feeds that carry their own
  credentials. A pattern is an exact path or a prefix ending in `/*`. With
  [`funnel = true`](#funnel-webhooks-from-the-internet) the internet reaches
  them too. An app's Internet access setting, under its **Manage** menu in
  the portal, can set them instead, and then wins over the manifest.
  Requests there still have every `X-Outpost-*` header and Outpost's cookie
  removed, and only a path already in its simplest form matches, so
  `/webhook/../admin` gets no exemption.
- A release's `outpost.toml` may set `title`, `description` and
  `public_paths`, which `outpost add` copies into the manifest. Who gets in and
  where the app lives stay the operator's call.
- With the gateway on, a service name that can't be a DNS label is a manifest
  error unless `subdomain` or `hostname` gives it an address.

Not built yet: app icons. The catalog marks each app with its station.

### People

An admin's **People** page (`/people`) lists everyone who can sign in and
where each stands: active, invited, invite expired, not set up, or turned off.
Nobody has to choose a password for anyone else:

- **Invite someone** takes a name (the username is made from it unless you
  give one), an optional email, groups, the apps they can open (of those not
  open to everyone, which adds them to each app's Who can open setting), and
  whether they're an admin, and shows a link, with a message ready to paste into a text or chat. The link
  opens a page that greets them by name, asks them to choose a password, and
  signs them in. It works once, for 7 days; making a new one ends the old.
  Ticking an app whose list still comes from its manifest copies that list
  into the app's portal setting with them added, so later edits to the
  manifest's `allow` don't reach it until **Use the manifest's setting**.
  An app a group you gave them already opens is left as it is.
- **Reset password** makes a link that works once, for an hour, for someone
  who has forgotten theirs. Their old password keeps working until they use
  it; then every session and access token they had ends. A reset never stands
  in for a security key: someone with one still needs it to sign in.
- **Edit** changes a name or email. An email another person already has is
  refused.

Each name opens that person's own page (`/people/<username>`), which holds
everything that changes their access:

- **Groups**, and **make an admin** or **stop being an admin**.
- **Apps they can open**, hidden ones too, and why: open to everyone, shared
  with them by name, or through a group.
- **Turn off** signs them out everywhere, revokes their access tokens and
  cancels any invite or reset link, until they're turned back on. Nothing of
  theirs is removed.
- **Where they're signed in**, with a Sign out for each device and **Sign out
  everywhere**, which revokes their access tokens too.
- **Security keys**: require one of them, or **reset** them for someone who
  has lost theirs (their keys and recovery codes go, and they sign in with
  their password next).
- **Set a password for them**, for someone sitting next to you. A reset link
  is the usual way, so you never know it.
- **Remove**, for good: you type their username to confirm.

Making someone an admin, resetting their keys, setting their password and
removing them each ask for your own password again, under the sign-in
throttle. You can't turn yourself off, remove yourself or change your own
admin rights there (another admin can), and your own password, keys and
sign-ins stay on your account page. Every change is recorded in the activity
feed with the admin who made it.

**Your details**, on everyone's account page, change your own name and email;
a new email asks for your password again, since reset links go there. An email
you set yourself isn't used to recognise your tailnet devices, and isn't sent
to your apps, until an admin saves it on the People page, where it's marked
"set by them", as it is in `outpost user list` and the TUI's people view:
otherwise anyone could type someone else's Tailscale login, or
claim an app account that's linked by email. An admin's own email counts as
confirmed. **Apps you can open** lists each app that's open to you and why:
open to everyone, through a group, or shared with you by name.

A link is shown once and never stored, only its hash. The token in it moves
into a cookie on arrival and out of the address bar, so it isn't left in the
browser's history. If the portal can only be reached on the tailnet, the
person needs to be on it too. `outpost user invite`, `user reset` and
`user edit` do the same from a terminal, and so does the dashboard.

**Emailing links.** With [Mail](#mail) set up, the invite form and the
invite and reset buttons offer to email the link to the person's address
(`--send` from a terminal). It comes from the account's `+outpost` address,
signed with the portal's name and the admin who made it, and answers go to
that admin when Outpost has a confirmed email for them. The link still shows
on the page, so if the email can't be sent, or doesn't arrive, you can send
it another way. The sign-in page's **Forgot your password?** emails a reset
link to whoever has the username or email typed, if they have a password and
an email an admin set or confirmed (one they typed themselves gets nothing
until an admin saves it). It gives the same answer whoever it names, sends
one person at most one link every 15 minutes, slows down an address that
keeps asking, and never replaces a live reset link an admin made. Without
mail it names the admins to ask instead. Outpost sends at most 100 messages
a day of its own, counted apart from every app's; what the form asks for has
a smaller limit of 20 a day, counted apart again, so a stranger working
through usernames can't stop admins sending invites.

Scripts can list and edit people with an admin's access token for every app:

```
GET  /.outpost/api/people           {"people": [...]}
POST /.outpost/api/people/edit      {"username", "display_name"} → {"person": ...}
```

The API makes no invite or reset link and changes no email: the token an
assistant needs for the MCP server below works on it too, and an assistant
with an HTTP tool could reach it. An email matters more than it looks, since
a tailnet login is matched by email to a person who has none linked. Links
and emails come from the People page, the dashboard, or `outpost user` over
the local socket; `edit` with an `email` answers 403.

A GET also takes an admin's session; a POST takes only a token, so no form on
another site can make one with a browser's cookie. A field `edit` leaves out
stays as it is, and `""` clears it.

And for an admin's assistant, an MCP server at `POST /.outpost/mcp/people`,
apart from the logs and bus server so connecting one doesn't connect the
other. Its tools are `list_people`, `add_person` and `rename_person`. It
deliberately can't make invite or reset links, make anyone an admin, or set
an email, not even a new person's: an assistant reads text it didn't choose,
and each of those lets someone into an account. Someone `add_person` adds
can't sign in until a person sends their invite from the People page.

### Security keys

Anyone can add a security key, such as a YubiKey or any FIDO2 key, or a
passkey on their phone or computer, as a second step after their password.
It works by WebAuthn, so it is tied to the portal's address and a look-alike
site can't use it; nothing is fetched from Yubico or anywhere else to check
one.

**Adding one.** On the account page, **Security keys** takes a name for the
key and your current password, then asks the browser, which asks you to
touch the key or confirm with the device. Add as many as you carry, and
remove one with your password. Removing one, as changing your password does,
signs out every other device and revokes your access tokens and connected
clients, since whoever has the key may be signed in with it; you stay signed
in where you removed it. The page lists each key, when it was added and when
it was last used.

**Signing in** with a key enrolled takes the password first, then a page
that asks you to touch the key. No session exists until the key answers, so
a password on its own reaches nothing. The second step lasts five minutes,
and wrong keys count against the same throttle as wrong passwords. A key
whose signature counter goes backwards is refused and recorded in the
activity feed, because that is what a copy of a key looks like.

**Recovery codes.** Adding your first key shows ten recovery codes, once.
Each signs you in once in place of the key, from the same page. Only hashes
of them are kept, and the account page says how many are left and makes a
new set (your password again), which replaces the old. Removing your last
key removes the codes with it. With the key and the codes both gone, an
admin runs `outpost user 2fa reset <name>`: it removes the user's keys and
codes and, as a password change does, ends every session, access token and
connected client they have. They sign in with their password and add a key
again.

**Requiring one.** `require_2fa = true` under `[gateway]` requires a key of
everyone; `outpost user 2fa require <name>` requires it of one user, and
`unrequire` stops. Someone required to have a key who has none yet still
signs in with their password, but that session reaches only their account
page, to add one: the catalog, apps, the sign-in handoff to an app, the admin
pages and Outpost's own API all send them there or say why not. Once they've
added a key they sign in with it like anyone else. `outpost user list` shows
each user's keys, and whether one is required, once anyone has one or must.

**What it doesn't cover.** Access tokens are their own credential and need
no key. [Raw TCP forwards](#raw-tcp-forwards) are let in by the device's
Tailscale login, not a portal sign-in, so they don't ask for one either.

**The portal's address.** A key belongs to the portal's host, `public_url`
without its port, and works there only. The portal is only served at that
host, so that is where every sign-in happens. Changing `public_url` to another
host leaves every key behind: sign in with a recovery code, or have an admin
reset you, then add your keys again.

**Plain http.** Browsers only let a page use a key in a secure context:
`https://`, or `http://localhost`. A plain-http `public_url` on any other host
can't use keys at all, so Outpost refuses `require_2fa = true` with one.

### Access tokens

Nothing without a browser can sign in, so scripts, agents and MCP clients use a
personal access token instead:

```sh
TOKEN=$(outpost token create alice --name backup-cron --app yarr --expires 90d)
curl -H "Authorization: Bearer $TOKEN" https://yarr.outpost.example/api/items
```

Only the secret goes to stdout, and that is the only time it is shown; the
database keeps a SHA-256 of it. `outpost token list` shows each token's scope,
expiry and roughly when it was last used, and `outpost token revoke <id>` ends
one. Like the password a browser sends, a token needs TLS to be safe on a
network.

**From the portal.** Anyone signed in can manage their own tokens under
**Access tokens** on the account page:
- **Make one.** Give it a name, choose every app you can open or only the
  ones you tick, and pick when it expires, from 7 days to a year, or never. It asks for your
  password again, so a session left open can't mint a credential that outlives
  it. The secret is shown once, with a copy button, on a page that isn't
  cached or linked to.
- **See them.** Each token lists its apps, when it was made, when it expires,
  and when and from which address it was last used.
- **Revoke** any you pick, at once.
- **Rotate** one, with your password. A new token replaces it, with the same
  name and apps and as long again, and the old one goes on working for a day
  so whatever uses it can be moved across. The replaced one is marked as
  such and can't be rotated again.

An admin's **Access tokens** page, `/tokens`, lists every user's tokens,
filtered by user or app, and revokes any of them. Making, rotating and
revoking tokens all go in the activity feed.

A request with a token is treated as that user: the same `allow` check on every
request, and the same `X-Outpost-*` headers and identity token, so an app can't
tell it from a browser. The app never sees the token itself.

- **An app with its own bearer auth.** Outpost only claims a bearer token that
  starts with `opat_`; any other `Authorization` reaches the app untouched. A
  client that needs both sends its app credential in `Authorization` and the
  Outpost token in `Outpost-Token`:

  ```sh
  curl -H "Authorization: Bearer $APP_KEY" -H "Outpost-Token: $TOKEN" \
    https://yarr.outpost.example/api/items
  ```

- **Scope.** A token reaches every app its user may open, or only those named
  with `--app` (repeatable, by service name). Naming an app grants nothing the
  `allow` list doesn't. `--expires` takes days (`90d`), weeks (`12w`) or hours
  (`24h`); without it a token doesn't expire.
- **From the internet.** A token works only on the tailnet unless it is made
  with `--internet`, which needs exactly one `--app` and an `--expires`. It
  then also reaches that app's MCP endpoint from the internet, if the app
  [puts it there](#claudes-connectors-an-mcp-endpoint-from-the-internet). `outpost token list` shows which
  tokens can, under `FROM`.
- **Apps only.** A token is refused on the portal, apart from its
  [MCP endpoints](#mcp-clients), and under `/.outpost/` on app hosts, so it
  can't reach the account page, updates or sign-in, and it never creates a
  session or sets a cookie. Tokens are managed from the CLI.
- **A failed token is an answer, not a fallback.** A token that is wrong, expired,
  revoked or out of scope gets a plain `401` with `WWW-Authenticate: Bearer`, and
  one whose user the `allow` list refuses gets a plain `403`; neither is
  redirected to the login. That holds on `public_paths` too and with a good
  session cookie alongside: a request with a bad token isn't quietly treated as
  anonymous. Too many rejected tokens from one address get a `429` with
  `Retry-After`, good tokens included, until it backs off. With no token, public
  paths and browsers work as they always have. A good token on a public path
  gets what a signed-in browser does there: no identity headers.
- **Ending them.** Disabling or removing a user, `outpost user logout`, signing
  out everywhere from the account page, and changing or resetting a password all
  revoke the user's tokens, and enabling the user again doesn't bring them back.
  Ending one browser session on the account page leaves tokens alone.

#### MCP clients

A service that serves MCP over Streamable HTTP says where in its manifest:

```toml
mcp_path = "/mcp"
```

An MCP client with an access token can then reach it at one address on the
portal, `https://<portal>/mcp/<service>`, as well as at its `mcp_path` on the
service's own address, `https://<tailscale_name>.<tailnet>.ts.net`. With the
portal [on the tailnet](#the-portal-on-the-tailnet), from Claude Code:

```sh
export OUTPOST_TOKEN=$(outpost token create alice --name claude-code --app sous --expires 90d)
claude mcp add --transport http sous https://outpost.<tailnet>.ts.net/mcp/sous \
  --header 'Authorization: Bearer ${OUTPOST_TOKEN}'
```

Claude Desktop reaches it the same way through a local `mcp-remote` bridge.

A request to `/mcp/<service>` goes through everything any token request does:
the throttle, the token, its scope and the app's `allow` list. It then goes to
the service at its `mcp_path`, with the query string kept, with `Host` set to
the service's own host, and with the same identity headers and identity token
(`aud` the service's host, `svc` its name) as anywhere else. It takes tokens only. With no
token it gets `401` with `WWW-Authenticate: Bearer`, never a sign-in page, and
a browser's session doesn't count. A bad, expired or out-of-scope token, a
service that doesn't exist and one with no `mcp_path` all get the same `401`,
so a token can't be used to find out which services there are. `outpost add
--mcp`, or a release whose descriptor says `mcp = true`, writes
`mcp_path = "/mcp"` for you; since a 401 can't say why, `outpost apply` and
the daemon's log warn about a manifest with `mcp = true` and no `mcp_path`.
Only the exact
path is routed: `/mcp/<service>/anything` isn't, and the old SSE transport,
which needs a second path, isn't supported. Responses stream, any `Set-Cookie`
the service sends is dropped (the portal's origin isn't the service's to set
cookies on), `Mcp-Session-Id` passes through, and a service that is down gets
a plain-text `502`. The portal answers OAuth discovery
(`/.well-known/oauth-protected-resource` and the like) with a plain `404`, so
a client whose token has stopped working reports that rather than looking for
a sign-in. There is no OAuth server. Claude's connectors on claude.ai and in
Claude's phone apps run in Anthropic's cloud, not on your tailnet, so they
can't use `/mcp/<name>`. They can use an app whose MCP endpoint is
[put on the internet](#claudes-connectors-an-mcp-endpoint-from-the-internet), with a token made for it.

## What Outpost trusts

Outpost is built for one person's machine, and its trust boundaries follow
from that. Knowing where they are tells you what adding a service means.

**A service is trusted as much as Outpost itself.** Every service runs as the
same user as the daemon, with no sandbox. It can read everything under
`~/.outpost` — `auth.db` with its password hashes and the keys that sign
identity tokens, `secrets.db` and the key that unseals it, so every other
service's secrets and the AI providers' API keys, `ai.db`, from which any
app's AI token can be made,
`config.toml` with the Tailscale auth key, each node's
tailnet identity — write a manifest, which is running any command as that
user, and talk to the control socket, which can add an admin or mint an
access token. `outpost add <url>` installs a release binary from a GitHub
repository; that is a decision to trust its author with the whole box. Read
the repository before you add it.

**Services trust the gateway by its headers, and so does anything else on the
machine.** A service listens on loopback and reads `X-Outpost-User` from the
gateway. Nothing stops another process on the machine — another service,
say — connecting to that port directly and sending the same header with any
name in it. The identity token in `X-Outpost-Identity` is the way a service
tells the gateway from a neighbour; the [service contract](outpost-service-spec.md)
says when to verify it. A service that verifies it also checks its `svc` claim
against `OUTPOST_SERVICE`, so a neighbour can't replay a token the gateway
minted for the neighbour itself. The login front door keeps the outside out; it does
not keep services apart from each other.

**A public path behind Funnel is on the internet.** With `funnel = true`,
anyone can send it anything, as often as they like. Outpost makes sure only
those paths are reachable, anonymously, but it can't tell a real webhook
from a forged one: the app has to check the signature. See
[Funnel](#funnel-webhooks-from-the-internet).

**An MCP endpoint on the internet is Claude acting as you.** With
`mcp_funnel = true`, the token sits in a connector's settings at Anthropic,
and Claude uses it, with every tool the app offers, writes included. What
Claude reads in a conversation, such as a web page or a recipe imported from
one, can steer what it does with them. See
[Claude's connectors](#claudes-connectors-an-mcp-endpoint-from-the-internet).

**Loopback is a trusted proxy.** By default `trusted_proxies` is the loopback
range, because that is where the tailnet nodes and `tailscale serve` connect
from, and they say in `X-Forwarded-For` who the client was. So can any other
local process, which then chooses the address the activity feed records and
the sign-in throttle counts by. Set `trusted_proxies` to exactly what is in
front of the gateway if that matters to you.

**Apps are one site.** Without Tailscale, every app is at `<name>.<domain>`,
and browsers treat those as one site: a page in one app can make a request
to another with the user's cookie, and the gateway adds the user's identity
to it. The gateway checks the origin of its own forms, not of an app's. An
app behind the gateway needs its own check on requests that change things;
the service contract asks for one. On the tailnet each app has its own
`.ts.net` name, which browsers keep apart. Under plain http, with the
`outpost` cookie in place of `__Host-outpost`, apps can also set cookies for
each other; use https anywhere that matters.

**A tcp forward is only as narrow as the service behind it.** The gateway
decides which Outpost users' devices may open a [raw TCP
forward](#raw-tcp-forwards), but it can't tell the service who they are, and
anyone allowed in talks to the service directly. Treat the forwarded port as
you would one open to those users on the internet: the service's own
authentication is what stands between them and it.

**Tailscale sees its own logs.** Each node is a `tsnet` program, and by
default tsnet sends its logs to Tailscale's log service, as the Tailscale
client does. Nothing of Outpost's goes in them, but it is traffic you didn't
configure; `TS_NO_LOGS_NO_SUPPORT=true` in the daemon's environment turns it
off, at the cost of Tailscale's support.

## Layout

Everything lives under `~/.outpost` (or `$OUTPOST_HOME`, or `--home`):

```
~/.outpost/
  services/<name>.toml     service manifests — the source of truth
  data/<name>/             default location for service storage
  logs/<name>.log          stdout and stderr, each line stamped with its time and
                           stream, rotated at 10 MiB, 3 kept
  backups/<name>/<ts>.tar.gz
  tsnet/<name>/            per-service Tailscale node identity
  state.db                 SQLite observed state and event log
  auth.db                  users, password hashes, sessions, signing keys,
                           linked tailnet logins (0600)
  secrets.db               secrets and their bindings, values sealed (0600)
  secrets.key              the key that seals them (0600)
  exposure.db              public paths, Funnel and MCP endpoints on the
                           internet, set on the portal, over the
                           manifests' (0600)
  ai.db                    AI models and their apps chosen on the portal,
                           and the key apps' AI tokens come from (0600)
  bus/                     embedded NATS/JetStream store, NKey seeds
                           (keys.json, 0600), and per-app creds/ (0600)
  config.toml              global settings, mode 0600 (optional)
  outpost.sock             control socket, mode 0600
  outpost.pid              running daemon's PID
  logs/outpost.log         the daemon's own log, rotated like a service's
  logs/outpost-access.log  every request the gateway answered, one JSON object
                           each, rotated the same way
  logs/outpost.out.log     the daemon's output as launchd keeps it (macOS;
                           journal on Linux)
```

`state.db` is a cache of observed reality, not the source of truth. Deleting it
and re-running `outpost apply` converges to the same running state; there is a
test for exactly that. The one thing it holds that is *not* a cache is your
intent: `outpost stop` records that a service should stay down.

`auth.db` is the opposite: nothing can rebuild it. It holds users, argon2id
password hashes, sessions (stored only as SHA-256 hashes of their tokens) and
the keys that sign identity tokens, so it lives apart from `state.db` and
should be backed up with the manifests. `outpost backup` covers service
storage, not this file. The same goes for `secrets.db`, which must be kept
with `secrets.key`, and for `exposure.db`, which records what the portal
set over the manifests: without it, each app goes back to its manifest's
public paths and Funnel. Without `ai.db`, the models go back to
`config.toml`'s and every app gets a new AI token when it next starts.

> **Note on socket paths.** Unix domain sockets have a hard length limit in the
> kernel (104 bytes on macOS). `~/.outpost/outpost.sock` is well under it, but a
> deeply nested `--home` can exceed it; Outpost reports this explicitly rather
> than failing with a bare `bind: invalid argument`.

## Running at startup

Outpost supervises the services; the init system supervises Outpost. Both
platforms are supported, and the generated file is the same shape either way:
start at boot or login, restart the daemon if it dies, and give it enough time
on the way down to stop its services in order.

```sh
outpost install            # write the launchd job / systemd unit
outpost install --enable   # write it and start it
outpost install --print    # print it without writing anything
outpost install --system   # boot-time service instead of per-user (needs root)
outpost uninstall          # stop it and remove it
outpost daemon restart     # restart the daemon through it
```

`install` writes the file and prints the commands that would enable it, rather
than running them — registering a background service should be a deliberate act.
Pass `--enable` to have Outpost run them for you.

Pass `--authkey` to save a Tailscale auth key to `config.toml`, as
`outpost config --authkey` does; that reads it from the terminal instead, out of
the process table and shell history. `TS_AUTHKEY` in the shell running
`install` isn't copied into the unit file, which other users can read.

If `config.toml` doesn't yet say whether to use Tailscale, `install` checks
whether Tailscale is running on the machine, says what it found, and asks
whether each service should get its own Tailscale identity. The answer is
written to `config.toml`, so it's asked once. `--tailscale` and
`--no-tailscale` answer without asking, and so does an auth key: `--authkey`
means on, unless the home already has a setting or
`--no-tailscale` is given. Otherwise, with no terminal, a new install gets
Tailscale off and an existing one is left as it is.

### Updating Outpost itself

```sh
outpost update --self --check   # what is installed, what is latest; changes nothing
outpost update --self           # install the latest release and restart the daemon on it
outpost update --self --to v0.2.0
```

`update --self` downloads a release of Outpost from GitHub, checks it against the
release's `SHA256SUMS`, and replaces the binary the daemon's launchd job or
systemd unit runs. Before anything stops, it runs the download to make sure it
is the release asked for and runs on this machine, and copies `auth.db` to
`~/.outpost/backups/auth-<old release>-<time>.db`, since a new daemon may
migrate it and nothing else can rebuild your users. Only the two newest of
those copies are kept, since each holds password hashes and keys as they were,
including ones you have since changed. Then it restarts the daemon
through the job, so **every service restarts with it**, just as with
`outpost daemon restart`.

If the new daemon doesn't come back as the new release within `--wait`, the old
binary is put back and the daemon restarted on that. `auth.db` isn't put back:
the copy is there if you need it. Otherwise the old binary is kept as
`<binary>.previous`.

It needs the job, since nothing else could start the new daemon, so install one
first. It refuses, changing nothing, when:

- this `outpost` is a development build with uncommitted changes, or from
  `go install`. There's no telling which release is newer than that; `--to` a
  tag, or `--force` for the latest. A clean `make build` between tags, such as
  `v0.2.0-30-g6c3ba82`, is the exception: it was made from v0.2.0, so any
  later release is an update for it, and it is refused only when the latest
  is no later than v0.2.0.
- the job runs a different binary from the `outpost` you ran. It names the one to
  run instead.
- the binary belongs to a package manager, such as Homebrew or Nix, or to another
  user, or its directory isn't writable. Update it the way it was installed.
- the release publishes no checksum for it. `--allow-unverified` installs it
  anyway.
- a service update is running, since the restart would end it with no rollback.
  Wait for it to finish.
- a manifest doesn't validate, since the new daemon wouldn't start and every
  service would stay down. Fix it first.
- another `update --self` is running, for this home or for another home whose
  daemon runs the same binary.

`--force` reinstalls the release that is already installed, or installs over a
development build; it doesn't override any of the above.

While it runs, `outpost daemon restart` refuses unless given `--force`, naming
the update of Outpost itself.

Going back works as it does for a service: an older release is only installed
when you name it with `--to`, and then with a warning.

#### From the portal

With the gateway on, the Updates page has a row for Outpost, and an admin can
install its latest release from there. It is `update --self` with no flags:
the same checks, download, `auth.db` copy, wait and rollback. Pressing the
button starts `outpost __self-update` as a process of its own, since the
daemon can't outlive its own restart. That process replaces the binary and
stops the daemon with SIGTERM, and launchd or systemd starts it again on the
new binary. **Every app restarts with it.** The page waits it out and reloads
once Outpost is back, with the result. The activity feed records who started
it and how it ended.

The row says why instead of offering the button when Outpost can't be updated
from there: a development build (other than a clean one made from a release older than the latest), a binary a package manager or another user
owns, a daemon that wasn't started by its launchd job or systemd unit (and so
wouldn't be started again), or a systemd system service, which has to be
updated on the host with `sudo outpost update --self`. While it runs, apps'
Update buttons are turned off and the catalog's Manage actions are refused,
and it won't start while one of those is under way. Its progress is kept in
`~/.outpost/self-update.json`. Its output goes to
`~/.outpost/logs/self-update.log` on macOS, and to
`journalctl --user -u outpost-self-update-<label>` under systemd.

### Upgrading

```sh
make install              # replace the binary
outpost install           # if needed; same flags as before, such as --system
outpost daemon restart    # put the daemon on the new binary
```

`outpost install` is only needed if the binary has moved or a new version has
added a question: it rewrites the service file and asks. If the job is already
loaded it says so rather than offering to load it again. launchd keeps the
definition it loaded, so if the file changed it prints the commands that apply
it, and those restart the daemon too.

### Restarting the daemon

`outpost daemon restart` restarts the daemon through its launchd job or systemd
unit, then waits until a new daemon answers on the socket and reports its
version. It can tell the new daemon from the old one, which may still be
answering or stopping its services, and if none comes up in `--wait` (three
minutes by default) it says which of those it was waiting for and where the log
is.

Services go down with the daemon and come back with the new one, so expect a
short outage for each. The old daemon stops them in order, each with SIGTERM and
SIGKILL after 10 seconds. The new one starts them again, apart from any you
stopped and any halted after a crash loop, which stay that way. If stopping takes
longer than the job's 60-second limit, the init system kills the daemon; on
launchd services still running then are reclaimed as orphans when the new daemon
starts, and on systemd they're killed with it.

It refuses, changing nothing, when:

- no job is installed for this home. A daemon you started by hand in a terminal
  is left running; stop and start it there. A job with the same label that runs a
  different `--home` isn't touched either.
- an update is running, since the restart would end it with no rollback. `--force`
  goes ahead.
- a manifest doesn't validate, since the new daemon wouldn't start and every
  service would stay down. `--force` goes ahead here too.

It looks for a per-user job and then a boot-time one, and `--system` skips the
first. A boot-time job needs root, so it runs its commands through `sudo` unless
you are root already. A job installed with `--label` takes the same `--label`.

### User scope versus system scope

| | Starts | Needs root | Where |
|---|---|---|---|
| default | at login | no | `~/Library/LaunchAgents`, `~/.config/systemd/user` |
| `--system` | at boot | yes | `/Library/LaunchDaemons`, `/etc/systemd/system` |

**This distinction matters on a headless machine.** The default installs a
per-user service, which starts when you log in — so a Mac Mini that reboots
unattended will not start Outpost until someone logs in. Either enable automatic
login, or install with `--system`.

On Linux the equivalent trap is lingering: a systemd user unit stops at logout
and does not start at boot unless `loginctl enable-linger <user>` has been run.
`outpost install` prints that command along with the others.

### What the generated files do

**macOS (launchd):** `RunAtLoad` and `KeepAlive` start the daemon and bring it
back if it exits. `ThrottleInterval` stops a daemon that fails immediately from
spinning. `ExitTimeOut` gives Outpost 60 seconds to stop its services before
launchd escalates to SIGKILL. Outpost's own output goes to
`~/.outpost/logs/outpost.{out,err}.log`.

**Linux (systemd):** `Restart=always` with `RestartSec=5`, and
`StartLimitIntervalSec=0` so systemd never gives up restarting.
`KillMode=mixed` sends SIGTERM to the daemon alone, so it can stop its services
in order, and `TimeoutStopSec=60` bounds that before systemd kills what is left.
Outpost's own output goes to the journal — `journalctl --user -u outpost -f`.

Per-service logs are files under `~/.outpost/logs/` on both platforms either way.

### Surviving an unclean shutdown

A daemon killed with SIGKILL — an OOM kill, a power cut, `kill -9` — never runs
its shutdown path, so its services keep running, reparented to init and still
holding their ports.

On startup Outpost finds those processes, using the PIDs recorded in `state.db`,
and stops them before starting replacements. Without that, every service would
restart-loop against a port its own orphan still held. A recorded PID is only
acted on if the process is alive *and* its command line matches the manifest's
binary — PIDs get recycled, and killing an unrelated process would be worse than
leaving an orphan.

Orphans are stopped rather than adopted: a process that is not the daemon's own
child cannot be waited on, so the supervisor could not observe it exiting.

## Backups

```sh
outpost backup plumbline          # one service
outpost backup                    # every service, in turn
outpost backup --list plumbline
outpost restore plumbline
outpost restore plumbline 2026-09-08T23-04-11
```

A backup stops the service, tars its storage directory to
`~/.outpost/backups/<service>/<timestamp>.tar.gz`, and restarts it if it was
running. A service you had already stopped stays stopped.

Restore stops the service, replaces its storage from the archive, and restarts
it. **Restore discards anything written since the backup**, including files the
archive does not contain. The previous directory is kept until the new one is
in place, so a failed restore does not destroy the data it was replacing.

Archives are plain `tar.gz` and can be unpacked with standard tools. Extraction
refuses entries that escape the target directory, including absolute paths,
`../` traversal, and writes through a symlink the archive itself created.

### Scheduling

Outpost has no scheduler of its own. It writes one for the init system instead —
a launchd calendar job on macOS, a systemd timer on Linux — so the scheduling is
handled by something already designed for it (spec §10, open question 2).

```sh
outpost backup --schedule daily --at 03:30      # write the job
outpost backup --schedule daily --enable        # write it and activate it
outpost backup --schedule hourly
outpost backup --schedule weekly --at 04:00
outpost backup plumbline --schedule daily       # one service rather than all
outpost backup --unschedule                     # remove it
```

As with `install`, it writes the file and prints the command that activates it
rather than running it; `--enable` opts in, and `--system` makes it a boot-time
job.

The systemd timer is `Persistent=true`, so a backup missed while the machine was
off runs once it comes back. Both jobs are one-shots — nothing restarts them
when the backup finishes.

On Linux the units are `outpost-backup.timer` and `outpost-backup.service`, so
`journalctl -u outpost-backup` shows the runs. v0.1.0 and earlier named them
`backup.timer` and `backup.service`; scheduling again with `--enable`, or
`--unschedule`, clears those old units, and only if Outpost wrote them.

## Tailscale

**Checked by hand.** On macOS, a node joined a real tailnet through the
interactive login URL and served its service over MagicDNS. Killing the node
left the daemon and the service running, and the node came back without a
new login. Killing the daemon ended the node with it. Then again behind the
login gateway: the node served `https://yarr.<tailnet>.ts.net` with a
certificate Tailscale issued on the first request, which took about half a
minute, redirected plain http there, and sent signed-out requests to the
portal's login. Not yet tried: an auth key, Linux under systemd, and more than
one service at a time.

```sh
TS_AUTHKEY=tskey-... outpost serve --tailnet
```

Each service gets its own `tsnet.Server`, named by `tailscale_name`, with node
state under `~/.outpost/tsnet/<service>/` so identities persist across restarts.
Each node runs in a child process, `outpost __tsnet-node`, so a Tailscale panic
ends that node, which the daemon restarts, rather than the daemon.
The node listens on the tailnet and reverse-proxies to `127.0.0.1:<port>`, so
the supervised process never binds anything but loopback. With the
[login gateway](#the-login-gateway) on, it serves HTTPS and proxies to the
gateway instead, so the tailnet address is behind the login.

Without an auth key, a node that needs a login gets a one-time URL, once each
time the node starts; a daemon restart gives a new one. `outpost status
<service>` shows it, and the daemon log has it too. A node gets the name it
asks for only if no other device on the tailnet has it, otherwise Tailscale
appends `-1`. To take a name over from an old device, delete that device in
the Tailscale admin console *before* logging the new node in.
Each service costs one device on your tailnet, and so does the portal with
`tailscale_name` set; check your plan's limit before this scales past a
handful. `funnel = true` puts an app's public paths on the internet; see
[Funnel](#funnel-webhooks-from-the-internet).

The `TAILSCALE` column of `outpost list` is what the node is doing, not only
what the manifest asks for:

| Shown | Meaning |
|---|---|
| the node's name | on the tailnet, under the name it was given (`yarr-1` if `yarr` was taken) |
| `needs login` | waiting to be authorised; `outpost status` has the URL |
| `starting` | coming up |
| `retrying` | the last attempt failed; `outpost status` says why |
| `-` | no node: the service isn't running, Tailscale is off, or it's `visibility = "gateway"` |

Joining the tailnet happens in the background: `Attach` records intent and
returns, so a node that is slow to register — or waiting on a first-run login
URL — never stalls supervision or the control socket. A failed attach is retried
with backoff (2s, doubling to 60s) until it succeeds or the service is detached,
and the reconcile loop re-asserts membership for every running service, so a
service cannot end up silently off the tailnet.

`outpost list`'s `VISIBILITY` column, `outpost status` and, for an admin, a
**Gateway only** tag in the portal's catalog say which apps have no node.

### Gateway-only apps

Not every app needs an address of its own on the tailnet. With
`visibility = "gateway"`, an app gets no node: Outpost never starts one, it
costs no device on the tailnet, and it needs no `tailscale_name`, even with
Tailscale on.

```toml
visibility = "gateway"
```

The gateway still serves it, behind the same login, in the two ways it serves
an app without a node:

- **In a browser,** at its gateway address, `<name>.<domain>` (or its
  `subdomain` or `hostname`), which the catalog links. That needs the wildcard
  DNS described under [The login gateway](#the-login-gateway). With the portal
  [on the tailnet](#the-portal-on-the-tailnet) and no `[gateway] domain`, the
  address is under the portal's node, which MagicDNS doesn't resolve, so only
  the next way in works; `outpost apply` warns about that.
- **From an MCP client** with an access token, at
  `https://<portal>/mcp/<name>`, when the app has an
  [`mcp_path`](#mcp-clients).

There is no path on the portal's own host for opening an app in a browser:
the app's pages would share the portal's origin, and with it the reach of the
signed-in user's portal session.

A `tailscale_name` alongside `visibility = "gateway"` is refused rather than
ignored, since it would name a node that never exists. `funnel`, `mcp_funnel`
and `tcp` are refused too, because each is served on the app's node, and the
portal's Internet access setting can't turn Funnel on for it. With the gateway
off the setting still validates, and `outpost apply` warns that only this
machine reaches the app. Switching an app between the two means adding or
removing its `tailscale_name`, which restarts it, so its node comes up or goes
away cleanly.

### Raw TCP forwards

A node proxies HTTP. For anything else — SSH into a git server, say — a
manifest can ask the node to carry raw TCP as well:

```toml
port = 23232                       # HTTP, as ever
tcp  = { 22 = 23231, 9418 = 9418 } # tailnet port = port on 127.0.0.1
```

`ssh soft.<tailnet>.ts.net` then reaches whatever listens on
`127.0.0.1:23231`. The service binds loopback for these ports too.

The gateway's login can't stand in front of a byte stream, so **with the
gateway on**, the node asks it about every connection instead. Tailscale
says which login the calling device is signed in to; the gateway turns that
into an Outpost user and applies the same rules an app request meets after
sign-in: the user must exist and be enabled, and be on the app's `allow`
list if it has one. Anything else — an unknown login, a device that belongs
to tags rather than a person, a gateway that doesn't answer — and the
connection is closed before the service sees a byte. Each connection, let in
or not, is a line in the daemon log; refusals also reach the activity feed.

A login belongs to a user when it is linked to them, or, failing that, when
it is the email of the one user with no link of their own:

```sh
outpost user tailnet scott scott@github   # a login that isn't an email
outpost user tailnet scott off            # back to matching by email
```

This is the device's Tailscale login, not a portal sign-in, so a
[security key](#security-keys) is never asked for here, even of a user
required to have one.

The service gets the connection as it came, from `127.0.0.1`, with no idea
who is calling: there is no header to put an identity in. It still has to
authenticate the caller itself — SSH keys, for a git server. The gate decides
who may reach it at all. A connection that is open when its user is disabled
stays open until it ends.

**With the gateway off**, as for HTTP, the tailnet is the boundary: any
device on it can connect.

Forwards are validated with the rest of the manifest: each port once, no
tailnet port 80 or 443, which the node uses, and never a forward to the
service's own HTTP `port`, which would reach the app without passing the
gateway. Changing them replaces the node without restarting the service.

### Funnel: webhooks from the internet

Some apps need to hear from the public internet: GitHub, Stripe or a chat
platform calling a webhook. With the gateway on, an app can have **exactly its
`public_paths`** answered there, through Tailscale Funnel, at the address it
already has on the tailnet:

```toml
tailscale_name = "tasking"
public_paths   = ["/webhooks/github", "/hooks/*"]
funnel         = true
```

```
https://tasking.<tailnet>.ts.net/webhooks/github   from anywhere
https://tasking.<tailnet>.ts.net/                  tailnet only, behind the login, as before
```

Or set the same on the portal: an admin's catalog links to **Internet
access**, which lists each app's public paths and whether Funnel is on, with
the addresses the internet can use. **A setting made there wins over the
manifest**, which stays the default for any app the page hasn't set. The page
says when it is overriding the manifest, and what the manifest says, and
"Use the manifest's setting" goes back to it. Changing either restarts the
app's tailnet node, not the app.

Nothing else is reachable from the internet: not the app's other paths, not
other apps, not the portal, sign-in, `/mcp/<name>` or `/.outpost/`. The one
other thing an app can put there is its own MCP endpoint, for tokens made for
it; see [Claude's connectors](#claudes-connectors-an-mcp-endpoint-from-the-internet). That holds because of
where requests go, not because of a check on each one. Funnel traffic arrives
on a listener of its own on the app's node, which sends it to a gateway
listener of its own on loopback, and that listener has code only for public
paths and those MCP endpoints:

- every `X-Outpost-*` header and Outpost's cookies are removed, and the app
  sees an anonymous request, as on a public path today;
- an Outpost access token (`opat_…` or `Outpost-Token`) is refused with a
  401, never passed on, so a leaked one can't be used from outside. The only
  exception is a token made with `--internet`, on its own app's MCP endpoint;
- the host must be the node's own name, for an app with Funnel on, and the
  path one of its public paths, with the same hardening against `..`, `%2f`
  and `;` tricks. Anything else is a bare 404, never a login page;
- bodies are capped at 25 MiB, GitHub's largest webhook; upgrades are
  refused; requests time out after a minute;
- an address that keeps being refused, a scanner say, is slowed down and
  then told to wait (429);
- each request is a line in the daemon log, with the client's address.

**The app still has to check each webhook's signature.** Only it has the
secret GitHub or Stripe signs with. Outpost's part is that only the paths the
app chose are reachable, with the body intact. Treat a public path behind
Funnel as being on the internet, because it is: its hostname is in public
certificate logs, and scanners will find it within minutes.

Funnel needs, in Tailscale:

- HTTPS turned on for the tailnet, which the nodes already need;
- the `funnel` attribute for the app's node in the tailnet policy. If yours
  doesn't grant it, add:

  ```json
  "nodeAttrs": [{ "target": ["autogroup:member"], "attr": ["funnel"] }]
  ```

  or narrow `target` to your own user.

Until then, the node serves the tailnet as usual and `outpost status <name>`
and the app's Internet access setting in the portal say Funnel is unavailable, with Tailscale's
reason. The node keeps trying, so granting the attribute is enough; no
restart is needed. Admins see a **Public** mark on an app in the catalog
while the internet can reach it.

### Claude's connectors: an MCP endpoint from the internet

Claude's custom connectors, on claude.ai and in Claude's iPhone and Android
apps, connect to an MCP server from Anthropic's cloud, never from your device.
Being on your tailnet doesn't help, and `/mcp/<name>` on the portal can't be
reached from there. An app can instead have **exactly its `mcp_path`**
answered on the internet, through Funnel, at its own address, for access
tokens made for that purpose:

```toml
tailscale_name = "sous"
mcp_path       = "/mcp"
mcp_funnel     = true
```

```sh
outpost token create alice --name claude-phone --app sous --internet --expires 90d
```

```
https://sous.<tailnet>.ts.net/mcp   from anywhere, with an internet token for sous
https://sous.<tailnet>.ts.net/      tailnet only, behind the login, as before
```

On claude.ai, add a custom connector with that URL. Under **Request headers**,
send `Authorization` with `Bearer opat_…`. Claude's phone apps then have it
like any other connector. Anthropic describes request headers as a beta for a
limited set of organizations. If adding a connector doesn't offer them, this
can't be used yet, since Outpost has no OAuth server. Add the connector for
yourself, not for a Team or Enterprise organization, which would send your
token for every member.

The switch is also in the portal, in the app's **Internet access** setting,
apart from its public paths. As there, **a setting made in the portal wins
over the manifest**, and "Use the manifest's setting" goes back to it.
Changing it restarts the app's tailnet node, not the app. It needs what
[Funnel](#funnel-webhooks-from-the-internet) needs in Tailscale.

What the internet gets:

- **Only that path, on that host.** The same exact match as `/mcp/<name>`, so
  `%2f`, `..`, `;` and trailing-slash variants aren't it. Every other path on
  the app is what it was: a public path if Funnel is on, and otherwise a
  `404`, or a `401` if it carries a token.
- **Only a token made for it.** Exactly one token, made with `--internet`,
  for this app alone. Any other token, including a good tailnet token, gets
  the same plain `401` with `WWW-Authenticate: Bearer` as an expired, revoked
  or missing one. Nothing falls back to a cookie, a public path or the login.
  A good token whose user the app's `allow` list refuses gets a `403`.
- **The token first.** Anthropic's addresses are shared by everyone using
  Claude. If a bad token slowed a shared address down, anyone could keep your
  connector out. So a good internet token is let through even while its
  address is backing off. Requests without a good token count against their
  address, and get a `429` while it owes time.
- **The rest of Funnel's rules.** Identity is set by the gateway, as on the
  tailnet. The app never sees the token, upgrades are refused, bodies are
  capped at 25 MiB, Outpost's cookies are removed, and any `Set-Cookie` from
  the app is dropped. Funnel ends a response after 75 seconds, so a
  long-lived stream reconnects.

You can see when it's on in several places:

- `outpost status <name>` has an `mcp funnel:` line with the address, or why
  it isn't working.
- The daemon's log says what the internet reaches once the node's Funnel is
  up.
- Admins see the **Public** mark in the catalog.
- The activity feed records the first time each internet token is used from
  the internet, with its address. Refusals stay out of the feed, as with
  Funnel; each request is a line in the daemon's log.

**Claude acts as you with it.** The connector holds the token, and Claude
calls the app's tools as the token's user in any conversation the connector
is on in, writes included. Text it reads there, from a web page, a file or a
recipe imported from a page, can try to steer it. Keep Claude asking before
it runs a tool, and prefer apps whose writes can be undone; Sous's deletes go
to the trash. `outpost token revoke <id>` ends a token at its next request.
Disabling the user or `outpost user logout` ends all of theirs. The design
is in `docs/design/mcp-over-funnel.md`.

## Development

```sh
go test ./...
go test ./... -race
go vet ./...
```

Layout follows `spec.md` §4. `internal/manifest` parses and validates;
`internal/runtime` starts and stops things; `internal/supervisor` decides what
*should* run and owns the reconcile loop; `internal/state` records what was
observed; `internal/ipc` carries CLI requests to the daemon; `internal/backup`,
`internal/tsnet`, `internal/autostart`, `internal/acquire`, `internal/config`,
`internal/version` and `internal/tui` are self-contained.

The supervisor's state is deliberately single-threaded. Its exported API hands
work to the reconcile loop through a command queue rather than locking, and runs
inline when no loop is running, so every method is safe to call from any
goroutine. `internal/runtime/testdata/fakeservice` is a real HTTP service that
can be told to crash or go unhealthy on demand, used by the runtime tests.

`make e2e` builds the binary, starts `outpost serve` in a fresh home with the
gateway on over TLS, and drives it from headless Chrome or Chromium: the setup
link, the catalog, an app behind the login, a restart from a Manage menu, and
signing out. Along the way it checks what only a browser can show: the
`__Host-` cookie's attributes, that the app sees the identity headers and
never the cookie, that `frame-ancestors` keeps the portal out of another
origin's frame, and that no page logs a script error or a CSP violation. It
lives in its own module, `e2e/`, and skips when no browser is found; set
`OUTPOST_E2E_CHROME` to point it at one.

## Deviations from the spec

`spec.md` is the design document and has not been updated as the code was
written. Where the two disagree, this section is current.

**`start_grace_seconds` is new.** Not in spec §5. Added because the reconcile
loop began healthchecking immediately after start, which put any slow-starting
service into a permanent restart loop.

**The state store has three extra columns.** Spec §8 lists `services(name,
runtime, status, pid_or_container_id, last_started_at, restart_count,
updated_at)`. This adds `desired` (your start/stop intent), `restart_epoch` (how
`outpost restart` reaches the daemon) and `halted` (whether the supervisor has
given up). They are load-bearing, not incidental.

**The manifest has `source` and `release`.** Not in spec §5. `outpost add`
writes them when it installs from a release, and `outpost update` reads them.
Neither affects what runs. Updating stays a command you run; spec §1's
deferral of automatic updates still stands.

**There is a web surface.** Spec §1 defers a web UI. The login gateway added a
portal for signing in and opening apps, and the portal has one management
control: an admin can update an app to its latest release. Everything else
stays in the CLI and the TUI.

**The CLI differs from spec §12.** Added: `serve`, `add`, `update`, `remove`,
`install`, `uninstall`, `config`, `version`, `user`, `auth`, `gateway`,
`--home` / `$OUTPOST_HOME`, `logs --events`, `backup --list`,
`backup --schedule`, `--tailnet`, `secret`, `ai`. `restore` takes the timestamp as optional,
defaulting to the newest archive. Not built: `outpost hermes publish`, which
spec §12 lists.

**A service may expose more than HTTP.** Spec §2 has a service listen on one
TCP port, and that port is HTTP. The manifest's `tcp` table adds raw TCP
forwards on the service's node, for protocols such as SSH, gated by tailnet
identity when the gateway is on; see [Raw TCP forwards](#raw-tcp-forwards).
The HTTP port is still the one Outpost probes and the gateway fronts.

**Outpost keeps secrets.** The spec has none; a credential went in a
manifest's `env`. `secrets.db` now holds values the daemon hands services as
environment variables, bound per service or to every one, and restarts what
uses one when it changes; see [Secrets](#secrets). The manifest is still the
source of truth for everything else: a binding to a service that isn't
declared does nothing until it is.

**Manifest reloading polls instead of using fsnotify.** Spec §6 calls for
fsnotify. The daemon hashes the manifest directory each tick and re-applies on
change, which avoids a dependency; fsnotify would only reduce reload latency
below one tick.

**Containers were dropped.** Spec §1 has services as "either a native process
or an OCI container", and §9 designs a container runtime. Outpost supervises
native Go processes only, so `image`, `container_args` and `container_engine`
are gone from the schema and `runtime` accepts only `"process"`. Spec §9 and
build step 8 no longer apply.

**Tailscale is opt-in for new installs.** Spec §1 and §7 have every service
on the tailnet, reachable only through Tailscale. New installs now start with
`tailscale.enabled = false`, and `outpost install` offers to turn it on when it
finds Tailscale running. Homes with no setting keep the old behaviour, on.

**There is a small web UI.** Spec §1 rules one out for v1. The login gateway
serves a portal for logging in and listing apps; managing Outpost stays in the
CLI and the TUI. Spec §7 also has tsnet as the only way in; the gateway is
another, and the two can run side by side.

**With the gateway on, tailnet nodes go through it.** Spec §7 has each node
reverse-proxy straight to the service on port 80. With the login gateway on,
a node serves HTTPS with its own tailnet certificate and proxies to the
gateway instead, so the service's tailnet address is behind the login, and
the portal links to that address. Without the gateway, nodes behave as spec
§7 describes.

**`funnel` is built.** Spec §1 has Funnel out of scope and §7 has
`funnel = true` refused until it was built deliberately. It now answers an
app's `public_paths`, and nothing else, from the internet; see
[Funnel](#funnel-webhooks-from-the-internet) and the design in
`docs/design/funnel-webhooks.md`. `/mcp/<name>` is not exposed that way.

**An app's MCP endpoint can be on the internet.** Spec §7 would accept
`funnel = true` for MCP only once the MCP auth question was answered. For
Claude's connectors it is answered without OAuth. An app opts in with
`mcp_funnel = true`, and only tokens made with `--internet`, for one app and
with an expiry, work there. See [Claude's connectors](#claudes-connectors-an-mcp-endpoint-from-the-internet)
and `docs/design/mcp-over-funnel.md`.

**The portal can override a manifest.** For `funnel`, `public_paths` and
`mcp_funnel` only, what an admin sets under an app's Manage menu in the portal is kept in
`exposure.db` and wins over the manifest, which stays the default. Like `auth.db` and
`secrets.db`, that file is authoritative rather than a cache.

**Outpost gives apps AI models.** The spec has nothing like it. `ai.db`
holds the models chosen on the portal and the key app tokens are derived
from; like `exposure.db`, it is authoritative rather than a cache. See
[AI models](#ai-models).

**Backup scheduling uses the init system.** Spec §10 leaves this open; Outpost
generates a launchd job or a systemd timer rather than growing a scheduler.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md): branch from `main`, run `make check`,
and keep each PR to one logical change. Questions go in an issue, see
[SUPPORT.md](SUPPORT.md); security problems go through
[SECURITY.md](SECURITY.md). Everyone taking part is expected to follow the
[code of conduct](CODE_OF_CONDUCT.md).

## License

[MIT](LICENSE).
