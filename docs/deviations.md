# Deviations from the spec

Where this code and spec.md disagree.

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
identity when the gateway is on; see [Raw TCP forwards](tailscale.md#raw-tcp-forwards).
The HTTP port is still the one Outpost probes and the gateway fronts.

**Outpost keeps secrets.** The spec has none; a credential went in a
manifest's `env`. `secrets.db` now holds values the daemon hands services as
environment variables, bound per service or to every one, and restarts what
uses one when it changes; see [Secrets](shared-services.md#secrets). The manifest is still the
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
[Funnel](tailscale.md#funnel-webhooks-from-the-internet) and the design in
`docs/design/funnel-webhooks.md`. `/mcp/<name>` is not exposed that way.

**An app's MCP endpoint can be on the internet.** Spec §7 would accept
`funnel = true` for MCP only once the MCP auth question was answered. For
Claude's connectors it is answered without OAuth. An app opts in with
`mcp_funnel = true`, and only tokens made with `--internet`, for one app and
with an expiry, work there. See [Claude's connectors](tailscale.md#claudes-connectors-an-mcp-endpoint-from-the-internet)
and `docs/design/mcp-over-funnel.md`.

**The portal can override a manifest.** For `funnel`, `public_paths` and
`mcp_funnel` only, what an admin sets under an app's Manage menu in the portal is kept in
`exposure.db` and wins over the manifest, which stays the default. Like `auth.db` and
`secrets.db`, that file is authoritative rather than a cache.

**Outpost gives apps AI models.** The spec has nothing like it. `ai.db`
holds the models chosen on the portal and the key app tokens are derived
from; like `exposure.db`, it is authoritative rather than a cache. See
[AI models](shared-services.md#ai-models).

**Backup scheduling uses the init system.** Spec §10 leaves this open; Outpost
generates a launchd job or a systemd timer rather than growing a scheduler.
