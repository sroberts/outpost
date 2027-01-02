# CLI, dashboard and logs

Every command, the terminal dashboard, and reading logs.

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
outpost backup [service]         archive a service's storage (every service and Outpost's own data if omitted)
outpost backup --list <service>  list existing backups
outpost backup --prune [--dry-run] [service]
                                 remove older backups that [backup] doesn't keep
outpost backup --verify [service]
                                 read backups back and check them against their checksums
outpost restore <service> [ts]   restore from a backup (newest if ts omitted)
outpost restore <service> --to <dir> [ts]
                                 unpack a backup into an empty folder, leaving the service alone
outpost restore --all [--yes]    restore every service from its newest backup
outpost restore --outpost [ts]   restore Outpost's own data (the daemon must be stopped)
outpost tui                      launch the dashboard
outpost config [--init]          show the global configuration, or write a starter
outpost config --tailscale on|off
                                 turn per-service Tailscale identities on or off
outpost config --authkey         save a Tailscale auth key, read from the terminal
                                 or stdin (--no-authkey removes it)
outpost version                  print the build identity of this binary
outpost install [--system]       install the launchd/systemd autostart service
                                 (and offer a nightly backup schedule; --backup-schedule daily|none)
outpost uninstall [--system]     stop that service and remove it
outpost daemon restart           restart the daemon through that service and wait
                                 for it to come back (--force, --wait D)
```

Users log in through the [login gateway](gateway.md#the-login-gateway). They're managed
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
outpost gateway status           the portal address, the apps it routes, and which are in /mcp
outpost gateway activity [-n N]  sign-ins, failures and refusals at the gateway
```

[Secrets](shared-services.md#secrets) are managed the same way:

```
outpost secret set <name> [--env VAR] [--service S]... [--global] [--value-stdin]
                                 create a secret, or rotate its value; prompts for
                                 it with no echo, or reads all of stdin
outpost secret list              secrets, their variables and who gets them
outpost secret bind <name> <service>|--global
outpost secret unbind <name> <service>|--global
outpost secret rm <name>         delete a secret
```

[AI models](shared-services.md#ai-models) too:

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

Tasks are prompts the LLM works through with apps' tools, each a file in
`~/.outpost/tasks/`:

```
outpost task list                every task, when it next runs and how it last went
outpost task show <name>         one task, and its file
outpost task add <name> --app A... --prompt TEXT
                                 write a new one, run as you if you're the only
                                 user, or as --owner U
  --prompt-file F                read the prompt from a file, or - for stdin
  --schedule "0 7 * * 1-5"       run on a cron schedule, or
  --at "tomorrow 09:00"          run once; "fri 17:30" and "2027-01-04 09:00" do too
  --write                        offer tools that change things, not only those
                                 their app marks as read-only
  --tools GLOB, --hide-tools GLOB
                                 narrow the tools, by names like span__get_day
  --off                          don't let the schedule start it yet
outpost task enable <name>       let its schedule or time start it
outpost task disable <name>      stop that; it still runs when asked
outpost task rm <name> [--yes]   delete its file; its past runs are kept
outpost task run <name>          run it now, and wait for its result
outpost task runs <name> [run]   its past runs, or what one did and said
```

Budgets and the rest are set in the file, and a change to it is picked up
within seconds.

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
can be filtered by level; [the service contract](../outpost-service-spec.md) §7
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
service contract](../outpost-service-spec.md) §3). A client can't choose it:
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
