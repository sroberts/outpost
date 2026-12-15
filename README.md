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

<p><img src="docs/demo.gif" alt="outpost tui: the Overview, then the Services view with four running apps, one app's detail zoomed in, and its log in a panel" width="800"></p>

Recorded from [`docs/demo.tape`](docs/demo.tape) with [VHS](https://github.com/charmbracelet/vhs) against four stand-in apps.

## Contents

- [Why](#why)
- [Features](#features)
- [Install](#install)
- [Quick start](#quick-start)
- [Ways to use it](#ways-to-use-it)
- [Status](#status)
- [Documentation](#documentation)
- [Troubleshooting](#troubleshooting)
- [Development](#development)
- [Contributing](#contributing)
- [License](#license)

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

Install an [Outpost-ready app](docs/app-authors.md#outpost-ready-projects) and run the daemon:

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
[Running at startup](docs/operations.md#running-at-startup). To run a binary of your own, see
[Adding and removing services](docs/apps.md#adding-and-removing-services) and the
[manifest schema](docs/apps.md#manifest-schema).

The login gateway and Tailscale are off until you turn them on; see
[The login gateway](docs/gateway.md#the-login-gateway) and [Tailscale](docs/tailscale.md#tailscale).

## Ways to use it

| Interface | Start it | Use it for |
|---|---|---|
| CLI | `outpost <command>` | Everything; see [CLI](docs/cli.md#cli) |
| Terminal dashboard | `outpost tui` | Watch and control every app; see [Dashboard](docs/cli.md#dashboard) |
| Portal | `[gateway]` in `~/.outpost/config.toml` | Sign in to apps, and manage them from a browser; see [The login gateway](docs/gateway.md#the-login-gateway) |
| MCP servers | `POST /.outpost/mcp` on the portal | Let an AI assistant read logs and the event bus with an access token; see [Logs](docs/cli.md#logs) and [Event bus](docs/shared-services.md#event-bus) |
| JSON APIs | `/.outpost/api/` on the portal | Scripts; see [Logs](docs/cli.md#logs) and [Event bus](docs/shared-services.md#event-bus) |

## Status

Built and tested: manifest loading and validation, process supervision with
restart policies and backoff, SQLite state, the CLI, the daemon and its control
socket, autostart under launchd and systemd, backup/restore, the dashboard,
[updating a service](docs/apps.md#updating-a-service) from its GitHub releases, users, the
[login gateway](docs/gateway.md#the-login-gateway) with its [app catalog](docs/gateway.md#the-catalog) and
per-app access rules, and the [event bus](docs/shared-services.md#event-bus).

Not built: container services (`runtime = "container"` is rejected at apply
time), Hermes `SKILL.md` generation, and app icons in the catalog.

**Tailscale integration has been checked against a real tailnet,** on macOS
with interactive logins, alone and behind the login gateway; see
[Tailscale](docs/tailscale.md#tailscale). New installs start with it off; see
[Configuration](docs/configuration.md#configuration).

**Apps run as your user, with no sandbox.** Adding one means trusting its
author with the machine; [What Outpost trusts](docs/gateway.md#what-outpost-trusts) sets out
the boundaries.

Design rationale, and the parts not built yet, live in [`spec.md`](spec.md).
See [Deviations from the spec](docs/deviations.md#deviations-from-the-spec) for where this code
and that document disagree.

## Documentation

The README covers getting started. The rest of the reference is in `docs/`:

- [Running apps](docs/apps.md): adding, updating and describing the apps Outpost runs.
- [CLI, dashboard and logs](docs/cli.md): every command, the terminal dashboard, and reading logs.
- [Configuration](docs/configuration.md): `~/.outpost/config.toml`, themes, and running without Tailscale.
- [Shared services](docs/shared-services.md): what Outpost provides to the apps it runs: secrets, AI models, mail, notifications and the event bus.
- [The login gateway](docs/gateway.md): the portal, sign-in, people, security keys, access tokens, and what Outpost trusts.
- [Tailscale](docs/tailscale.md): a tailnet address per app, gateway-only apps, TCP forwards and Funnel.
- [Operating Outpost](docs/operations.md): where files live, running at startup, updating Outpost itself, and backups.
- [For app authors](docs/app-authors.md): the contract an app follows to run under Outpost, and the apps that already do.
- [Deviations from the spec](docs/deviations.md): where this code and spec.md disagree.
- [Building a new app with an agent](docs/new-app-with-an-agent.md)

## Troubleshooting

**`warning: no daemon running; showing declared services only`**
`outpost list` reads your manifests but nothing is supervising them. Start the
daemon with `outpost serve`, or keep it running with `outpost install --enable`
([Running at startup](docs/operations.md#running-at-startup)).

**`an outpost daemon is already running (pid N)`**
Another `outpost serve` owns this home, often the one `outpost install --enable`
started. Use it, or stop it before starting another. To run a second Outpost for
testing, give it its own home with `--home` or `OUTPOST_HOME`.

**An app keeps restarting**
Its healthcheck is failing or the process exits. Read why with
`outpost logs <service> --level warn`
([Logs](docs/cli.md#logs)), and check its
[restart policy](docs/apps.md#restart-policies) and
[startup grace](docs/apps.md#startup-grace) if it is slow to start.

**`... has no published release, or is private and no credentials were found`**
`outpost add owner/repo` only installs published releases. For a private
repository, run `gh auth login` or set `GITHUB_TOKEN`.

**`release vX publishes no asset for linux/arm64`**
The release has no binary for this machine. Name the asset pattern with
`asset = "...${GOOS}-${GOARCH}"` in the repository's `outpost.toml`, or add the
app from a binary you built with `--binary`
([Adding and removing services](docs/apps.md#adding-and-removing-services)).

**`checksum mismatch for ...; refusing to install`**
The download doesn't match the release's checksums, so nothing was installed.
Run the command again; if it keeps failing, the release itself is broken.

**An app has no tailnet address**
Tailscale is off until you turn it on. See [Tailscale](docs/tailscale.md#tailscale),
or [Running without Tailscale](docs/configuration.md#running-without-tailscale).

Something else? Ask in an issue ([SUPPORT.md](SUPPORT.md)).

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

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md): branch from `main`, run `make check`,
and keep each PR to one logical change. Questions go in an issue, see
[SUPPORT.md](SUPPORT.md); security problems go through
[SECURITY.md](SECURITY.md). Everyone taking part is expected to follow the
[code of conduct](CODE_OF_CONDUCT.md).

## License

[MIT](LICENSE).
