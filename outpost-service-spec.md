# Outpost Service Spec

What a service must do to be supervised by Outpost. Hand this to whoever — or
whatever — is writing the service.

Outpost does not care what your service does internally, what language it is
written in, or how it is structured. It cares about six things: how you listen,
how you report health, how you take configuration, where you put state, how you
exit, and how you log. Everything below is derived from the running code, not
from intent; where Outpost's behaviour has a number attached, that number is
what the code actually uses.

Companion documents: [`README.md`](README.md) for operating Outpost,
[`spec.md`](spec.md) for its design.

**Getting this document from a running Outpost.** Each Outpost serves the
version of this contract it actually implements at
`<portal>/.well-known/outpost-service-spec.md`. That address is public, and its
`ETag` is the contract's revision. `<portal>/.well-known/outpost.json` takes a
portal session or an access token (`Authorization: Bearer opat_…`). It reports
the build that's running, `contract.revision`, the identity issuer and JWKS
URL, and the features below, each with its section. Record the revision you
built against. When it changes, read this document again. `outpost spec`
prints the copy carried by the binary on disk.

---

## 1. Listen on one TCP port, on loopback, in plain HTTP

- **One port.** The operator declares it in the manifest. Your service must
  listen on exactly that port.
- **Loopback only.** Bind `127.0.0.1`, not `0.0.0.0`. Outpost reaches you on
  `127.0.0.1:<port>`, and when Tailscale is enabled your service gets its own
  `tsnet` node, `<tailscale_name>.<tailnet>.ts.net`, which reverse-proxies to
  that same address, unless the manifest says `visibility = "gateway"`. With the login gateway on as well, that node serves HTTPS
  and passes every request through the gateway's login before it reaches you
  (§3). Binding a public interface defeats the model: nothing should be
  reachable except through Tailscale and the gateway. An installation running
  with `tailscale.enabled = false` reaches services on loopback only, so the
  same rule holds.
- **Plain HTTP.** Outpost probes `http://127.0.0.1:<port><healthcheck>`. Do not
  terminate TLS yourself. Your Tailscale node terminates it, with a certificate
  for its own name; a service that only speaks HTTPS on loopback will fail
  every healthcheck.

### How you learn your port

Outpost does *not* tell you your port. The operator writes it twice in the
manifest — once in `port`, so Outpost knows where to probe, and once in whatever
way your service actually takes it:

```toml
binary = "/opt/outpost/bin/plumbline"
args   = ["serve", "--port", "8081"]   # how your service learns the port
port   = 8081                          # where Outpost probes
```

Outpost now catches the common case: `outpost apply` rejects a manifest whose
`port` disagrees with a `--port`/`-port` argument, because otherwise your service
runs fine while Outpost health-checks a port nothing is listening on and
restart-loops it forever.

That check is a heuristic — it only recognises the conventional spellings. If
your service takes its port some other way (`--listen`, `-p`, a config file),
nothing validates the agreement and the mismatch is yours to avoid.

**What to do about it:** accept the port from *both* a flag and an environment
variable, preferring the flag. Support `OUTPOST_PORT` specifically — it costs
three lines, and every manifest `outpost add` generates sets it, so supporting
it means the operator need not write `args` at all. Never hard-code a port, and
never pick one dynamically: Outpost has to know it in advance.

### Protocols that aren't HTTP

Your HTTP port is the one Outpost probes and the gateway fronts. If you also
speak something else — SSH, a database wire protocol, `git://` — the operator
can have your tailnet node carry it as raw TCP:

```toml
port = 8081                  # HTTP: healthcheck, gateway, as above
tcp  = { 22 = 2222 }         # tailnet port = your port on 127.0.0.1
```

The same rules hold for these ports: bind `127.0.0.1`, take each port from a
flag or the environment, never pick one dynamically. Outpost doesn't tell you
which ports it forwards; the operator writes them twice, as for `port`.

What changes is what reaches you (§3). The gateway can't log a byte stream
in, so with it on the node asks it about each connection instead and lets in
only devices whose Tailscale login belongs to an Outpost user allowed to open
your app. You don't learn which user: every connection arrives from
`127.0.0.1`, with nothing added to it. So:

- **Authenticate on these ports yourself.** The gate narrows who can reach
  you to people the operator has given an account; it doesn't say which of
  them is calling. Your SSH keys, passwords or tokens decide what each may do.
- **Don't trust the source address.** It is always loopback; per-address
  limits and logs see one client.
- **Never forward to your HTTP port.** It would reach you without the
  gateway's login or identity headers; `outpost apply` refuses it.

With the gateway off, any device on the tailnet can connect, as for HTTP.

---

## 2. Serve a healthcheck

- **Path:** `/up` by default; the operator may configure another. It must begin
  with `/`.
- **Success:** any 2xx. Redirects are followed, so a 302 landing on a 200 counts
  as healthy. Anything else — 3xx that does not resolve, 4xx, 5xx, connection
  refused, timeout — is a failure.
- **Method:** `GET`. No headers are sent. No authentication is performed, so the
  healthcheck must not require any.
- **Response body is ignored.** Outpost reads and discards up to 4 KiB. Return
  whatever you like, or nothing.

### Timing you must live within

| Behaviour | Value |
|---|---|
| Probe interval | every reconcile tick, 3s by default |
| Per-probe timeout | 2s |
| Consecutive failures before restart | 3 |
| Startup grace before failures count | `start_grace_seconds`, 30s by default |

So a running service that stops answering is restarted after roughly three
consecutive failures — on the order of ten seconds. Design accordingly:

- **Keep it cheap.** It runs every 3 seconds forever. It must not query a
  database, take a global lock, or allocate meaningfully.
- **Answer within 2 seconds**, always. A healthcheck that occasionally takes
  longer is a healthcheck that occasionally restarts your service.
- **Do not report healthy before you are ready.** If you bind the port before
  you can serve real traffic, return 503 until you can. That is what the startup
  grace window is for.
- **Think carefully before reporting unhealthy for a dependency outage.** If
  your database is down and you return 500, Outpost will restart you — which
  will not fix the database, and loses whatever in-memory state you had. Prefer
  reporting healthy-but-degraded, and let the healthcheck mean "this process is
  working," not "the whole system is working."

### Starting slowly is fine

You get `start_grace_seconds` (default 30) from process start before failed
healthchecks count against you. During that window Outpost reports your status
as `starting` and leaves you alone. The window ends early at your first
successful healthcheck.

If your service genuinely needs longer — large migrations, a big index to
load — tell the operator to raise `start_grace_seconds` rather than faking
health. A crash during the grace window is still a crash and is restarted per
policy; the grace covers slow healthchecks, not a process that exits.

---

## 3. Take configuration from environment variables or flags

Outpost injects, in this order:

