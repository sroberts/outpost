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
- **Per-app NATS accounts and credentials:** Outpost generates an Operator
  and the `OUTPOST` account (which holds JetStream) once in
  `~/.outpost/bus/keys.json` (`0600`). Each app gets an account of its own,
  created in memory at daemon start, and a signed NATS User JWT + NKey
  `.creds` file in `~/.outpost/bus/creds/<app>.creds` (`0600`).
  - The app's account reaches the `OUTPOST` account only through imports
    Outpost signs: a service import of `outpost.<app>.>` (so publishes get
    their PubAck), stream imports of its declared subjects, and service
    imports of its own consumers' `CONSUMER.INFO`, `MSG.NEXT` and `$JS.ACK`
    subjects. Separate accounts are what make this hold: in a shared account
    a client can name any subject as a request's reply, and JetStream's answer
    (a PubAck, or a pulled event the app wrote itself) would be stored as an
    event on another app's subject or in the DLQ; and every app could read
    every other app's `_INBOX` replies.
  - User permissions say the same again: publish only `outpost.<app>.>` plus
    those JetStream subjects; subscribe only `_INBOX.>` and the declared
    subjects. `outpost.dlq.>` is denied both ways, as are
    `$JS.API.CONSUMER.CREATE.>` and `$JS.API.STREAM.CREATE.>`.
  - An app's name becomes a subject token, so it must be letters, digits,
    `-` or `_`, and not `dlq`; a name that isn't gets no bus. A subscription
    whose consumer name is already another owner's is refused.
  - When a service's `[bus]` manifest changes, `SyncApps` revokes the old user
    in the app's account, replaces its imports, mints fresh `.creds`, updates
    durable consumers, and bumps the app's env revision so the supervisor
    restarts it cleanly. A removed app's user is revoked and its imports
    dropped. Because app accounts aren't persisted, a daemon restart leaves
    every earlier `.creds` file invalid.
- **Size caps:** `OUTPOST` is capped at 1 GiB and `OUTPOST_DLQ` at 256 MiB
  (oldest discarded first), and one event at 1 MiB, so a runaway publisher
  can't fill the disk.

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
  `OUTPOST_DLQ` with metadata headers (`Outpost-DLQ-*`). Operators can inspect
  and replay dead letters from every surface.
- An app that refuses an event with `TermWithReason("why")` dead-letters it at
  once: the router also follows
  `$JS.EVENT.ADVISORY.CONSUMER.MSG_TERMINATED.OUTPOST.*` and keeps the reason
  in `Outpost-DLQ-Reason`, which every surface shows (`reason` in the API's
  JSON). A bare `Term()` carries no reason and is not dead-lettered: the app
  meant to discard the event. nats-server's own terminations (a message
  deleted by stream limits, or an unacknowledged one deleted) are ignored.
- A replayed dead letter goes back on `OUTPOST` with an
  `Outpost-Replayed-From-DLQ` header. Event records carry it as
  `replayed_from`, so a replay can be told from the original send.
- A live tail reads through an ordered, ephemeral consumer (no durable name,
  dropped 30s after the reader goes). It is not a subscription, so consumer
  listings leave it out.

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
| View & replay dead letters | `GET /dlq`, `POST /dlq/replay` | `bus dlq list`, `bus dlq replay` | `bus_dlq_list`, `bus_dlq_replay` | DLQ pane / `r` | Dead letters, grouped by subject and app, + Replay |
| Publish a test event | `POST /publish` | `bus publish` | `bus_publish` | `p` / `:publish test event` | Publish form |

## Testing apps in-process

Go apps can import `github.com/sroberts/outpost/pkg/bustest` to launch an
in-process NATS/JetStream bus with real per-app `.creds`, durable consumers,
and DLQ routing inside `go test` without a running Outpost daemon.
