# Event bus

Outpost embeds a NATS server with JetStream in the daemon (`internal/bus`) so
every managed app has durable pub/sub messaging with zero extra services to
run. The app-facing contract is in `outpost-service-spec.md` §19.

## Architecture

- **Embedded broker:** `nats-server/v2` with JetStream file storage under
  `~/.outpost/bus/jetstream/`, pure Go (`CGO_ENABLED=0`).
- **Loopback by default:** Listens on `127.0.0.1:47904` (configurable via
  `[bus] listen` in `config.toml`). Remote inspection and management go
  through Outpost's gateway API, MCP server, and `/bus` Web UI behind
  Outpost's Tailscale and authentication boundary.
- **Disjoint streams:**
  - `OUTPOST` captures `outpost.*.*.*`, `outpost.*.*.*.*`, and
    `outpost.*.*.*.*.*` (`outpost.<app>.<object>.<action>[...]`), with 7-day
    retention and a 2-minute JetStream publish deduplication window.
  - `OUTPOST_DLQ` captures `outpost.dlq.*` (`outpost.dlq.<app>`), with 7-day
    retention.
- **Per-app NATS credentials:** Outpost generates an Operator and Account
  keypair once in `~/.outpost/bus/keys.json` (`0600`) and mints a signed NATS
  User JWT + NKey `.creds` file per app in `~/.outpost/bus/creds/<app>.creds`
  (`0600`).
  - Publish is restricted to `outpost.<app>.>` plus the JetStream API subjects
    needed to pull/ack that app's own durable consumers.
  - Subscribe is restricted to `_INBOX.>` and the exact subjects declared in
    `[bus] subscribes` in `services/<app>.toml`. Dynamic consumer creation
    (`$JS.API.CONSUMER.CREATE.>`) and `outpost.dlq.>` are explicitly denied.
  - When a service's `[bus]` manifest changes, `SyncApps` revokes the old user
    key in the account JWT, mints fresh `.creds`, updates durable consumers,
    and bumps the app's env revision so the supervisor restarts it cleanly.

## Delivery, deduplication, and DLQ

- Delivery is **at-least-once**. JetStream's `Nats-Msg-Id` window deduplicates
  retried publishes; consumers must still deduplicate on CloudEvents `id`
  (for example in a per-app SQLite table, as `internal/push` does in
  `seen_events`).
- Each declared subscription gets a deterministic durable pull consumer named
  `<app>-<subject-without-outpost-prefix>` (dots replaced by `-`, `*` by
  `any`, `>` by `all`) with `MaxDeliver = 5` (configurable via
  `[bus] max_deliver`).
- When a message exceeds 5 failed deliveries, Outpost's internal advisory
  router (`$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.OUTPOST.*`) fetches the
  original payload from `OUTPOST` and publishes it to `outpost.dlq.<app>` on
  `OUTPOST_DLQ` with metadata headers. Operators can inspect and replay dead
  letters from every surface.

## Notifications on the bus

`internal/push` subscribes to `outpost.*.notification.>` via durable consumer
`outpost-push-notifications`, deduplicating CloudEvents `id` in `push.db`'s
`seen_events` table and delivering via the existing Web Push pipeline. The
legacy `POST /v1/send` loopback endpoint remains available for existing apps.

## Access parity

All six bus capabilities are exposed with full parity across all five surfaces:

| Capability | API (`/.outpost/api/bus/*`) | CLI (`outpost bus ...`) | MCP (`/.outpost/mcp`) | TUI (`Bus` tab + palette) | Web (`/bus`) |
| --- | --- | --- | --- | --- | --- |
| List streams & status | `GET /streams` | `bus streams` | `bus_streams` | Streams pane / `:bus streams` | Streams table |
| Browse & search events | `GET /events` | `bus events` | `bus_events` | Events pane / `f` | Search form + list |
| Tail live events | `GET /tail` (SSE) | `bus tail` | `bus_tail` | `t` / `:tail live bus events` | Live tail toggle (SSE) |
| Inspect consumers & lag | `GET /consumers` | `bus consumers` | `bus_consumers` | Consumers pane / `:bus consumers` | Consumers table |
| View & replay dead letters | `GET /dlq`, `POST /dlq/replay` | `bus dlq list`, `bus dlq replay` | `bus_dlq_list`, `bus_dlq_replay` | DLQ pane / `r` | DLQ table + Replay |
| Publish a test event | `POST /publish` | `bus publish` | `bus_publish` | `p` / `:publish test event` | Publish form |

## Testing apps in-process

Go apps can import `github.com/sroberts/outpost/pkg/bustest` to launch an
in-process NATS/JetStream bus with real per-app `.creds`, durable consumers,
and DLQ routing inside `go test` without a running Outpost daemon.