1. The daemon's own environment
2. Every key in the manifest's `env` table
3. Every secret bound to the service (see [Secrets](#secrets)), replacing a
   manifest `env` key of the same name
4. `OUTPOST_AI_URL` and `OUTPOST_AI_TOKEN`, for the operator's models (see
   [AI models](#ai-models))
5. With the login gateway on: `OUTPOST_AUTH=gateway`, `OUTPOST_ISSUER` and
   `OUTPOST_JWKS_URL`
6. `OUTPOST_SERVICE`, your own name from the manifest, and
   `OUTPOST_STORAGE_DIR`

What Outpost sets comes after the manifest's `env` and therefore always wins —
a manifest cannot hand your service the wrong storage path, or claim a gateway
that isn't there, even by mistake.

There is no shared configuration file format and Outpost will never write one
for you. Read your configuration from the environment, from flags in `args`, or
from a file inside your storage directory that you manage yourself.

Do not expect a config file at a well-known path, and do not require an
interactive prompt, a TTY, or a login step at startup. Outpost starts you
unattended.

### Behind the login gateway

When `OUTPOST_AUTH=gateway` is set, Outpost has already authenticated every
request you receive, on every path, except its own healthcheck on loopback.
This is how an operator gets one login for all their services, so:

- **Present no login of your own.** Treat the request as signed in. If your
  service has optional built-in authentication — a password flag, accounts
  with passwords — leave it off when `OUTPOST_AUTH=gateway`, or the operator
  signs in twice. That's about logins, not records: keep whatever you need to
  know about each user, keyed on their username (§20).
- **Learn who is calling from the headers.** Every request carries:

  | Header | Contents |
  |---|---|
  | `X-Outpost-User` | the username |
  | `X-Outpost-Name` | display name; may be empty |
  | `X-Outpost-Email` | may be empty; an address the user set themselves is left out until an admin confirms it |
  | `X-Outpost-Groups` | comma-separated; may be empty |
  | `X-Outpost-Identity` | an Ed25519-signed JWT (`alg` `EdDSA`) |
  | `X-Outpost-Request-Id` | the gateway's id for this request |
  | `X-Outpost-Theme` | the Outpost's theme, as `<name>; mode=<auto\|light\|dark>` (§18) |

  The gateway removes any `X-Outpost-*` header a client sends before setting
  its own, so nothing that came through the gateway can forge them. But your
  port is on loopback, and the gateway is not the only thing on the machine:
  any other process there — another service Outpost runs, for one — can
  connect to your port directly and send whatever `X-Outpost-User` it likes.
  The plain headers are fine for knowing who is using you; for anything a
  neighbour on the machine must not be able to do as someone else, verify
  `X-Outpost-Identity` against the keys at `OUTPOST_JWKS_URL`: `iss` is
  `OUTPOST_ISSUER`, `svc` is `OUTPOST_SERVICE`, `sub` is the username, and it
  also carries `name`, `email` and `groups`. It lives for 60 seconds, so
  verify per request rather than keeping it. Check `svc`, not just the
  signature: the gateway mints tokens for every service with the same keys,
  so a neighbour holding a valid token for itself could otherwise replay it
  at your port. `aud` is the host the request came to; don't pin it, since
  you can't know every host you're served at (Tailscale renames a node whose
  name is taken, after you've started), which is what `svc` is for. Trust none of these
  headers when `OUTPOST_AUTH` is unset — nothing strips them then.
- **Decide whose data is whose.** Being signed in says who someone is, not
  what they may see. More than one person can use you, and keeping their data
  apart is your job: §20 is how.
- **Log the request id.** `X-Outpost-Request-Id` is the id the gateway
  gave this request: it is in the gateway's access log and its own log, and
  goes back to the client in the response's header of the same name. Put it
  in your log lines about the request, as a `request_id` field for instance
  (§7), and an admin can follow one request from the gateway into your app
  by searching every log for it. It is a short string of hex with no meaning
  of its own; a client can't choose it, but it identifies nobody, so don't
  use it as anything but a label.
- **Check the origin of your own forms.** Every app behind one gateway is on
  the same site, `<name>.<domain>`, so the browser sends the user's cookie
  with a request one app's page makes to another, and the gateway adds the
  user's identity to it. The gateway checks `Origin` on its own forms only.
  For anything of yours that changes state, require `Origin` (or `Referer`)
  to be your own host, or use a CSRF token.
- **Hard-code no hostname.** You are served at your node's own tailnet address,
  `https://<tailscale_name>.<tailnet>.ts.net` — or, if Tailscale had to rename
  the node because the name was taken, at the name it was given (`yarr-1`).
  Without Tailscale, or when the operator sets `visibility = "gateway"` in your
  manifest so you get no node of your own, it is `<name>.<domain>` from the
  gateway's configuration.
  `Host` is preserved and `X-Forwarded-Host` and `X-Forwarded-Proto` are set,
  so build absolute URLs from those, or use relative ones.
- **Leave `/.outpost/` alone.** Paths under it, on your host, belong to the
  gateway — the sign-in callback and sign-out — and are never passed to you.
  To offer sign-out, `POST` a same-origin form to `/.outpost/logout`; it ends
  the user's whole Outpost login, not only yours.
- **Leave the gateway's cookie alone.** It is called `__Host-outpost` (or
  `outpost` on a plain-http gateway) and is removed before the request reaches
  you. Don't name a cookie of your own either of those.

None of this covers a raw TCP port (§1): no headers reach you there, and
`OUTPOST_AUTH=gateway` says nothing about who opened the connection. Treat
those ports as authenticated by you alone.

Non-browser clients sign in with a personal access token instead
(`outpost token create`), sent as `Authorization: Bearer opat_...` or in
`Outpost-Token`. A request carrying one reaches you exactly as a signed-in
browser's does, with the same identity headers and identity token, and the
token itself is removed first. A bearer token without the `opat_` prefix is
left alone, so your own API keys still reach you in `Authorization`. With no
credential at all, an unauthenticated `GET` is redirected to the sign-in page
and anything else is refused with `401`.

#### Public paths and webhooks

The operator can let some of your paths skip the login, with `public_paths` in
your manifest or in your app's Internet access setting in the portal: webhooks and feeds that
carry credentials of their own. With `funnel` on as well, those paths, and
only those, are answered from the **public internet** through Tailscale
Funnel, at your own tailnet address. You can suggest paths in your
`outpost.toml` (§14), but whether they are public, and whether the internet
reaches them, is the operator's call. Plan for both.

- **A request on a public path has no identity.** No `X-Outpost-*` header,
  not even the request id, and no Outpost cookie reaches you, and Outpost access tokens are refused before
  you see them. Treat it as anonymous, whoever it claims to be.
- **Assume it may be from anyone on the internet.** It may arrive any number
  of times, from scanners as well as the sender you expect. Outpost makes sure
  only the paths you were given are reachable, with the body intact, but it
  can't tell a real webhook from a forged one.
- **Verify every webhook's signature**, such as GitHub's `X-Hub-Signature-256`
  or Stripe's `Stripe-Signature`, against a secret Outpost hands you as an
  environment variable (see Secrets below), and reject anything that doesn't
  match. Keep the handler idempotent, since senders retry.
- **Stay within the limits.** Bodies over 25 MiB are refused, upgrades such as
  WebSockets are refused, and a request gets about a minute. Answer quickly
  and do slow work afterwards.
- **Expect `X-Forwarded-Proto: https`** and the sender's address in
  `X-Forwarded-For`.

### Secrets

The manifest is a plaintext TOML file on disk. Anything in `env` is readable by
anyone who can read `~/.outpost/services/`. Put a credential in an Outpost
secret instead (`outpost secret set`, or your app's Secrets under its Manage menu in the portal) and it
reaches you as an ordinary environment variable, under whatever name you
document, without being in the manifest. The operator can give a secret to your
app alone, or share one with every app; when both set the same variable, the
one given to your app wins. Your manifest can ask for secrets by name,
`secrets = ["openai-key"]`, so a new install works from its first start once
the operator has set them; document which ones you need. That's the
operator's manifest, not your `outpost.toml` (§14), which can't.

Read it once at startup. When the operator replaces a secret's value, Outpost restarts
you with the new value rather than changing anything under a running process,
so you don't need to watch for it; you do need to start cleanly when that
happens, which section 6 already asks. Like anything else in your environment,
don't log it and don't echo it back in a response.

### AI models

Every service is also started with `OUTPOST_AI_URL` and `OUTPOST_AI_TOKEN`,
which reach the two models the operator chose for the whole installation: an
LLM and a System 1 model. You don't need them. If you want them, §15 is how
to call them and what to expect back. The operator decides which apps may use
each, and can do it in your manifest with `[ai] llm = true` or
`system1 = true`.

### Email

Every service is also started with `OUTPOST_MAIL_URL` and
`OUTPOST_MAIL_TOKEN`, which reach the mail sent to your own addresses on the
operator's Gmail account, such as `you+yourservice@gmail.com`, and, if the
operator allows it, send mail from them, which they can do in your manifest
with `[mail] send = true`. You don't need them either. §16 is how to use them.

### Notifications

With the login gateway on, every service is also started with
`OUTPOST_PUSH_URL` and `OUTPOST_PUSH_TOKEN`, which send a notification to the
phones and computers of the people who use you: Safari on a Mac, Outpost on
an iPhone's Home Screen, Chrome, Firefox. You never see a device or a
subscription; you name users. §17 is how.

---

## 4. Keep all persistent state in one directory

Outpost hands you `OUTPOST_STORAGE_DIR`. It is created with mode `0700` before
your process starts, so it always exists and is writable by the time you run.
It is also your working directory, so a relative path lands inside it.

**Everything you need to survive a restart goes there.** Nothing else is
preserved. This is not merely a convention — it is the unit Outpost backs up and
restores:

- `outpost backup <service>` stops you, tars that directory, and starts you again.
- `outpost restore <service>` stops you, **replaces that directory wholesale**,
  and starts you again.

Two consequences worth designing for:

- **Your storage directory can be swapped underneath you between runs.** You
  must tolerate starting up and finding older contents than you last wrote. Do
  not cache anything about it across a restart — for instance, do not memoise a
  schema version anywhere but inside the directory itself.
- **State written anywhere else is invisible to backup and lost on restore.**
  Not `$HOME`, not `/tmp`, not next to your binary, not a system-wide path.

There is one directory for the service, not one per user. If you keep data for
more than one person, separating it inside that directory is up to you (§20),
and a backup or restore covers everyone's at once.

Symlinks inside your storage directory are preserved by backup, but a restore
refuses any archive whose entries escape the directory. Keep symlinks internal.

---

## 5. Exit non-zero on unrecoverable failure

Your exit code is how Outpost's restart policy makes decisions.

| Exit | Under `on-failure` (default) | Under `always` | Under `never` |
|---|---|---|---|
| Non-zero | Restarted with backoff | Restarted | Marked failed, left alone |
| Zero | **Not restarted** | Restarted | Not restarted |

The trap is exiting `0` on an error. Under the default policy that reads as "I
finished cleanly and meant to stop," and Outpost will leave your service down.
If you cannot continue, exit non-zero — always.

Restart backoff starts at `backoff_seconds` (default 5), doubles on each
consecutive restart, and caps at 300s. It resets once you have run healthily for
60 seconds. A service that crashes on startup every time therefore ends up being
retried every five minutes, not every five seconds.

---

## 6. Handle SIGTERM, and exit promptly

- Outpost sends **SIGTERM** to stop your service.
- You get **10 seconds**. Then it sends **SIGKILL**.
- Signals go to the **whole process group** — Outpost starts you with your own
  group, so any subprocess you spawn is signalled too.

So: trap SIGTERM, stop accepting new work, flush anything that must reach disk,
and exit. If your shutdown genuinely cannot complete in ten seconds, it will be
cut short with SIGKILL, so make the first thing you flush the thing you can
least afford to lose.

Do not ignore SIGTERM. Do not treat it as a reload signal.

You will be stopped and started frequently and at arbitrary moments — on
restart, on backup, on restore, on manifest change, when the daemon shuts down.
Restarts must be routine and non-destructive, never something requiring repair.

---

## 7. Log to stdout and stderr

Outpost captures both streams into `~/.outpost/logs/<service>.log`, rotating at
10 MiB and keeping 3 previous files. Each line is stored as you wrote it, after
the UTC time Outpost received it and the stream it came on:

```
2026-11-18T16:16:38.123456Z out listening on :8080
2026-11-18T16:16:39.004211Z err {"level":"error","msg":"db locked","table":"users"}
```

A line is stored when its newline arrives, or at 64 KiB if it is longer than
that, or when the process exits without finishing it. You don't need to
timestamp your own lines; Outpost's time is the one every view shows.

What you write is shown, filtered and searched in `outpost logs`, the
dashboard's logs view, the portal's Logs page, the portal's JSON API
(`/.outpost/api/logs`) and Outpost's MCP server (`/.outpost/mcp`), all of
which are for admins only.

- **Write to stdout/stderr, not to your own log file.** A file you manage
  yourself is not captured, not rotated, and not visible to any of those.
- **Do not buffer heavily.** A log line that sits in a buffer for a minute is
  useless while diagnosing a crash loop. Line-buffered or unbuffered.
- **One event per line.** A stack trace or a pretty-printed object spans
  lines, and each is then its own entry with no level of its own.
- **Say each line's level, so it can be filtered.** Outpost reads a level, and
  a message, from any of these, and from nothing else:
  - **JSON**, one object per line, with the level under `level`, `lvl`,
    `severity`, `loglevel` or `log.level`, and the message under `msg`,
    `message` or `event`. The object's other keys are kept as fields and shown
    beside the message. This is the recommended form:
    `{"level":"warn","msg":"slow query","ms":812}`
  - **logfmt**, with a `level=` (or `lvl=`, `severity=`) key and the message
    under `msg=`: `level=warn msg="slow query" ms=812`
  - **A level word** at the start of the line, after an optional timestamp,
    in capitals or brackets: `ERROR could not open db`,
    `2026/11/18 12:00:00 [warn] cache cold`. A lower-case word in prose
    ("error handling improved") is not taken as a level.

  The levels are `debug` (also `trace`), `info` (also `notice`), `warn`
  (`warning`) and `error` (also `fatal`, `panic`, `critical`). A line with no
  level Outpost can read is shown without one; a filter for warnings or errors
  leaves it out, so an app that never says its level can't be filtered.
- **Use stderr for trouble.** A line with no level that came on stderr is
  marked as such, which is the only hint there is.
- **No ANSI colour, no progress bars, no cursor control.** The destination is a
  file, not a terminal. Detect that you are not on a TTY, or simply never emit
  escape sequences. Colour codes are stripped before a level is looked for,
  but they still clutter the file.
- **Never log a secret.** Logs are readable by every admin, through the
  portal and the API as well as on the host, and are kept until they rotate
  out. Tokens, passwords and keys don't belong in them.

---

## 8. Do not daemonize

Outpost supervises the process it starts. It tracks that PID, waits on it, and
uses its exit status.

Therefore your service must **run in the foreground until it is told to stop**.
Specifically, do not:

- fork into the background, double-fork, or call `daemon(3)`
- write a pidfile and exit
- exec a supervisor, wrapper, or process manager of your own
- re-exec yourself under a different PID

If your process exits, Outpost concludes the service stopped — and if it exited
zero, that it stopped deliberately.

---

## 9. Optional, and forward-looking

None of this is required to be supervised. It matters for how a service is
*presented* once the remaining Outpost features land.

**MCP endpoint.** If you serve MCP, use the Streamable HTTP transport at a
single path, `/mcp` by convention, and say where in the manifest:

```toml
mcp_path = "/mcp"
```

With the gateway on, an MCP client holding an access token then has two ways
in, both behind the gateway:

- `https://<tailscale_name>.<tailnet>.ts.net<mcp_path>`, your own address, as
  for any other request (your gateway address, with `visibility = "gateway"`).
- `https://<portal>/mcp/<name>`, one address on the portal for every service's
  MCP. The gateway sends it to your `mcp_path`, keeping the query string.

Requests that come in through the portal arrive as if they had come to your own
address: `Host` and `X-Forwarded-Host` are your own host, not the portal's, and
the identity token's `aud` is your host and its `svc` your name, so
verifying it needs nothing extra. They only ever carry an access token's identity. `Set-Cookie` is dropped
from your responses to them, because they are on the portal's origin; keep MCP
session state in `Mcp-Session-Id`, which passes through both ways. A response
can stream (`text/event-stream`), and there is no time limit on how long you
take to answer. Only the one path is routed, so the old SSE transport, which
hands the client a second path, does not work through the portal.

`mcp = true` in your descriptor means you serve MCP at `/mcp`: `outpost add`
writes `mcp_path = "/mcp"` into the manifest for you, which is what the portal
routes by. If you serve it somewhere else, the operator changes `mcp_path`.

**Machine-readable API description.** Serving your OpenAPI document at
`GET /v1/openapi.json` is what Outpost's Hermes `SKILL.md` generator will
consume when it is built (`spec.md` §11). Providing it now costs nothing and
means your service needs no hand-written skill content later.

**REST conventions.** The parent personal-utils framework puts REST under
`/v1/*`, MCP at `/mcp`, and health at `/up`. A service following that shape
satisfies this document automatically and will need no per-service configuration
when Outpost gains the ability to add services from a repository URL.

---

## 10. What Outpost does not give you

Do not build expecting any of this:

| Not provided | What to do instead |
|---|---|
| TLS | Your Tailscale node terminates it, with a certificate for its own name; serve plain HTTP on loopback |
| Identity on raw TCP | The gateway admits only allowed users' devices to a `tcp` forward, but tells you nothing about them; authenticate on those ports yourself |
| A bind address | You bind loopback; Outpost never binds your port |
| Webhook verification | Funnel can put your public paths on the internet, but Outpost can't check a sender's signature; verify it yourself (§3) |
| Authorization | With the login gateway on, Outpost authenticates every request and tells you who it is (§3), and lets in only the users and groups the operator allows to open your app: everyone, unless they've set `allow` in your manifest or the portal. Admins can always open it. What each may see and do once inside is yours to decide (§20). Without the gateway, tailnet membership is the boundary |
| Secrets in a file, or rotated in place | Outpost hands secrets over as environment variables and restarts you to change one; if you need a credential as a file, write it into your storage directory yourself |
| A choice of AI model | Outpost gives you one LLM and one System 1 model, chosen by the operator from Ollama or a hosted provider (§15); for a model of your own choosing, bring its provider and key as a secret |
| Service discovery | No registry; addresses are the operator's business |
| A database, cache, or queue | Bring your own, inside your storage directory |
| Scheduling or cron | Not yet decided (`spec.md` open question 2) |
| Multiple instances, scaling, load balancing | Exactly one process per declared service |
| Config file management | Read env and flags |
| Metrics, tracing, log shipping | Lines are captured, stamped and read for a level; nothing is sent anywhere |

Outpost supervises **native processes only**. There is no container runtime and
none is planned; `runtime` accepts only `"process"`.

---

## 11. Conformance checklist

A service conforms when all of these are true.

**Networking**
- [ ] Listens on exactly the port the operator declares
- [ ] Binds `127.0.0.1`, not `0.0.0.0` or a public interface
- [ ] Speaks plain HTTP, not HTTPS
- [ ] Accepts its port from a flag and from `OUTPOST_PORT`
- [ ] Never selects a port dynamically
- [ ] Any other protocol it speaks is on its own loopback port, declared in `tcp`, never the HTTP port

**Health**
- [ ] Serves `GET /up` (or the configured path) returning 2xx when healthy
- [ ] Healthcheck needs no authentication
- [ ] Responds in well under 2 seconds, every time
- [ ] Cheap enough to run every 3 seconds indefinitely
- [ ] Returns non-2xx until genuinely ready to serve
- [ ] Does not report unhealthy merely because a dependency is down

**Configuration**
- [ ] Reads all configuration from environment variables and flags
- [ ] Starts unattended: no prompts, no TTY, no interactive login
- [ ] Requires no config file at a well-known path

**State**
- [ ] Writes all persistent state under `OUTPOST_STORAGE_DIR`
- [ ] Writes no persistent state anywhere else
- [ ] Starts correctly when that directory has been replaced by a restore
- [ ] Any symlinks it creates stay inside that directory

**Lifecycle**
- [ ] Exits non-zero on unrecoverable failure
- [ ] Never exits zero on an error
- [ ] Handles SIGTERM: stops work, flushes, exits
- [ ] Completes shutdown within 10 seconds
- [ ] Runs in the foreground; never daemonizes or writes a pidfile
- [ ] Restarts cleanly and repeatedly with no manual repair

**Behind the gateway** (when `OUTPOST_AUTH=gateway`)
- [ ] Presents no login of its own
- [ ] Takes the user from `X-Outpost-User`, or from the verified `X-Outpost-Identity`
- [ ] Trusts `X-Outpost-*` headers only when `OUTPOST_AUTH=gateway`
- [ ] Verifies `X-Outpost-Identity` for anything another process on the machine must not be able to do
- [ ] Checks `Origin` on its own state-changing requests
- [ ] Hard-codes no hostname; uses relative URLs, or `Host` and `X-Forwarded-*`
- [ ] Serves nothing under `/.outpost/` and sets no cookie named `outpost` or `__Host-outpost`
- [ ] Treats requests on public paths as anonymous, and verifies each webhook's signature
- [ ] Authenticates every connection on a `tcp` port itself, and doesn't trust its source address

**Multiple users** (§20)
- [ ] Documents whether its data is shared, per-user or both
- [ ] Keys per-user data on the username, never on email, display name or groups
- [ ] Creates a user's record the first time it sees them, with no setup step
- [ ] Checks ownership on the server, on every path to the data: pages, API, MCP, search, exports, feeds, events and background jobs
- [ ] Answers a request for another user's object as if it didn't exist
- [ ] Doesn't treat the first user, or any user, as an administrator unless configured to
- [ ] With no gateway, keeps data under one local owner that can't be mistaken for a username
- [ ] Passes the two-user check in §20

**Updates** (when installed from a release, §14)
- [ ] Every release has its binaries attached by the time it is published
- [ ] Asset names keep the same shape from one release to the next
- [ ] Data migrations finish before the healthcheck passes, and a failed one exits non-zero
- [ ] A new release still accepts the args and env an earlier `outpost.toml` declared

**AI models** (if it uses them, §15)
- [ ] Reads `OUTPOST_AI_URL` and `OUTPOST_AI_TOKEN` from the environment, and treats AI as off when they're unset
- [ ] Sends `llm` or `system1` as the model, never a provider's model name
- [ ] Keeps running, and stays healthy, when a model is unavailable or not given to it (503, 502, 403)
- [ ] Sticks to what every provider takes: the OpenAI chat API if it can, and System 1 questions with instructions, two or more labels, and two to ten levels
- [ ] Allows minutes for a first request, while Ollama loads the model
- [ ] Doesn't log the token, or send it anywhere but `OUTPOST_AI_URL`

**Notifications** (if it sends them, §17)
- [ ] Reads `OUTPOST_PUSH_URL` and `OUTPOST_PUSH_TOKEN`, and treats notifications as off when they're unset
- [ ] Names users by their `X-Outpost-User`, and gives a `path` on its own host
- [ ] Puts nothing in a title or body it wouldn't show on a lock screen
- [ ] Keeps running, and stays healthy, when a send is refused

**Theme** (if it has a web interface and follows the Outpost theme, §18)
- [ ] Links `/.outpost/theme.css` from its own host, before its own stylesheet, and serves nothing there itself
- [ ] Gives every `--op-*` it reads a fallback, so it looks right with no Outpost
- [ ] Fills its primary action with `--op-text`, labelled `--op-bg`, and keeps the accent for marks
- [ ] Draws focus with `--op-focus`, never the accent, as an outline of `--op-focus-width` offset by `--op-focus-offset`
- [ ] Takes borders, shadows and the dialog scrim from `--op-border-width`, `--op-shadow-1`, `--op-shadow-2` and `--op-overlay`, and sets a floating layer on `--op-surface-raised` with a `--op-layer-edge` border, so it stands off in a flat theme
- [ ] Uses the danger tokens only for broken, destructive or alarming, with `--op-danger-plate` and `--op-on-danger` for fills
- [ ] Lets the theme's fonts, colours and corners win, and keeps only colours that encode data as its own
- [ ] Reads the rendition and the mode as §18 says, and looks right in both renditions of every theme
- [ ] Sizes text from the type scale and spaces from `--op-space`, and looks right at both densities
- [ ] Draws icons in outline with `currentColor`, sized and stroked from the `--op-icon-*` tokens, each with a word
- [ ] Times its transitions with `--op-duration-fast`, `--op-duration` and `--op-ease`, never waits on `transitionend`, and stops any other motion under `prefers-reduced-motion: reduce`

**Frame** (if it has a web interface, §18)
- [ ] SHOULD link back to the portal from every page, at the start, from `portal.url` in `/.outpost/frame.json` rather than a hard-coded URL
- [ ] SHOULD show the signed-in user and sign-out at the end, posting to `sign_out.url`

**Native app** (if it has one, §21)
- [ ] The app uses the same API as every other client, and the service takes identity from `X-Outpost-User`, never from the app
- [ ] The app asks for the server's address and an access token, and keeps the token in the Keychain
- [ ] The app follows no redirects, and treats one, or a `401`, as signed out
- [ ] Lives in `apple/`, with the Xcode project generated and not committed
- [ ] Builds from the top with `apple-project`, `apple-test`, `apple-build` and `mac-build`, none of them part of the service's own checks
- [ ] App releases are tagged `apple-v*`, and never published as the repository's latest release

**Logging**
- [ ] Logs to stdout and stderr only
- [ ] Does not buffer log output for long periods
- [ ] Writes one event per line, saying its level (JSON with `level` and `msg` is best)
- [ ] Puts trouble on stderr
- [ ] Emits no ANSI escape sequences
- [ ] Never logs a token, password or key

---

## 12. Reference implementation

A conforming service, complete, in Go. Everything Outpost requires is here and
nothing else is.

```go
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
)

func main() {
	// One JSON object per line, unbuffered and uncoloured, which Outpost
	// stamps with the time and reads the level and message from. The time
	// is Outpost's to add, so the handler leaves its own out.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})))

	// Accept the port from a flag, falling back to OUTPOST_PORT.
	port := flag.Int("port", envInt("OUTPOST_PORT", 0), "TCP port to listen on")
	flag.Parse()
	if *port == 0 {
		fatal("no port: pass --port or set OUTPOST_PORT")
	}

	// Storage is created 0700 before we start, so it always exists.
	storage := os.Getenv("OUTPOST_STORAGE_DIR")
	if storage == "" {
		fatal("OUTPOST_STORAGE_DIR is not set")
	}

	var ready atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("GET /up", func(w http.ResponseWriter, r *http.Request) {
		// Cheap and honest: no I/O, no locks. Not ready means not ready.
		if !ready.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/hello", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "hello")
	})

	// Loopback only: Tailscale, through the gateway, is the only way in.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fatal("listen", "err", err) // non-zero exit: Outpost will restart us
	}
	srv := &http.Server{Handler: mux}

	go func() {
		if err := initialise(storage); err != nil {
			fatal("initialise", "err", err)
		}
		ready.Store(true) // ends the startup grace window
		slog.Info("ready", "addr", ln.Addr().String(), "storage", storage)
	}()

	// SIGTERM is a stop request. We have 10 seconds before SIGKILL.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal("serve", "err", err)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	// Leave headroom inside Outpost's 10s grace.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("shutdown", "err", err)
	}
	slog.Info("stopped")
}

// fatal logs at error level and exits non-zero, which Outpost restarts.
func fatal(msg string, args ...any) {
	slog.Error(msg, args...)
	os.Exit(1)
}

// initialise does the slow startup work: migrations, indexes, warmup.
func initialise(storage string) error {
	// All persistent state lives under storage, and nowhere else.
	return os.MkdirAll(filepath.Join(storage, "db"), 0o700)
}

func envInt(key string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return fallback
}
```

Its manifest:

```toml
# ~/.outpost/services/hello.toml
binary  = "/opt/outpost/bin/hello"
args    = ["--port", "8090"]
port    = 8090                       # must match the port in args
storage = "~/.outpost/data/hello"
tailscale_name = "hello"
```

---

## 13. Verifying conformance

Check these by hand before handing a service to Outpost. Each maps to a rule
above and each has caught a real problem.

```sh
# 1. Binds loopback only — expect 127.0.0.1, never 0.0.0.0 or *
./myservice --port 8099 &
lsof -nP -iTCP:8099 -sTCP:LISTEN

# 2. Healthcheck answers, in plain HTTP, quickly, with no auth
curl -sS -o /dev/null -w '%{http_code} in %{time_total}s\n' http://127.0.0.1:8099/up

# 3. Reports not-ready before it is ready — run immediately after starting
#    Expect a non-2xx first, then 200

# 4. Handles SIGTERM and exits within 10 seconds
time kill -TERM %1        # expect a clean exit well inside 10s

# 5. Exits non-zero on failure — expect a non-zero code
./myservice --port 1 ; echo "exit=$?"

# 6. Writes nothing outside its storage directory
OUTPOST_STORAGE_DIR=/tmp/probe ./myservice --port 8099 &
# exercise it, stop it, then confirm state landed only in /tmp/probe

# 7. Survives its storage being replaced
rm -rf /tmp/probe && mkdir -p /tmp/probe   # restore, in effect
OUTPOST_STORAGE_DIR=/tmp/probe ./myservice --port 8099   # must start clean

# 8. Does not daemonize — the PID you start must be the one that stays
./myservice --port 8099 & echo "started $!" ; sleep 2 ; ps -p $!
```

If you keep anything per user, run the two-user check in §20 as well.

Then let Outpost exercise it for real:

```sh
outpost apply
outpost serve &
outpost list                 # expect: running
outpost restart myservice    # expect: a new instance id, still running
outpost backup myservice
outpost restore myservice    # expect: still running afterwards
outpost logs myservice       # expect: your stdout and stderr
```

`internal/runtime/testdata/fakeservice` in this repository is a minimal
conforming service that can be told to crash, stall its startup, or go unhealthy
on demand. It is useful both as a worked example and as something to test
Outpost's own behaviour against.

## 14. Publishing releases `outpost add` can install

Everything above is about running correctly once Outpost starts you. This
section is about the step before that: making

```sh
outpost add https://github.com/you/yourservice
```

enough to install and configure your service, instead of the operator building
it first and hand-writing a manifest.

None of this is required. A service that satisfies §1–§8 works perfectly well
when added with `--binary`. This only removes a manual step.

### Publish a release with per-platform binaries

`outpost add` reads your repository's **latest non-prerelease GitHub release**
and installs one asset from it. It never builds from source: running a
repository's build scripts is a much larger trust decision than downloading a
binary its author published, and Outpost does not make it on the operator's
behalf.

Name the asset so it contains the platform:

```
yourservice-linux-amd64
yourservice-linux-arm64
yourservice-darwin-arm64
```

Go's `GOOS`/`GOARCH` spellings are preferred, but the common alternatives are
understood too — `macos`, `osx`, `apple` and `mac` for darwin, `x86_64`,
`x86-64` and `x64` for amd64, `aarch64` for arm64, `i386`, `i686` and `x86`
for 386, `armv7`/`armv6`/`armhf` for arm, `win` for windows. They match as
whole words between `-`, `_` and `.`, so `hmac-proxy` does not read as a mac
build.

**Archives are unpacked.** A `.tar.gz` or `.zip` is fine — Outpost takes the
binary out of it, choosing the file named after the service (or after the
program the asset is named for, so `--name` does not hide it), or the only
executable if there is exactly one. A bare binary is preferred when you publish
both. When Outpost has to guess, it only takes a binary-shaped name or one of
those two archives. A binary-shaped name has no extension: a final dot segment
that is a platform word (`svc.linux.amd64`) or a version (`svc-1.0.0rc1`)
counts as part of the name. `.bin` is also accepted, as is `.exe` on Windows
and `.AppImage` on Linux. `.tar.xz`, `.gz`, `.7z`, `.deb`, `.apk`, checksums
and signatures are never taken for the binary. An asset named by `asset` in
the descriptor is taken as named unless it is one of those.

If your release ships variants for the same platform — a `_gui` build beside
the plain one — Outpost takes the plainest name, and says which it passed over.
That only applies when one name is a prefix of the other, so two genuinely
different programs sharing a platform are still an error rather than a guess.

### Publish checksums

If your release includes a `SHA256SUMS` file (or `checksums.txt`, or a
`<asset>.sha256`), Outpost verifies the download against it and **refuses to
install on a mismatch**. If your release publishes none, Outpost installs
anyway and warns that it could not verify.

The format is `sha256sum` output — `<hex>  <filename>`, one per line. Generating
it is one line in a release workflow:

```sh
sha256sum yourservice-* > SHA256SUMS
```

### Describe yourself in `outpost.toml`

Put an `outpost.toml` in your repository root — or attach it to the release,
which is preferred, because it is then the copy that shipped with that binary:

```toml
# outpost.toml
name        = "yourservice"                    # default: the repository name
args        = ["serve", "--port", "${PORT}"]   # ${PORT} is substituted
env         = { LOG_LEVEL = "info" }           # ${PORT} works here too
healthcheck = "/up"                            # default: /up
mcp         = true                             # you serve /mcp
restart_policy = "on-failure"                  # on-failure | always | never
start_grace_seconds = 15                       # if you are slow to bind
asset       = "yourservice-${GOOS}-${GOARCH}"  # only if your names are unusual

[bus]                                          # if you use the event bus (§19)
publishes  = ["workout.moved"]
subscribes = ["outpost.span.block.moved"]
```

`outpost add` names any key it doesn't read, and leaves it out of the manifest,
so check its output after adding a field that's new to you.

**`${PORT}` is the important one.** Outpost assigns the port — that is how it
keeps services from colliding (§1) — so a service that takes its port as a flag
has no other way to be told what it got.

If you read the port from `OUTPOST_PORT` instead (§1), you need no `args` at
all: `outpost add` writes `OUTPOST_PORT` into every manifest it generates. Note
that this is a property of the generated manifest, not of the runtime — what
Outpost itself injects is listed in §3, and `OUTPOST_PORT` isn't among it, so
a hand-written manifest gets `OUTPOST_PORT` only if it says so.

Setting a fixed `port` is possible and usually wrong: it removes Outpost's
ability to avoid a collision with another service on the same machine.

A `[bus]` here is copied into the manifest when the service is added, and the
operator is shown what it grants. A later release that changes it isn't applied
for them: `outpost update` shows the new table and the operator pastes it in.
Your release notes should say when it changes.

Every field is optional, and an operator's explicit flag always wins over what
you declare here — `--healthcheck /ready` overrides your `healthcheck`. What
you put here are defaults, not requirements.

### Updates

`outpost add` records your repository and the release it installed, and
`outpost update <service>` later installs a newer release the same way: it
picks your asset by the same rules, verifies it against the same checksums,
replaces the binary, restarts you, and puts the old binary back if you do not
pass your healthcheck. Four things follow for you:

- **Attach the binaries before the release is published.** Update takes the
  latest release, and one with nothing attached yet is refused until it has
  something. Create it as a draft and publish once the uploads are done, or
  upload in the same workflow step that creates it.
- **Keep asset names the same shape.** Update chooses your asset by the same
  rules as `add`, so a renaming those rules cannot place breaks every
  operator's next update.
- **Migrate data before you report healthy, and exit non-zero if it fails.**
  The operator's storage is backed up just before the update, and a release
  that never passes its healthcheck is rolled back. But only the binary goes
  back, so a migration that succeeds and then leaves you unhealthy hands the
  previous release data it may not read. Fail before you change anything if
  you can.
- **Stay compatible with your old `outpost.toml`.** An update replaces only the
  binary; the manifest keeps the args and env your descriptor declared when the
  service was first added. Changing them in a later release reaches new
  installs, not existing ones, so keep accepting the old ones (or say in your
  release notes what operators should edit).

### What this does not do

Adding a service that already exists refuses unless given `--force`; to move
an installed service to a newer release, use `outpost update`. Private
repositories work if the operator has the `gh` CLI authenticated, or
`GITHUB_TOKEN` set; Outpost stores no credentials of its own.

## 15. Using the operator's AI models

Outpost can give your service a model to call without you choosing one,
running one, or holding a key. The operator picks two for the whole
installation, each from [Ollama](https://ollama.com) on their machine or from
a hosted provider (OpenAI, Anthropic, OpenRouter, TypeSafe):

- **The LLM** generates text: chat, summaries, extraction, tool calls, as far
  as the model chosen supports them. Gemma 4, Claude Haiku or a GPT model, for
  instance.
- **The System 1 model** writes no text. You give it an input and typed
  questions, and in one fast pass it answers each with probabilities: which
  label fits, yes or no, where on a scale. Laya, Jev or OpenAI's
  `gpt-6-luna`, for instance. Use it for routing, triage, moderation and
  scoring, where an LLM would be slow and its answer would need parsing.

Which provider is behind each is the operator's business, and can change
while you run. You call Outpost the same way whichever it is, and never hold
a provider's key: Outpost adds it to each request.

The operator may also give each kind to only some apps, since hosted models
cost money. If yours isn't one of them, its requests for that kind get a 403
(see What can go wrong).

Everything here is optional. A service that never reads these variables is
unaffected.

### What you're given

Every service is started with two variables (§3):

```
OUTPOST_AI_URL=http://127.0.0.1:47901
OUTPOST_AI_TOKEN=oai_…
```

- **`OUTPOST_AI_URL`** is a loopback endpoint the Outpost daemon serves. The
  port is the operator's choice, so read it from the variable rather than
  assuming `47901`. It's plain HTTP and only this machine can reach it.
- **`OUTPOST_AI_TOKEN`** is yours alone. Every request needs it, as
  `Authorization: Bearer <token>` or as `x-api-key: <token>`, whichever your
  SDK sends. It stays the same across restarts of you and of the daemon, and
  changes only when the operator replaces it, which restarts you with the new
  one. Read it from the environment at startup, every time. Treat it as a
  credential: don't log it, and don't send it anywhere but `OUTPOST_AI_URL`.

**When the variables are unset,** you aren't running under an Outpost that
has AI models: an older one, or none, such as on a developer's machine. Treat
AI as off. If you want to develop against a model without Outpost, take the
base URL and key from your own flags as well, with Outpost's variables as the
default.

### The endpoints

Pick whichever API your code already speaks. Each sits under its own prefix,
so an SDK's base URL can point there unchanged:

| API | Method and path | Reaches | Model to send |
|---|---|---|---|
| OpenAI Chat Completions | `POST /openai/v1/chat/completions` | the LLM | `llm` |
| Anthropic Messages | `POST /anthropic/v1/messages` | the LLM | `llm` |
| System 1 | `POST /systemone/v1/systemone` | the System 1 model | `system1` |
| Model list | `GET /openai/v1/models` | what `llm` and `system1` are now, for you | — |

For SDKs:

| SDK | Base URL | API key |
|---|---|---|
| OpenAI, any language | `$OUTPOST_AI_URL/openai/v1` | `$OUTPOST_AI_TOKEN` |
| Anthropic, any language | `$OUTPOST_AI_URL/anthropic` | `$OUTPOST_AI_TOKEN` |

Nothing else is served. Ollama's and the providers' other APIs, embeddings,
images and audio aren't reachable through Outpost, and their paths return
404.

The model list has an entry for each kind you may use: its `id` is `llm` or
`system1`, `outpost_model` is the model behind it now, and
`outpost_provider` is who serves it (`ollama`, `openai`, `anthropic`,
`openrouter` or `typesafe`). A kind you aren't given isn't listed.

**Either chat API reaches the LLM, with one exception.** Ollama, Anthropic and
OpenRouter take both. OpenAI doesn't take the Anthropic Messages API, so
while the LLM is an OpenAI model, `/anthropic/v1/messages` answers 400 with a
message saying to use `/openai/v1/chat/completions`. If you can, speak the
OpenAI Chat Completions API, which every LLM provider takes; if you speak
Anthropic's, handle that 400 by telling the operator.

**The path decides the model, not you.** Outpost replaces the `model` in
your request body with the model the operator has chosen for that kind, as it
is at that moment. Send `llm` or `system1` so your code reads correctly. The
operator can change the model at any time, without restarting you, so:

- don't hard-code a provider's model name, which would be replaced anyway;
- don't cache which model is behind `llm`. The reply's `model` field says
  which one answered that request, which is worth logging.

Everything else in your body passes through to the provider untouched:
messages, `system`, `temperature`, `max_tokens`, `tools`, `stream` and so on.
What a field means, and which are accepted, is the provider's, so keep to
what the API you speak documents. Outpost forwards `Content-Type`, `Accept`,
`Anthropic-Version` and `Anthropic-Beta`, and no other request header; it
adds the provider's own key, and your token is never forwarded. Replies come
back with the provider's status, body, `Content-Type`, `Cache-Control` and
`Retry-After`.

### Calling the LLM

With the OpenAI SDK, in Python:

```python
import os
from openai import OpenAI

ai = OpenAI(base_url=os.environ["OUTPOST_AI_URL"] + "/openai/v1",
            api_key=os.environ["OUTPOST_AI_TOKEN"])
reply = ai.chat.completions.create(
    model="llm",
    messages=[{"role": "user", "content": "Summarise this recipe in one line: …"}],
)
print(reply.choices[0].message.content)
```

With the Anthropic SDK:

```python
import os
from anthropic import Anthropic

ai = Anthropic(base_url=os.environ["OUTPOST_AI_URL"] + "/anthropic",
               api_key=os.environ["OUTPOST_AI_TOKEN"])
reply = ai.messages.create(
    model="llm", max_tokens=512,
    messages=[{"role": "user", "content": "Summarise this recipe in one line: …"}],
)
print(reply.content[0].text)
```

Or with no SDK:

```sh
curl -s "$OUTPOST_AI_URL/openai/v1/chat/completions" \
  -H "Authorization: Bearer $OUTPOST_AI_TOKEN" \
  -d '{"model": "llm", "messages": [{"role": "user", "content": "Say hi"}]}'
```

**Streaming** works as each API defines it (`"stream": true`): server-sent
events, passed on as the provider sends them.

**What the LLM can do depends on the model the operator chose.** Tool calls,
images and "thinking" are features of some models and not others, and
`/openai/v1/models` doesn't say which. If you rely on one, handle the
provider's refusal by falling back to a plain prompt. It comes back as the
provider's own error: a 400 from most hosted providers, currently a 500 from
Ollama, with a message saying what isn't supported, such as `image input is
not supported`. Document what you need, so the operator can choose a model
that has it.

### Calling the System 1 model

`POST $OUTPOST_AI_URL/systemone/v1/systemone` takes a `state` and
`questions`, each keyed by an ID you choose. How many questions a request may
hold depends on the model: Laya takes 64, Jev 128 and OpenAI's 400.

```json
{
  "model": "system1",
  "state": "My order arrived broken and nobody answers my emails.",
  "questions": {
    "upset": {
      "type": "noul",
      "instructions": "Is the customer upset?"
    },
    "topic": {
      "type": "choice",
      "instructions": "What is the message about?",
      "criteria": {
        "shipping": "delivery, damage or a missing parcel",
        "billing": "charges, refunds or invoices",
        "other": "anything else"
      }
    },
    "urgency": {
      "type": "score",
      "instructions": "How urgently does this need a reply?",
      "criteria": ["can wait", "this week", "today", "right now"]
    }
  }
}
```

- **`state`** is what's being judged: a string, or a JSON object when you
  have fields. Laya reads text, up to about 8,000 tokens.
- **`noul`** is a yes or no question. It takes only `instructions`.
- **`choice`** picks one label. `criteria` maps each label to a description of
  when it applies.
- **`score`** places the state on an ordered scale. `criteria` lists the
  levels, lowest first.
- **`box`** locates something in an image, for models that take images: Jev
  does, Laya doesn't, and other providers refuse it.

Write questions every provider can take, and the operator can switch freely:
give a `choice` at least two labels and a `score` two to ten levels, and give
every question `instructions`. OpenAI's decision model needs all three, and
Outpost refuses with a 400 what it can't put to it. Images are where
providers differ most: TypeSafe takes them as `assets`, OpenAI as data URLs in
`images`, and Laya not at all, so treat them as optional.

The answers come back under the same IDs:

```json
{
  "model": "laya:latest",
  "answers": {
    "upset":   {"type": "noul", "noul": 0.87},
    "topic":   {"type": "choice", "choice": "shipping", "confidence": 0.76,
                "probabilities": {"shipping": 0.94, "billing": 0.03, "other": 0.03}},
    "urgency": {"type": "score", "score": 2.89, "confidence": 0.76,
                "legend": {"0": "can wait", "1": "this week", "2": "today", "3": "right now"},
                "probabilities": {"0": 0.01, "1": 0.02, "2": 0.05, "3": 0.92}}
  },
  "usage": {"input_tokens": 137, "output_tokens": 0}
}
```

- **`noul`** is the probability of yes, from 0 to 1.
- **`choice`** is the most likely label, with every label's probability.
- **`score`** is a number on the scale, not a label: the levels are numbered
  from 0 in the order you gave them, `legend` maps each number back to its
  level, and `probabilities` are keyed by that number. 2.89 here sits between
  "today" (2) and "right now" (3), and nearer the second. Round it, or compare
  it with a threshold, as suits you.
- **`confidence`**, where given, is how sure the model is of the whole
  answer, from 0 to 1.
- **`refusal`** is a `type` some hosted models answer with instead, when they
  won't answer that question. It has nothing else in it; treat it as "don't
  know".

The shape is the same whichever provider answered. For OpenAI's decision
model, which has its own API, Outpost translates both ways.

Decide your own thresholds, and treat answers near the middle as "don't know"
rather than forcing a yes or no. Ask every question you have about one input
in a single request: they're answered in the same pass, so a second question
costs almost nothing.

### What can go wrong

Errors that Outpost itself returns have this shape, which both SDKs read a
message from:

```json
{"type": "error", "error": {"type": "api_error", "message": "no LLM is configured in Outpost; …"}}
```

| Status | Means | What to do |
|---|---|---|
| 401 | missing or wrong token | Check you send `OUTPOST_AI_TOKEN`; it isn't a request to retry |
| 403 | the operator hasn't given your service this kind | Do without it; the message says so, for your log |
| 404 | a path Outpost doesn't serve | Use one from the table above |
| 405 | wrong method | `POST`, or `GET` for the model list |
| 400 | the body isn't a JSON object; the LLM is OpenAI's and you called `/anthropic`; or a System 1 question OpenAI's decision model can't take | Fix the request, or call `/openai/v1/chat/completions` |
| 413 | the body is over 32 MiB | Send less, such as smaller images |
| 503 | no model of that kind is chosen; its provider doesn't have it; or Outpost has no key for the provider | AI is unavailable for now; carry on without it, and try again later |
| 502 | the provider can't be reached | The same as 503 |
| 429 | the provider's rate limit, passed through with its `Retry-After` | Wait that long, then retry |
| anything else | the provider's own answer, passed through | As that API documents |

**Treat AI as an enhancement, not a dependency.** The operator may not have
chosen a model yet, may switch to one that's still downloading, may not give
it to you, or may stop Ollama, and a hosted provider can be down or out of
credit. Keep running, keep passing your healthcheck (§2), and do without:
show the recipe unsummarised, leave a message untriaged, queue the work for
later. Exiting, or reporting unhealthy, because AI is unavailable restarts
you (§5), which fixes nothing.

**Allow time.** With Ollama, the first request after a model is chosen, or
after Ollama has unloaded it, waits while Ollama loads it, which can take a
minute or more for a large model. Outpost waits up to 10 minutes for a
provider to start answering. Ollama also serves only a few requests to a
model at once and queues the rest, so a long generation for another app can
delay yours, and hosted providers have rate limits. Use generous timeouts,
and do AI work in the background, not in the request a user is waiting on,
wherever you can.

**Hosted models cost the operator money.** Outpost doesn't rate-limit you or
cache answers, so be economical: don't ask the same thing twice, don't send
more context than the answer needs, and prefer the System 1 model, which is
far cheaper, wherever a typed answer will do. Each request is one line in the
daemon's log: your service, the kind, the provider and model, the status, the
time taken and the token counts. Prompts and replies are never logged. The
operator sees your request counts under your app's Manage menu in the portal,
and decides there, or on the AI models page, which apps may use each kind.

---

## 16. Using email

Outpost can give your service email without you running a mail server or
holding a password. The operator connects one Gmail account, and each service
gets mail at its own **plus addresses** on it:

- **its name,** such as `you+tasking@gmail.com` for a service named
  `tasking`, when the name is lower-case letters, digits, `-`, `_` and `.`;
- **aliases** the operator makes for it under its Manage menu: four random
  characters with at least one digit, such as `you+k7q2@gmail.com`, each with
  a note saying what it's for. One per newsletter or per sender lets the
  operator remove one that's leaked without touching the rest.

Outpost checks the inbox every minute. A message sent to one of your
addresses is kept for you, and in Gmail it's labelled `Outpost/<service>`
and archived. Mail to any other address is never opened or moved.

Everything here is optional. A service that never reads these variables is
unaffected, and its mail simply waits, up to the newest 500 messages.

### What you're given

```
OUTPOST_MAIL_URL=http://127.0.0.1:47902
OUTPOST_MAIL_TOKEN=omail_…
```

As with the AI endpoint (§15): the URL is loopback, plain HTTP and the
operator's choice of port, so read it from the variable. The token is yours
alone, sent as `Authorization: Bearer <token>`, stays the same across
restarts, and changes only when the operator replaces it, which restarts you
with the new one. Don't log it. **When the variables are unset,** there's no
mail; carry on without it.

### The endpoints

All take and return JSON.

| Method and path | Does |
|---|---|
| `GET /v1/me` | Your addresses, whether there's an account (`ready`) and whether you may send (`send`) |
| `GET /v1/messages?after=<id>&limit=<n>` | Your messages with an id above `after`, oldest first; `limit` is at most 100 (default 50). `next` is the last id returned: pass it as `after` next time |
| `GET /v1/messages/<id>` | One message |
| `DELETE /v1/messages/<id>` | Forget one, once you've dealt with it |
| `POST /v1/send` | Send a message, if the operator has allowed you to |

`/v1/me` answers like this:

```json
{"ready": true, "send": false, "addresses": [
  {"route": "tasking", "alias": false, "address": "you+tasking@gmail.com",
   "feed": "http://127.0.0.1:47902/feeds/tasking.atom?key=…"},
  {"route": "k7q2", "alias": true, "note": "Sentry alerts", "address": "you+k7q2@gmail.com",
   "feed": "http://127.0.0.1:47902/feeds/k7q2.atom?key=…"}]}
```

A message:

```json
{"id": 42, "route": "k7q2", "to": "you+k7q2@gmail.com",
 "from": {"name": "Sentry", "address": "noreply@sentry.io"}, "reply_to": "",
 "subject": "New issue in api", "message_id": "abc@sentry.io",
 "date": "2026-11-08T09:00:00Z", "received": "2026-11-08T09:00:41Z",
 "text": "…", "html": "<p>…</p>", "attachments": 1}
```

`route` says which of your addresses it came to. `text` and `html` are the
message's first plain-text and HTML parts, each up to 2 MiB; either may be
empty. Attachments aren't kept, only counted. Each message is kept once,
so polling with the last id you saw shows you each one once. Polling every
minute or so matches how often Outpost checks.

### Sending

Off until the operator allows it under your Manage menu.

```json
POST /v1/send
{"to": ["Ann <ann@example.com>"], "cc": [], "bcc": [],
 "subject": "Your list", "text": "…", "html": "<p>…</p>",
 "from_name": "Tasking", "route": "tasking"}
```

- `text`, `html` or both; with both, they're sent as alternatives.
- `route` is which of your addresses it's from; unset is your name's.
  The message is `From` and `Reply-To` that address, so replies come back to
  you.
- `in_reply_to`, the id of one of your messages, threads the reply and,
  with no `to`, sends it to whoever sent that one, with `Re:` added to its
  subject if you give none.
- At most 20 recipients in all, and 100 messages a day for each service,
  well inside Gmail's own limit for the whole account.

It answers `{"message_id": "…"}` once Gmail has taken it.

### Feeds

Every address has an Atom feed of its newest 50 messages, at the `feed` URL
in `/v1/me`. The link carries its own key, so a feed reader that can't send
a token can subscribe to it: this is how newsletters reach a reader such as
Yarr with no change to it. The feed's title is the alias's note, or else who
sent the newest message, and each entry links to the message as it was sent,
served with scripts off.

### What can go wrong

Errors are `{"error": "…"}`.

| Status | Means | What to do |
|---|---|---|
| 401 | missing or wrong token | Check you send `OUTPOST_MAIL_TOKEN` |
| 403 | you may not send | Do without; the operator can allow it |
| 404 | no such message, or a path not served | Use one from the table above |
| 400 | a bad recipient, no subject, no body, a route that isn't yours | Fix the request |
| 429 | you've sent 100 messages in the last 24 hours | Wait |
| 503 | no Gmail account is set up | Carry on without mail |
| 502 | Gmail didn't take the message | Try again later |

**Treat mail as an enhancement,** as with AI: keep running and keep passing
your healthcheck when it's unavailable.

---

## 17. Using push notifications

Outpost can put a notification on the lock screen of the people who use
your service, with no Apple developer account, no Firebase project and no
service worker of your own. Each person turns notifications on once per
device, on their Outpost account page, and then chooses which apps may send
them. On an iPhone or iPad that means adding Outpost to the Home Screen
first; a Mac's Safari, Chrome and Firefox need nothing more.

You name **users**, never devices. Outpost sends to each of their devices
that is still signed in, and skips anyone who can't open you, has muted you,
or hasn't turned notifications on. None of that is an error, and you aren't
told which applied: whether someone has notifications on is theirs.

Tapping a notification opens the `path` you gave, on your own host, behind
the login like any other visit.

Everything here is optional, and needs the login gateway.

### What you're given

```
OUTPOST_PUSH_URL=http://127.0.0.1:47903
OUTPOST_PUSH_TOKEN=opush_…
```

As with AI and mail (§15, §16): the URL is loopback and plain HTTP, the
token is yours alone, sent as `Authorization: Bearer <token>`, and stays the
same across restarts. Don't log it. **When the variables are unset,** there
are no notifications: the gateway is off, or the operator hasn't given push
services a contact. Carry on without them.

### Sending

```json
POST /v1/send
{"to": ["alice"], "title": "Due today", "body": "Water the plants",
 "path": "/tasks/42", "tag": "task-42"}
```

| Field | |
|---|---|
| `to` | Usernames, as `X-Outpost-User` gives them, up to 500. Leave it out to send to everyone who can open you |
| `title` | Required, up to 120 characters |
| `body` | Up to 1000 characters; a lock screen shows the first line or two |
| `path` | Where tapping it goes: a path on your host, starting with one `/`. Unset is `/` |
| `tag` | A notification with the same tag replaces the last one on the device rather than stacking beside it |
| `badge` | The number on the Home Screen or Dock icon; `0` clears it |
| `silent` | `true` asks the device not to make a sound |
| `urgency` | `very-low`, `low`, `normal` (the default) or `high`: how hard a phone on low battery tries |
| `ttl` | Seconds a push service holds it for a device that's off; default a day, at most four weeks |
| `topic` | Up to 32 letters, digits, `-` and `_`: a newer one with the same topic replaces one still waiting for a device that's off |

It answers `202` with `{"devices": 2}`: how many devices it was queued for.
Delivery follows within seconds; a device that's off gets it when it's back,
within `ttl`. `0` is a normal answer.

**Write for a lock screen.** Anyone holding the phone reads the title and
body without unlocking it. For anything private, say that something happened
("New message from Ann") and let the tap open the detail behind the login.

### What can go wrong

Errors are `{"error": "…"}`.

| Status | Means | What to do |
|---|---|---|
| 401 | missing or wrong token | Check you send `OUTPOST_PUSH_TOKEN` |
| 400 | no title, too long, a `path` that isn't on your host, an unknown field | Fix the request |
| 429 | more than 300 sends in the last hour | Wait, or send fewer: one per event a person would act on |
| 503 | the gateway isn't running yet | Carry on without |

**Treat notifications as an enhancement:** keep running and keep passing your
healthcheck when a send fails.

---

## 18. Using the Outpost theme

The operator picks one theme for their Outpost, and the portal wears it. Your
service can wear it too, so every app on the same Outpost looks like it
belongs. It's a fixed set of CSS custom properties: use them for your
colours, fonts and corners and you follow whatever the operator chooses, in
light and dark, with nothing to configure.

Outpost never changes your pages. Following the theme is your choice, and a
service that ignores it works exactly as before.

### What you're given

On your own host, behind the gateway, under the gateway's reserved
`/.outpost/` prefix:

| Path | |
|---|---|
| `/.outpost/theme.css` | the tokens as `--op-*` properties on `:root`, with `color-scheme` set |
| `/.outpost/theme.json` | the same tokens, both renditions, for anything that doesn't read CSS |

Both are public (no sign-in, so your own sign-in or error pages can use
them), same-origin with your pages (so a `style-src 'self'` CSP allows the
stylesheet), and revalidated on each load by `ETag`, so a theme the operator
changes reaches you without a cache to clear. A request with an identity
also carries `X-Outpost-Theme: <name>; mode=<mode>`, for a server that wants
to choose something before it renders. Parameters may be added after
`mode`, so read the ones you know and ignore the rest.

**When it's absent:** with the gateway off, or a service run outside
Outpost, the paths don't exist. Declare your own values as the fallback, so
your pages look right either way.

### Linking it

Link the theme before your own stylesheet, and write your styles against
the tokens with your own values as fallbacks:

```html
<link rel="stylesheet" href="/.outpost/theme.css">
<link rel="stylesheet" href="/static/app.css">
```

```css
body {
  background: var(--op-bg, #fff);
  color: var(--op-text, #222);
  font-family: var(--op-font-sans, system-ui, sans-serif);
}
a { color: var(--op-accent, #2a64cf); }
button.primary {
  background: var(--op-text, #222);
  color: var(--op-bg, #fff);
  border-radius: var(--op-radius, 6px);
}
:focus-visible { outline: 2px solid var(--op-focus, #b5760a); }
```

A service that only knows one appearance can map the tokens onto the
variables it already has, in one place: `--my-bg: var(--op-bg, #fff);`.

### Roles, not colours

The tokens are roles, and the portal keeps to them; an app that does the same
looks like part of the family under any theme, and one that borrows a token
for something else breaks under the theme it wasn't tried in.

- **The primary action is ink.** Fill it with `--op-text` and label it
  `--op-bg`. The accent marks things (links, the selected row, a hairline)
  and is too loud as a large fill.
- **Focus is its own colour.** Every theme keeps `--op-focus` a different
  hue from `--op-accent`, so draw focus with `--op-focus`, never the
  accent, or focus can't be told from selection.
- **Red means broken or destructive.** `--op-danger-ink` is text on
  `--op-bg`; a filled destructive button or alarm is `--op-danger-plate`
  with `--op-on-danger`. Don't map a brand colour or a routine state (late,
  over a limit) onto the danger tokens.
- **The theme wins.** Under a theme, your own palette, typefaces and corners
  give way to it: nothing of your own look has to survive, and a brand colour
  or display face is no reason to depart from the tokens. Use
  `--op-font-sans` for all text, figures and reading included, and
  `--op-font-mono` for code; some themes make both monospace, so lay out for
  that.
- **Data colours are the exception.** Colours that encode data (categories,
  zones, statuses, syntax, a diff) have no tokens, so they stay yours. Derive
  them from the tokens where one fits (`--op-ok`, `--op-warn`,
  `--op-text-dim`), check the rest against both renditions, and keep them apart
  from the theme's accent.
- **Sizes come from the theme too.** Set body text in `--op-text-base`
  with `--op-leading`, and step up and down the scale (`--op-text-sm` to
  `--op-text-2xl`) rather than picking sizes of your own; weight headings
  with `--op-weight-strong`. Space in multiples of `--op-space`
  (`calc(var(--op-space) * 3)`), and make buttons and inputs
  `--op-control-height` tall, so a row of them lines up. Your layout stays
  yours: the theme sets the sizes, not where things go. Every size is in
  `rem`, so a viewer's larger default font still enlarges your pages; don't
  undo that with a fixed `font-size` on `html`.
- **Which rendition you got.** In the dark rendition the stylesheet's
  computed `color-scheme` is `dark`; in the light one it's `light`, or
  `light dark` when the mode is `auto`. That tells you the rendition, not
  the mode: a `dark` reading under `auto` flips to light when the device
  does. To know whether the mode is fixed, read `mode` from `theme.json` or
  `X-Outpost-Theme`, and under `auto` follow `prefers-color-scheme`.

### The tokens

| Token | For |
|---|---|
| `--op-bg` | the page's ground |
| `--op-surface` | a panel or card on the ground |
| `--op-surface-raised` | a control or chip lifted off a surface |
| `--op-rule` | hairline dividers and quiet outlines |
| `--op-text` | primary ink; also the fill of a primary button whose label is `--op-bg` |
| `--op-text-press` | that button pressed or hovered |
| `--op-text-dim` | secondary text |
| `--op-field-edge` | an input's border at rest |
| `--op-layer-edge` | a floating layer's border: a menu, popover or dialog |
| `--op-accent` | the theme's colour: links, selected things, what's working |
| `--op-on-accent` | text on an accent fill |
| `--op-focus` | the focus ring, the caret, the selection |
| `--op-focus-core` | a lighter focus, for a highlight's centre |
| `--op-danger` | something broken or down |
| `--op-danger-plate` | the fill behind a label that says so |
| `--op-on-danger` | text on `--op-danger-plate` |
| `--op-danger-ink` | red text on `--op-bg`: errors, destructive buttons |
| `--op-ok` | a good outcome |
| `--op-warn` | a warning |
| `--op-font-sans` | what people read |
| `--op-font-mono` | what machines read back: ids, code, addresses |
| `--op-radius` | corners of buttons, inputs and cards |
| `--op-radius-pill` | corners of pill controls (may be square in some themes) |
| `--op-text-base` | body text; the type scale steps from it |
| `--op-text-sm` | captions and metadata, one step down (never under 12px unless the operator sets it) |
| `--op-text-lg` | a lead, or a list item's title, one step up |
| `--op-text-xl` | a section heading |
| `--op-text-2xl` | a page heading |
| `--op-text-ratio` | the scale's step, a plain number, for an app that needs another |
| `--op-leading` | body line height, a plain number |
| `--op-weight-strong` | the weight of headings and emphasis |
| `--op-space` | the spacing unit; multiply it |
| `--op-control-height` | the height of buttons and inputs |
| `--op-density` | `comfortable` or `compact`, the density these sizes come from |
| `--op-border-width` | the weight of borders and rules; may be `0px` |
| `--op-shadow-1` | a `box-shadow` for a raised control, or `none` |
| `--op-shadow-2` | a `box-shadow` for a floating layer (a menu, popover or dialog), or `none` |
| `--op-overlay` | the scrim behind a dialog, a colour with alpha |
| `--op-focus-width` | the focus ring's width, at least 2px |
| `--op-focus-offset` | the gap between the focus ring and what it rings |
| `--op-duration-fast` | how long a hover or press takes |
| `--op-duration` | how long something entering or leaving takes: a menu, a toast, a panel |
| `--op-ease` | the curve for both |
| `--op-icon-size` | an icon's size, in `em` of the text beside it |
| `--op-icon-stroke` | an icon's line width, a plain number on a 24-unit grid |
| `--op-icon-join` | an icon's corners: `round` or `miter` |
| `--op-icon-cap` | an icon's line ends: `round` or `square` |

A theme has a density. **Comfortable** is full-size text (16px at the
browser's default) and 44px controls, the touch target. **Compact** is
14px text and 32px controls, for a desk. Each preset has its own, and the
operator may choose one for every preset. Sizes are the same in both
renditions unless the operator overrides one in only one of them.

Some themes are flat: their shadows are `none`. So a floating layer always
takes `--op-surface-raised` and a `--op-border-width` border in
`--op-layer-edge`, and adds `--op-shadow-2`; then it stands off in every theme, and you never
need to test for `none`. Keep a field's or a control's own edge at least
1px (`max(var(--op-border-width), 1px)`), since a theme may set the hairline
to `0px`. Draw focus as an outline of `--op-focus-width` in `--op-focus`,
offset by `--op-focus-offset`.

Motion is for a change of state: something appearing, moving, or
answering a press. Don't animate for decoration, and never loop. Time every
transition with `--op-duration-fast` or `--op-duration` and `--op-ease`.
They're `0ms` for a viewer who asked their device for reduced motion, and
may be `0ms` in a theme, so a transition that takes no time fires no
`transitionend`: never wait on one to finish an action. An animation the
durations can't reach (a `@keyframes` spinner, a scroll) stops under
`prefers-reduced-motion: reduce` on your own.

Draw icons as inline SVG, or from a sprite on your own host, in outline:
`fill: none; stroke: currentColor`, sized `var(--op-icon-size)` square,
with `stroke-linejoin: var(--op-icon-join)` and `stroke-linecap:
var(--op-icon-cap)`. `--op-icon-stroke` is in units of a 24-unit grid; on
a 24-unit `viewBox` use it as it is, and on another grid scale it, for
16 units `calc(var(--op-icon-stroke) * 16 / 24)`. An icon takes the colour
of the text beside it, or its role's (`--op-danger-ink` on a destructive
button), never the accent by default, and is never the only label: give
it a word, visible or for a screen reader. Never draw an icon as an emoji
or a Unicode glyph, which takes neither the stroke nor the colour.

Every theme meets WCAG AA for `--op-text`, `--op-text-dim` and
`--op-danger-ink` on `--op-bg`, for the `on-` pairs on their fills, and for
`--op-bg` on `--op-text`; `--op-accent`, `--op-focus` and `--op-field-edge`
reach 3:1 on `--op-bg`; `--op-layer-edge` is at least 1.6:1 on `--op-bg`
and on `--op-surface-raised`. Nothing else is promised on the surfaces, so check any
pair you set there. `--op-radius`, `--op-radius-pill`, the `--op-text-*` sizes, `--op-space`,
`--op-control-height`, `--op-border-width` and the `--op-focus-*` lengths are always lengths
with a unit, `0px` included, so they work in `calc()`.
Tokens may be added; one is never renamed or removed without a new
contract revision. Fonts are names only: nothing is fetched, so a font
the viewer doesn't have falls back down its list.

`theme.json` looks like this:

```json
{"name": "paper", "mode": "auto", "density": "comfortable",
 "tokens": ["bg", "surface", "…"],
 "light": {"bg": "#ffffff", "…": "…"},
 "dark":  {"bg": "#1c1e22", "…": "…"}}
```

`mode` is `auto` (follow the viewer's device), `light` or `dark`. A native
or terminal client following its own platform's appearance takes the
rendition that matches when the mode is `auto`, and the named one otherwise.
A terminal client can't use the sizes, but can read `density` to choose
between a roomy layout and a tight one.

### Linking back to the portal

The theme makes apps look alike; the frame makes them work alike. Your
layout stays yours, but the edges of a page are where someone looks for the
way out, so put the same things there that every other app does:

- **At the start:** your app's name, and a link home to the portal. The
  name can be the link, or the link can be a small "← apps" ahead of it;
  either way, one tap takes the user back to the catalog.
- **At the end:** who is signed in, and sign-out. Show the display name, or
  the username when there's none.
- **On a phone:** keep the name and the way home in view at the start of a
  single bar; fold your own navigation and the user's name and sign-out into
  one menu at the end. Make each tap target `--op-control-height` tall.

Don't hard-code any of it. On your own host, behind the gateway, the gateway
serves `/.outpost/frame.json`:

```json
{"portal": {"name": "Outpost", "url": "https://outpost.example.ts.net/"},
 "app": {"name": "tasking", "title": "Tasking"},
 "user": {"username": "alice", "name": "Alice Liddell"},
 "sign_out": {"url": "/.outpost/logout", "method": "POST"}}
```

| Field | |
|---|---|
| `portal.name` | the operator's name for their Outpost, for the link's label |
| `portal.url` | the catalog's absolute URL, for the link home |
| `app.name` | your service's name |
| `app.title` | your manifest's `title`, or the name; what the catalog calls you |
| `user.username` | as `X-Outpost-User` |
| `user.name` | as `X-Outpost-Name`; may be empty |
| `sign_out.url` | where to post a sign-out; same-origin, on your host |
| `sign_out.method` | always `POST`: sign-out is a form, never a link |

It's same-origin, read-only (`GET` or `HEAD`), and `Cache-Control:
no-store`, since it describes whoever is asking. Fetch it from your pages
with the browser's cookies, or read the same identity from the headers on
your server and only the `portal` and `app` fields from here. Who it names
comes from the gateway's own session, after the inbound `X-Outpost-*` strip,
and only when the same request would have reached you with that identity;
a client can't choose it.

With no session, on a public path or your own sign-in-free error page,
it's still served, with `user` and `sign_out` `null`: link home, and show
no user. An access token is refused there, as everywhere under
`/.outpost/`: a client with a token is not a page that draws a header.
Fields may be added; read the ones you know.

**When it's absent:** with the gateway off, or outside Outpost, there's no
portal to go back to. Leave the link out, rather than guessing at one.

An app with no web pages (a TUI, an MCP server) has no frame, and this
doesn't apply. A proxied app that wasn't written for Outpost can ignore it:
nothing changes for it, and the gateway never adds a bar to its pages.

---

## 19. Using the event bus

Outpost embeds a NATS server with JetStream so apps can publish and react to
durable app-to-app events without running an extra broker. Events use the
CloudEvents 1.0 JSON structured envelope, retain for 7 days, and move to a
dead-letter stream (`outpost.dlq.<app>`) after 5 failed deliveries (the
operator's `[bus] max_deliver`), or at once when you refuse one with a reason
(see §5).

### 1. Declare in the manifest

Declare the events your app publishes (relative to `outpost.<app>.`) and the
full subjects it subscribes to in `services/<app>.toml`. If you also put the
same `[bus]` in your release's `outpost.toml` (§14), `outpost add` writes it
into the manifest for the operator:

```toml
[bus]
publishes = [
  "workout.moved",
  "workout.created",
]
subscribes = [
  "outpost.span.proposal.accepted",
  "outpost.span.block.moved",
]
```

Outpost validates these declarations on `outpost apply`, provisions one durable
pull consumer per subscription on stream `OUTPOST`, and mints a NATS
credentials file granting exactly those rights. Undeclared publishes,
undeclared subscriptions and dynamic consumers are rejected by the broker: an
app publishes only the events it lists, plus `notification.created` (see §4),
which every app may send without declaring it. Changing either list mints new
credentials, and the app is restarted to pick them up.

### 2. Get connection details

Outpost injects three environment variables into every managed app when the
bus is running:

```text
OUTPOST_BUS_URL=nats://127.0.0.1:47904
OUTPOST_BUS_CREDS=/path/to/creds/<app>.creds
OUTPOST_APP=<app>
```

Keep the credentials path private and do not log its contents. When
`OUTPOST_BUS_URL` is unset, carry on without the event bus.

### 3. Event envelope and subjects

Subjects follow `outpost.<app>.<object>.<action>` (for example
`outpost.domestique.workout.moved`), with at most two more words after the
action; the bus keeps nothing shorter or longer, so such a publish fails.
`outpost.dlq.*` is reserved for dead letters. An event is at most 1 MiB
unless the operator raises it (see below).
Payloads use CloudEvents 1.0 in JSON structured mode:

| Field | Use |
| --- | --- |
| `specversion` | `"1.0"` |
| `id` | Unique event ID; consumers deduplicate on it |
| `source` | Publishing app, for example `outpost/domestique` |
| `type` | `outpost.<app>.<object>.<action>.<version>`, for example `outpost.domestique.workout.moved.v1` |
| `time` | RFC 3339 timestamp |
| `subject` | Object ID the event concerns |
| `datacontenttype` | `application/json` |
| `data` | Event payload |
| `outpostuser` | Extension: Outpost user who owns the event; consumers filter on it |

Schema versions live in the `type` suffix (`.v1`, `.v2`). Breaking changes
require a new version; publishers emit both versions during migration.

### 4. Publish

```go
nc, err := nats.Connect(
    os.Getenv("OUTPOST_BUS_URL"),
    nats.UserCredentials(os.Getenv("OUTPOST_BUS_CREDS")),
)
js, err := jetstream.New(nc)

ev := map[string]any{
    "specversion":     "1.0",
    "id":              uuid.NewString(),
    "source":          "outpost/" + os.Getenv("OUTPOST_APP"),
    "type":            "outpost.domestique.workout.moved.v1",
    "time":            time.Now().UTC().Format(time.RFC3339),
    "subject":         workoutID,
    "datacontenttype": "application/json",
    "outpostuser":     userID,
    "data":            payload,
}
body, _ := json.Marshal(ev)
_, err = js.Publish(ctx, "outpost.domestique.workout.moved", body, jetstream.WithMsgID(ev["id"].(string)))
```

Keep each event small. One event, envelope included, may be at most 1 MiB
unless the operator changes `[bus] max_event_kb`, and a larger publish fails
with an error rather than being stored. Put a reference to bulky data in the
event, not the data itself.

To send a push notification through the shared notification service (§17) over
the bus, publish a CloudEvent under `outpost.<app>.notification.created` with
`outpostuser` set to the recipient username (or `data.to` for multiple users)
and `data` matching §17's notification JSON (`title`, `body`, `path`, `tag`,
`urgency`, etc.).

### 5. Subscribe

For each subject in `[bus].subscribes`, Outpost provisions a durable pull
consumer named `<app>-<subject-without-outpost-prefix>` (with `.` replaced by
`-`, `*` by `any`, and `>` by `all`). For example, `span` subscribing to
`outpost.domestique.workout.moved` binds to consumer
`span-domestique-workout-moved`:

```go
cons, err := js.Consumer(ctx, "OUTPOST", "span-domestique-workout-moved")
cc, err := cons.Consume(func(m jetstream.Msg) {
    var e struct {
        ID          string          `json:"id"`
        Type        string          `json:"type"`
        OutpostUser string          `json:"outpostuser"`
        Data        json.RawMessage `json:"data"`
    }
    if err := json.Unmarshal(m.Data(), &e); err != nil {
        _ = m.Nak()
        return
    }
    if seen(e.ID) {
        _ = m.Ack()
        return
    }
    if err := handle(e); err != nil {
        _ = m.Nak()
        return
    }
    markSeen(e.ID)
    _ = m.Ack()
})
```

`Nak` asks for the event again later; after the last try it becomes a dead
letter. When an event can never succeed, refuse it outright with
`m.TermWithReason("why")`: it goes to the dead letters at once, and the
reason is shown there to the operator deciding whether to replay it. A bare
`m.Term()` drops the event without a trace, so keep it for events you mean
to discard. Write the reason for an admin: short, saying what was wrong
("unknown workout 7"), with no secrets or anyone's private data, since it's
kept with the dead letter for as long as the bus keeps events.

You have 30 seconds to `Ack` a delivered event; after that it's delivered
again, and the retry counts as a try. For longer work, call
`m.InProgress()` now and then to reset the clock.

An admin can replay a dead letter (from the Event bus page, the CLI, the
TUI, the API or MCP). The event goes back on its original subject exactly as
it was sent, with the same CloudEvents `id`, to **every** app subscribed to
that subject, not only yours, with an `Outpost-Replayed-From-DLQ` header
naming the dead letter. Deduplicating on `id` (rule 1 below) is what keeps
the apps that already handled it from handling it twice.

### 6. Rules for every client

1. **Deduplicate on CloudEvents `id`, per publishing app:** delivery is at-least-once; record processed IDs in your app's own database, keyed by the app the subject names (`outpost.<app>.…`) as well as the `id`. An `id` is whatever its publisher wrote, so an app that has seen another's could otherwise publish it first and have the real event skipped.
2. **Filter on `outpostuser`:** users are not isolated at the subject level; never act on another user's objects.
3. **Ack only after the side effect commits:** crash or error before committing must result in redelivery.
4. **Ignore unknown versions:** never crash on a `.v2` or unrecognized `type`.
5. **Publish only what you declare:** Outpost's NATS credentials let an app publish exactly the subjects in its `[bus] publishes`, under `outpost.<app>.`, and `outpost.<app>.notification.created`; anything else is refused. A subscriber can read from an app's manifest every event it can emit. To get the bus at all, an app's name must be letters, digits, `-` or `_` (and not `dlq`), since it becomes a subject token.
6. **Trust the subject, not the envelope, for who published:** Outpost enforces the subject, which names the publishing app and an event it declared. `source`, `type` and `outpostuser` are what the publisher wrote, and an admin's test events (`outpost bus publish`, the Event bus page) can be published on any app's subject. Act on `outpostuser` only as far as you trust the app the subject names to say who it was for.
7. **Re-read the credentials file on reconnect:** Outpost mints new credentials when the daemon restarts and when your `[bus]` table changes; the old ones stop working. `nats.UserCredentials(path)` already reads the file each time it connects.

### 7. Testing

Go apps can use `github.com/sroberts/outpost/pkg/bustest` to run publish and
subscribe tests against an in-process JetStream bus with real credentials and
DLQ routing, without a running Outpost daemon:

```go
b := bustest.Start(t,
    bustest.App{Name: "domestique", Publishes: []string{"workout.moved"}},
    bustest.App{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
)
_, domJS := b.Connect(t, "domestique")
_, spanJS := b.Connect(t, "span")
```

---

## 20. Handling multiple users

An Outpost can have several users, and unless the operator says otherwise
every one of them can open your app. The gateway settles who is calling (§3)
and whether they may open you at all. It knows nothing about your data, so
what each person sees once inside is up to you. An app that ignores this
section still runs, and shows everyone the same thing.

There is one of you, not one per user: one process, one port, one storage
directory, serving everybody.

### Decide whose data it is

Choose one, and say which in your README, so an operator knows before
inviting a second person:

| Model | Means | Suits |
|---|---|---|
| **Shared** | everyone who can open you sees and changes the same data | a household recipe box, a shared shopping list |
| **Per-user** | each person has their own, and nobody sees anyone else's | a training log, a journal, a reading list |
| **Both** | some of each; say which is which | shared recipes with each person's own favourites |

Shared is a fine answer when it's a decision. It isn't one to arrive at by
not asking. Even in a shared app, preferences, read marks and drafts are
usually each person's own, and it helps to record who added or changed a
thing.

Where people can share particular things, make private the default and
sharing something a person does.

### Key on the username

`X-Outpost-User`, which is `sub` in the identity token, is the one identifier
for a person. It is 1 to 32 characters of `a-z`, `0-9`, `.`, `_` and `-`,
starting with a letter or digit, so it's safe as a database key, and Outpost
has no way to change it once the user exists.

- **Never key on the email, the display name or a group.** All of them
  change, the email and name can be empty, and two people can have the same
  name. Update your copy of them when they differ from what a request says.
- **Create a user's record when you first see them.** There's no list of
  users to fetch and no notice when one is added. Whoever arrives with a
  username you don't know has been let in by the gateway: set up what they
  need and carry on. Make it safe to happen twice at once, since a browser's
  first page sends several requests together.
- **Give nobody special treatment for being first.** The first person to
  open you may not be the operator.

**When a user is removed, you aren't told.** They stop arriving, and their
data stays until you delete it. Outpost also lets a removed username be given
out again, and nothing in the headers or the token tells the new person from
the old one: they would open your app to the previous owner's data. So give
the operator a way to delete, and ideally export, everything you hold for one
username, and document it as a step to take when removing someone. Don't
delete by yourself because someone has been away for a while.

### Check ownership everywhere

- **On the server, in the query.** Put the owner in the `WHERE` clause, or in
  one data-access layer that every caller goes through, rather than
  filtering a page after loading everything. Hiding a button isn't a check.
- **Take the owner from the identity, never from the request.** A username in
  a URL, a form or a JSON body, or an argument to an MCP tool, is something
  the caller typed.
- **Answer `404` for someone else's object,** just as for one that doesn't
  exist, so guessing ids tells nobody what's there.
- **Cover every way in:** the API and MCP as well as the pages, and search,
  counts, exports, attachments and autocomplete, which are where leaks hide.
  An access token arrives as its user (§3), so an agent sees what that person
  would and no more.
- **Tie sessions and connections to a user.** Record the username an
  `Mcp-Session-Id` was made for and refuse it from anyone else. A WebSocket
  or event stream belongs to whoever opened it: send it only their data.
- **Put the user in cache keys.** A cached page, query or AI answer made from
  one person's data must not be served to another. Send per-user responses
  with `Cache-Control: private` or `no-store`, and remember that people share
  browsers: clear what your page keeps in local storage or a service worker
  when `user.username` in `/.outpost/frame.json` (§18) changes.
- **Keep private data out of the logs.** Every admin can read them (§7).

If keeping people's data apart matters, verify `X-Outpost-Identity` rather
than trusting the plain header: without that, another process on the machine
can connect to your port as anyone (§3).

### Work with no request behind it

Identity comes with a request, so anything that runs later has to carry it.

- **Background jobs:** store the owner's username with the job when you queue
  it, not the identity token, which lasts 60 seconds. An import or a sync
  with an outside service belongs to the user who connected it, and so do the
  credentials it uses. A secret from Outpost (§3) is the app's, so everyone
  shares it.
- **Public paths:** the request is anonymous whoever sent it (§3). If a feed
  or webhook is one person's, give it an unguessable key of its own, find the
  owner by the key, and let them replace it.
- **Mail (§16):** addresses are the app's, and nothing says which user a
  message is for. Don't work it out from the sender's address, which is easily
  forged. If mail is per-user, let an alias be assigned to a user in your
  settings.
- **Notifications (§17):** always give `to`. Leaving it out sends to everyone
  who can open you, which is right only for something everyone may see.
- **Events (§19):** set `outpostuser` to the owner on everything that has one,
  and when you receive one, act only on that user's data.
- **Raw TCP (§1):** no user is named, so map your own keys or passwords to
  usernames.

### Who may do more

Outpost doesn't tell you who its admins are: there is no such header or claim,
and an Outpost admin can open every app without being on its list. What it
gives you is `X-Outpost-Groups`, the same as `groups` in the token.

If some people may do more than others, such as changing settings or deleting
a user's data, take the names from configuration, an environment variable
listing usernames or a group, and compare. Don't assume a group called
`admin` means anything: groups are the operator's to name. With nothing
configured, refuse those actions and say what to set, rather than allowing
them to everyone. Read groups on each request, since they change, and never
use one as the owner of data.

### With no gateway

When `OUTPOST_AUTH` is unset there are no users. Trust no identity header (§3)
and treat everything as belonging to one local owner. Store it under a key no
username can be, such as `_local`: usernames can't start with an underscore.

An operator can turn the gateway on later, and that data then needs an owner.
Don't give it to whoever signs in first. Let the operator name the username it
goes to, in a setting or a command, and until they do, leave it where it is
and log that it's waiting.

### Check it with two users

The mistakes here can't be seen with one user, so automate this. Run your app
with `OUTPOST_AUTH=gateway` and send the headers yourself, or a token signed
by a test key if you verify it:

1. As `alice`, create one of everything you keep per user.
2. As `bob`, never seen before, open the app. It works, and is empty.
3. As `bob`, list, search, export, and call every MCP tool. Nothing of
   Alice's appears, counts included.
4. As `bob`, read, change and delete Alice's objects by id, on every path.
   Each answers as an id that doesn't exist does.
5. As `alice`, confirm nothing changed.
6. Run the background jobs, and confirm each result went to its owner.
7. Delete Alice's data as the operator would, and return as `alice`. It's
   empty, and Bob's is untouched.

---

## 21. Shipping a native app

A service can have a native client: an iPhone, iPad or Mac app that does what
its web pages do. Outpost doesn't build, install, sign or update it, and
never runs it. To Outpost it is a non-browser client of your service, like a
script with a token. So this section has two halves. The first is what the
gateway does with such a client, and is derived from the running code like
the rest of this document. The second is convention: how the services that
have one lay it out and build it, so that the next one looks the same.
Outpost enforces none of the second half.

Everything here is optional.

### What the gateway does with a native client

- **It comes in the way a browser does.** The app calls your tailnet HTTPS
  address and the gateway passes the request to your loopback port. Nothing
  reaches you directly, and there is no second door to build.
- **It signs in with an access token.** Each user makes one on their
  Outpost account page, under Access tokens, or the operator does with
  `outpost token create <user> --name <device> --app <you>`. The app sends
  it as `Authorization: Bearer opat_…`, or in `Outpost-Token` if your API
  wants `Authorization` for itself. The gateway removes the token and
  hands you the same `X-Outpost-*` headers and identity token a signed-in
  browser gets (§3). You never see the token and have nothing to verify.
- **A token that doesn't work gets `401`, never a redirect.** The answer is
  `401` with `WWW-Authenticate: Bearer`, whether the token is mistyped,
  expired, revoked or not allowed your app. A request presenting a token is
  never treated as anonymous, so a wrong one can't fall through to a public
  path. Wrong guesses from one address are slowed down, so don't retry one.
- **No credential at all gets the sign-in page.** A `GET` is redirected to
  the portal's sign-in, which is HTML; anything else is refused with `401`.
- **Tokens end when the login does.** Changing a password, signing out
  everywhere or removing the user revokes that user's tokens. A token can
  also carry an expiry (`--expires 90d`), and can be rotated: the new one
  replaces it, and the old one goes on working for a day so a device can
  be moved across.
- **Streaming responses are passed on as you write them.** The gateway
  doesn't buffer, so server-sent events and long polls work through it.
- **The theme is there to read.** `/.outpost/theme.json` on your host is
  public and carries both renditions (§18).
- **Outpost's notifications don't reach it.** §17 is Web Push, to browsers.
  A native app's lock-screen notifications go through Apple, and that is
  yours to run (below).
- **A release for the app can break `outpost update`.** Update takes your
  repository's latest published release that isn't a prerelease, whatever
  its tag (§14). See Releases below.

### One API, and the server decides

- **Serve the app from the API your other clients use.** A versioned prefix
  such as `/v1`, with an OpenAPI document if you can. When the app needs
  something, add it to the API first, in the same pull request, and never
  to an endpoint only the app knows.
- **Build no second login.** No app passwords, no device pairing secrets,
  no API keys of your own for the app. The access token is the credential,
  and `X-Outpost-User` is who is calling. Take nothing about identity from
  the request body. The app is one more way in for each user, so everything
  in §20 applies to what it is shown.
- **Expect the two to be different versions.** An app on a phone is updated
  on its own schedule, and the operator updates you on theirs. Ignore
  fields you don't know, in both directions. Keep an endpoint's meaning
  once an app has shipped against it, and when the app uses something
  newer, have it fall back when an older server answers `404`.

### Signing in

- **Ask for the server's address. Never build one in.** The host is the
  operator's tailnet name, and Tailscale renames a node whose name is taken
  (§3). Take it as typed, require `https`, and let it be changed later.
- **Keep the token in the Keychain.** Not in preferences, a file, or an App
  Group container. Say in your README where to make it, and suggest one
  token per device, limited to your app, so a lost phone is one revocation.
- **Don't follow redirects.** A redirect means the request carried no
  credential and is on its way to a sign-in page; followed, it hands your
  JSON decoder a page of HTML. Treat it as signed out.
- **On `401`, stop and ask for a new token.** Keep what the user has typed
  and anything waiting to be sent. Don't retry with the same token.
- **Tell "can't reach" from "refused".** A phone that has left the tailnet
  can't connect at all, and that is the common case, not an error to
  alarm anyone with. Only a `401` means the token is at fault.
- **Let a debug build talk to `http://127.0.0.1`.** That is your service run
  outside Outpost, with no gateway and no token. Release builds take
  `https` only.

### Away from the tailnet

The app will be opened with no route to you more often than a web page is.

- **Show the last copy, and say how old it is.** Cache what you read.
- **Save a write on the device before the screen moves on,** then send it
  when you can. Give each queued write an id the server can recognise, so
  sending it twice does nothing the second time.
- **Use a stream for liveness, and don't depend on it.** Reconnect with
  backoff, and read again whenever the app comes to the front.
- **Widgets and extensions read a snapshot the app wrote,** in the App
  Group. They hold no token and make no requests. Keep a database out of
  the App Group: iOS kills an app that holds a lock on a shared file while
  suspended.

### Notifications

Web Push from §17 keeps working for browsers and needs nothing from the app.
For the app itself there are two ways, and they can coexist:

- **Local notifications** the app schedules for itself. No server, no Apple
  key, and they fire with no network.
- **Apple's push service,** sent by your service. Take the APNs key, key id,
  team id and topic as Outpost secrets (§3), and treat push as off when
  they're unset. The app registers its device token through your API,
  saying whether it is a development or production build, and you store it
  against `X-Outpost-User`. Delete a device Apple says is gone (`410`).
  Apple can read what you send, so put nothing in a title or body you
  wouldn't show on a lock screen, as with §17.

### Where it lives

The app lives in the service's repository, in **`apple/`** at the top, so a
change to the API and the app that uses it is one pull request. `apple/`
and not `ios/`: most of these apps run on the Mac too.

| Path | What |
|---|---|
| `apple/project.yml` | the [XcodeGen](https://github.com/yonaskolb/XcodeGen) spec; the `.xcodeproj` is generated and never committed |
| `apple/.gitignore` | the generated project, `.build/`, `.swiftpm/`, `DerivedData/`, `xcuserdata/`, and the signing file below |
| `apple/README.md` | what the app is, its layout, and how to build and sign it |
| a Swift package, `<Name>Kit` | models, the API client, the offline store and sync. No UIKit or SwiftUI, so `swift test` runs on a Mac with no simulator |
| the app, widget and test targets | thin: views, and the glue to the system |
| a `Local.xcconfig`, ignored, with a committed `.example` | the developer's signing team, which stays out of the repository |

Most of the logic belongs in the package. It is the part that can be tested
in seconds, on any Mac and in CI, and the part a widget or a second app
target can share.

### Building it

The repository's `Makefile` builds the app from the top, with the same
target names in every service, so nobody has to learn one app's commands:

| Target | Does |
|---|---|
| `apple-project` | generates the Xcode project from `apple/project.yml` |
| `apple-test` | `swift test` on each package |
| `apple-build` | builds the iPhone and iPad app for the simulator, ad-hoc signed |
| `mac-build` | builds the Mac app |
| `apple-open` | generates the project and opens it in Xcode |

- **Keep them out of `check`.** They need a Mac, Xcode and XcodeGen, and
  the service's own checks must still run on Linux.
- **Sign ad hoc where you can** (`CODE_SIGN_IDENTITY=-`), so a build needs
  no team and the simulator's Keychain still works. Where the entitlements
  need a real certificate, as the Mac sandbox and App Groups do, build
  unsigned (`CODE_SIGNING_ALLOWED=NO`): it proves the code compiles.
- **Give the app its own CI job, on a Mac runner,** running the first four
  targets. Start it only when `apple/`, the `Makefile` or the workflow
  change: Mac runners cost several times a Linux one, and the service's
  checks never need one. Install XcodeGen from a pinned release with a
  checksum.
- **Build with the oldest Xcode you say you support.** CI's Xcode is often
  older than yours, and Swift's type checker gives up on long expressions
  that a newer one accepts. If your README says Xcode 26, CI should prove
  it.

### Releases

- **Tag the app `apple-vX.Y.Z`.** Plain `v*` tags are the service's, and
  are the only ones your release workflow should match.
- **Don't publish a GitHub release for an app tag.** `outpost update`
  takes the latest published release, finds no binary for the operator's
  machine on it, and refuses, for every operator, until your next service
  release. If you want release notes for the app, mark the release as a
  prerelease, which `outpost update` passes over. The app itself ships
  through TestFlight or the App Store, not through GitHub.
- **Let a pull request that only touches `apple/` skip the service's
  release checks,** and one that doesn't touch it skip the Mac job.
- **Ship the server side first.** When an app version needs a new
  endpoint, release the service, give operators time to update, and then
  release the app. The reverse leaves people with an app their server
  can't answer.
