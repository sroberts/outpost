# For app authors

The contract an app follows to run under Outpost, and the apps that already do.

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
[Adding and removing services](apps.md#adding-and-removing-services). Soft Serve is
reached over HTTP until you add a `tcp` line for SSH to its manifest; its
README's [Running under Outpost](https://github.com/sroberts/soft-serve#running-under-outpost)
has the lines to add, and [Raw TCP forwards](tailscale.md#raw-tcp-forwards) explains them.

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
[docs/new-app-with-an-agent.md](new-app-with-an-agent.md) walks through
it: a token for the agent, the contract in the new repository, the agent
instructions that keep it in step, and how to check back after an upgrade.
