# Running apps

Adding, updating and describing the apps Outpost runs.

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
repository ships an `outpost.toml`, its declared args, healthcheck, `[bus]`
and so on become the manifest's defaults — see [outpost-service-spec.md](../outpost-service-spec.md)
§14 for what a service can declare. Flags you pass override it.

Outpost never builds from source; it only ever unpacks what the release
published. A repository with no usable release gets a clear error pointing back
at `--binary`. Private repositories work if you have
the `gh` CLI authenticated or `GITHUB_TOKEN` set; Outpost stores no credentials
of its own.

It validates the result against every other declared service *before* writing,
so a port or name collision is an error rather than something the next `apply`
discovers.

With the [login gateway](gateway.md#the-login-gateway) on, an admin can do the same from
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
`outpost add <url> --print` and edit the manifest yourself. Update does point
out two cases:
- If the release's `[bus]` differs from the manifest's, it prints the release's
  table for you to paste in before running `outpost apply`.
- If the `outpost.toml` has keys this Outpost doesn't read, it names them. Update only ever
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

A service whose binary is missing from `~/.outpost/bin/`, such as after
restoring onto a new machine
([disaster recovery](operations.md#a-new-machine)), is first reinstalled at the
release its manifest records, not the latest. That's the release that wrote its
data. No backup is taken for it: the release is the same, and a backup of an
app not yet restored would become the newest archive, the one `restore --all`
puts back.

### From the portal

With the [login gateway](gateway.md#the-login-gateway) on, an admin can do the same from
a phone. When an update is waiting, the catalog says so and links to
`/updates`; with nothing to install there's no link, but the page is still there.
The page puts the apps with a newer release first, each with a button to
update it, then any it couldn't check, then the ones already up to date, a line
each. With two or more waiting, **Update all** does what `outpost update --all`
does: one at a time, each backed up first, stopping at the first that doesn't
come up healthy. Outpost isn't one of "all", since restarting it would cut the
rest short; it has its own row, after the apps: see
[Updating Outpost itself](operations.md#updating-outpost-itself).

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
| `visibility` | `tailnet` | `tailnet` gives the app its own tailnet node, behind the gateway. `gateway` gives it none, so it's reached only through the gateway; `tailscale_name`, `funnel`, `mcp_funnel` and `tcp` are then refused. See [Gateway-only apps](tailscale.md#gateway-only-apps) |
| `healthcheck` | `/up` | Must start with `/` |
| `restart_policy` | `on-failure` | See below |
| `backoff_seconds` | `5` | Doubles per consecutive restart, capped at 300s |
| `start_grace_seconds` | `30` | Healthcheck failures do not count during this window |
| `funnel` | `false` | `true` answers `public_paths`, and only those, from the internet through Tailscale Funnel. Needs the gateway, a `tailscale_name` and at least one public path. An app's Internet access setting in the portal overrides it; see [Funnel](tailscale.md#funnel-webhooks-from-the-internet) |
| `source` | — | GitHub `owner/repo` the binary came from; what `outpost update` fetches |
| `release` | — | Release tag installed. Neither field changes what runs, so editing them restarts nothing |
| `mcp_path` | — | Where the service serves MCP (Streamable HTTP). Lets MCP clients with an access token reach it at `https://<portal>/mcp/<name>`; see [MCP clients](gateway.md#mcp-clients) |
| `mcp_funnel` | `false` | `true` answers `mcp_path`, and nothing else of the app, from the internet through Tailscale Funnel, for access tokens made with `--internet` for this app. Needs the gateway, a `tailscale_name` and an `mcp_path`. An app's Internet access setting in the portal overrides it; see [Claude's connectors](tailscale.md#claudes-connectors-an-mcp-endpoint-from-the-internet) |
| `[mcp_gateway]` | — | What the portal's one MCP endpoint, `/mcp`, offers of the app: `include = false` leaves it out, `tools` and `hide_tools` are globs on its own tool names, `read_only = true` offers only tools it marks read-only. Only `/mcp`; `/mcp/<name>` still offers every tool. Editing it restarts nothing; see [One endpoint for every app](gateway.md#one-endpoint-for-every-app) |
| `tcp` | — | Tailnet port to loopback port, for protocols that aren't HTTP, such as SSH. Needs a `tailscale_name`; not 80 or 443, and never the service's own `port`; see [Raw TCP forwards](tailscale.md#raw-tcp-forwards) |
| `[bus]` | — | Event bus declarations (`publishes` relative to `outpost.<app>.`, `subscribes` full `outpost.*` subjects). Outpost mints per-app NATS credentials and durable consumers; see [Event bus](shared-services.md#event-bus) |
| `secrets` | — | Shared secrets the app is started with, by name, e.g. `["openai-key"]`. Their values are set with `outpost secret set`, never in a manifest; a name with no secret yet is a warning, and the app gets it once it's set. See [Secrets](shared-services.md#secrets) |
| `[mail]` | — | `send = true` lets the app send mail as the account. Reading its own mail needs nothing. See [Mail](shared-services.md#mail) |
| `[ai]` | — | `llm = true` and `system1 = true` give the app those models, on top of whichever apps `config.toml` or the portal gives them to. See [AI models](shared-services.md#ai-models) |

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
