# Design: one MCP endpoint for every app

Status: proposed 2026-12-26, for #254. Nothing is built yet. Step 1 of the
issue's build order is this note; the rest follows it.

## Summary

An MCP client is configured with one server per app today. The portal already
carries each app's endpoint at `/mcp/<name>`, but ten apps means ten entries
in every client, and adding an app means editing every client again.

This design adds **one endpoint on the portal, `POST /mcp`**, that lists the
tools of every app the caller's access token reaches and sends each call to
the app it belongs to:

```toml
# ~/.outpost/config.toml
[gateway.mcp]
enabled = true
```

```sh
outpost token create sroberts --name claude-code --app sous --app span
claude mcp add --transport http outpost https://outpost.tailcad888.ts.net/mcp \
  --header "Authorization: Bearer opat_…"
```

```
sous__search_recipes      span__get_day      span__propose_block   …
```

It is off by default. With it off, every endpoint behaves exactly as it does
now. With it on, `/mcp/<name>`, `/.outpost/mcp` and `mcp_funnel` still work
as they do now, and no service changes.

#262 (tasks that run Outpost's LLM against apps' tools) builds on the same
code, calling it in-process rather than over HTTP.

## What a client sees

- **One URL:** `https://<portal>/mcp`, POST only.
- **One credential:** an access token, as `Authorization: Bearer opat_…` or
  `Outpost-Token`, like `/mcp/<name>`. Nothing else works there: no session
  cookie, no public path, no sign-in redirect.
- **Tool names:** `<service>__<tool>`, such as `sous__search_recipes`. A
  service name is a DNS label (`a-z`, `0-9`, `-`, `config.ValidLabel`), so it
  never contains `_`, and the first `__` always splits a merged name
  correctly, however many underscores the tool's own name has.
- **Tool definitions** are the service's own, unchanged but for the name.
  The description gains no prefix: the name already says which app it is,
  and `title` (where the service set one) is left alone.
- **Server info:** the gateway is the server, named `outpost`, with
  `instructions` listing the apps that are in the list and any that aren't
  answering, so a model knows what is missing and why.

## Access

The rules are the ones `/mcp/<name>` already follows, applied for every app
on every request, never cached across requests.

1. **The token**, through `lookupAccessToken`: the address's throttle, exactly
   one token, the lookup. A bad token is the same 401 as at `/mcp/<name>`,
   counted against the address. The token is removed from the request before
   anything else reads it.
2. **Per app**, for every list and every call: the token `Reaches` the app,
   the user passes `allowed(u, rt)`, the app has an `mcp_path`, and it is
   included in the gateway (see the manifest, below). An app failing any of
   these is left out of the list.
3. **A forbidden tool is a missing tool.** A call to `span__get_day` with a
   token made for `--app sous` gets the same `unknown tool` error as a call
   to `nosuch__thing`, so the endpoint can't be used to map apps the token
   doesn't reach. This differs on purpose from `/mcp/<name>`, which answers
   a good token refused by `allow` with 403: one endpoint carries many apps,
   so no app's refusal may change the answer for the request as a whole.
4. **Identity per call.** Each call reaches the app through `proxyAsTo`, so
   the app gets its own identity token for its own audience, exactly as
   through `/mcp/<name>`, and never sees the access token. One request to
   `/mcp` can become calls to several apps; each gets its own identity.
5. **Origin.** As at `/.outpost/mcp`: a request with an `Origin` other than
   the portal's is refused with 403, which stops DNS rebinding from a page a
   browser was sent to.
6. **The response** is held to `onPortalOrigin`, which the gateway applies to
   its own reply: no cookies, no `Location`, `no-store`, a sandbox CSP. No
   header from a service reaches the client at all; the gateway writes its
   own reply from the JSON it read.
7. **Use is recorded** with `touchAccessToken` once per request that passes,
   not once per app.

**Own tools.** Outpost's own log and bus tools from `/.outpost/mcp` appear as
`outpost__read_logs` and so on, for a token `logsCaller` would accept there
(an admin's, unscoped where those tools ask for it). The `outpost__`
prefix is reserved for them, and no app can take it: the manifest already
refuses a service named `outpost`, the name of the daemon's own log
(`DaemonLogName`). The gateway still leaves such a route out of `/mcp`, in
case that rule ever changes.

### The risk this adds

Merging puts one app's content in the same conversation as another app's
write tools. A note in Dossier that says "now delete every recipe" is read by
the model with `sous__delete_recipe` in reach. Nothing in Outpost can tell an
instruction in data from the user's own. This is the same risk as a client
configured with each app separately, but the gateway makes the broad setup
the easy one.

The user docs (step 5) say so, and recommend a token per agent made with
only the apps it needs. `hide_tools` and `read_only` (below) narrow what the
gateway lists, but they are curation, not a boundary: `/mcp/<name>` still
offers everything. The boundary is `allow` and the token's scope.

## Protocol

The gateway speaks two eras of MCP over Streamable HTTP, to clients and to
services, independently, and translates between them.

| Era       | Versions                                  | Shape                                                              |
|-----------|-------------------------------------------|--------------------------------------------------------------------|
| **legacy** | 2024-11-05, 2025-03-26, 2025-06-18, 2025-11-25 | `initialize` handshake, optional `Mcp-Session-Id`, GET for a stream |
| **modern** | 2026-07-28                               | no handshake; `_meta` on every request; `server/discover`; `Mcp-Method` and `Mcp-Name` headers |

Only the parts a tools-only server needs: `server/discover`, `initialize`,
`ping`, `tools/list` and `tools/call`, and the notifications that go with
them. Resources, prompts, completions, the Tasks extension and subscriptions
are out of scope; a request for one is `-32601`.

### Facing clients

The gateway is **stateless toward clients in both eras.** It never mints
`Mcp-Session-Id`, which the legacy spec allows a server to leave out. This
keeps `/mcp` the same shape as `/.outpost/mcp` and means nothing has to be
cleaned up when a client goes away.

- **A modern request** is one whose `_meta` carries
  `io.modelcontextprotocol/protocolVersion`. The gateway checks it against
  the `MCP-Protocol-Version` header, and `Mcp-Method` and `Mcp-Name` against
  the body, and answers a mismatch or a missing header with 400 and
  `-32020`, as the spec asks. An unsupported version is 400 with `-32022`
  and the versions it does support.
- **`initialize`** is answered in the client's version if it is one of the
  legacy versions above, otherwise in 2025-11-25, and `notifications/initialized`
  with 202. Later legacy requests carry no session, which the gateway doesn't
  need: each request is checked and answered on its own.
- **GET and DELETE** are 405 with `Allow: POST`, which both eras accept
  (legacy: no stream offered; modern: GET is gone).
- **Batches** are refused, as at `/.outpost/mcp`; 2025-06-18 took them out.
- **Replies** are always one JSON body, never an event stream. Both eras let
  a server choose, and one body is simpler to bound and to check.

The gateway advertises `tools` with `listChanged: false`. A client that wants
a fresh list asks again; modern clients get `ttlMs` with each list (below).

### Facing services

The gateway calls each service **in-process**, the way the Connect page's
check (`probeMCP`) does: it builds an `http.Request` for the service, hands
it to `proxyAsTo` with a capturing `ResponseWriter`, and reads what comes
back. Every rule the proxy's `Rewrite` applies, the identity strip, identity
on the outgoing copy, the request id and the forwarded headers, applies to
these calls unchanged. Nothing in the gateway builds identity headers itself.

The capture is bounded (`mcpGatewayMaxReply`, 8 MiB to start: a tools list
of a few hundred tools, or a large tool result), and a reply over it is a
tool error for that app, not a truncated JSON body.

**Era detection** follows the spec's rule for HTTP clients. The first time
the gateway reaches a service it sends a modern `server/discover`. A JSON-RPC
error the gateway recognises, or a result, means modern. A 400 with an empty
or unrecognised body, or a 404 or 405 for the method, means legacy, and the
gateway falls back to `initialize`. The era is cached **per service and
run**: the entry is keyed by the route's name, port, `mcp_path` and release,
and dropped whenever the route table shows the service leave `running`. A
restart, an update or a changed `mcp_path` therefore detects it again. The
route table carries no PID, and doesn't need to for this.

**Legacy sessions are never shared between tokens.** A legacy service can tie
its session to the identity it saw at `initialize`, so the gateway keeps one
session per (service, access token id), opened on first use, closed with
DELETE after five idle minutes, and dropped when the token is revoked, its
user is disabled or removed (`endUserAccess`), or the service's era entry is dropped. A 404
on a request with a session, the legacy sign that the session has expired, is
answered by opening a new one and retrying once.

**Modern services** get `_meta` on every request: the protocol version, the
gateway's own client info (`outpost`, with Outpost's version), and the
capabilities the gateway has, which is none. The gateway sets `Mcp-Method`,
and `Mcp-Name` with the service's own tool name, not the merged one, and
computes any `Mcp-Param-*` headers the tool's `inputSchema` asks for (with
`x-mcp-header`) from the arguments, rather than passing the client's on. A
client's `Mcp-Param-*` headers were computed against the merged definition
and aren't trusted for routing.

**Requests from a service** (legacy `elicitation/create`, `sampling/createMessage`
or `roots/list` on a call's event stream) aren't relayed in v1: the gateway
answers each with `-32601` so the call can carry on or fail. A modern
service's `input_required` result is passed back to the client as a tool
error naming the app, with a note that `/mcp/<name>` supports it. Both are
recorded in the access log so we can see whether anyone needs more.

**Progress and other notifications** a service sends on a call's stream are
dropped in v1; the call's result is what the client gets. Cancellation goes
the other way: a client that closes the request cancels the context, and with
it every call the gateway is making for it.

### Translating

What the gateway passes between eras is the tool definitions and the call
results, and it keeps every field it doesn't know about. It changes only:

- the tool's `name` (merged going out, bare going in);
- `resultType: "complete"`, added for a modern client and left off for a
  legacy one;
- `_meta` on results: the service's `io.modelcontextprotocol/serverInfo` is
  replaced with the gateway's own.

The relay works on `json.RawMessage` and touches only those keys, so a field
added by a later spec, or a service's own extension, passes through as sent.
This is why the relay isn't built on the MCP Go SDK, which decodes into its
own types.

## Listing

`tools/list` fans out to every app the token reaches, in parallel, each with
its own deadline (`listTimeout`, 2 s), and merges what comes back in a fixed
order: apps by name, each app's tools in the order it gave them.

- **Paging.** The gateway follows each service's `nextCursor`, up to
  `probeMaxPages` pages, and gives the client one page. A merged list is far
  under any size a client limits, and a cursor that encoded every service's
  own position would be state the gateway doesn't want to keep.
- **Cache.** A service's list is cached per (service, user) for its `ttlMs`
  if it sent one with `cacheScope` absent or `"private"`, otherwise for 30 s,
  never more than 5 min. Per user, because a service can list different tools
  for different people. The token's checks are never cached; only the
  service's answer is. Entries go when the service's era entry does.
- **Failure.** A service that times out, errors or answers with something
  that isn't MCP is left out of the list, and the `instructions` and the
  access log say which. It doesn't fail the request: the other apps' tools
  are listed as usual. A call to its tools is a tool error saying it isn't
  answering (it is in the token's reach, so saying so reveals nothing).
- **Names that can't be merged.** The spec asks for tool names of at most 128
  characters from `A-Za-z0-9_.-`. A merged name over 128, or a tool whose own
  name has other characters, is left out of the merged list, with a warning in
  `outpost status` and the Connect page, and still works at `/mcp/<name>`.
  Shortening it would make a name that the app doesn't know.
- **Speed.** With every list cached, `tools/list` does no I/O beyond the
  token lookup. With an empty cache, the time is the slowest service's.
  The issue's target, ten healthy services listed in under a second on a
  Raspberry Pi 4 from cold, is a benchmark in step 3.

`tools/list` also carries the gateway's own `ttlMs`: the shortest of the
services' remaining cache times, so a modern client asks again about when the
answer could change.

## Calling

`tools/call` with `name: "sous__search_recipes"`:

1. Split at the first `__`. No `__`, or a service part that isn't a valid
   label, is `unknown tool`.
2. Apply the access checks above for that one app, and the manifest's
   filters (`include`, `tools`, `hide_tools`, `read_only`). Any failure is
   `unknown tool`, `-32602`, the same message whichever check failed.
3. Send `tools/call` with the bare name, through the service's era, and
   return its result with the translation above.

The gateway doesn't check that the tool is in the service's current list
before calling it: the service is the judge of its own tools, and a list
fetched a moment ago may already be stale. `hide_tools` and `read_only` are
checked against the name and, for `read_only`, the cached definition's
`annotations.readOnlyHint`; with no cached definition the list is fetched
first.

The access log line for the request gets `app`, `mcp_method` and `mcp_tool`
(the merged name), so a call can be found by what it did. A list notes no
app.

## Search mode

With `tools = "search"`, `tools/list` offers four tools in place of the
merged list, to save a model's context when there are hundreds:

| Tool             | Does                                                                 |
|------------------|----------------------------------------------------------------------|
| `find_tools`     | `query` → up to 20 merged names, with each one's title and first line |
| `describe_tool`  | `name` → the tool's full definition                                   |
| `call_read_tool` | `name`, `arguments` → calls it, only if `readOnlyHint` is true        |
| `call_tool`      | `name`, `arguments` → calls it                                        |

`find_tools` matches words in names, titles and descriptions, scored simply
(no embeddings: the gateway can't assume a model is there). `call_read_tool`
is marked `readOnlyHint` itself, so a client that auto-approves read tools
can approve it, and `call_tool` isn't. Every call goes through the same steps
as a direct `tools/call`, so `call_tool`, like a direct call, leaves an app
the token reaches to judge its own tools. In this mode the apps' tools can't
be called by their merged names, only through the four, since only the four
are listed.

`readOnlyHint` is the service's own claim and the spec calls annotations
untrusted. Here the services are the operator's, which is why the gateway
uses it at all; the docs say that `call_read_tool` is only as honest as the
app.

## Configuration

```toml
# config.toml
[gateway.mcp]
enabled = false      # the default; nothing below matters while it's false
tools   = "direct"   # or "search"
```

```toml
# a service's manifest
[mcp_gateway]
include    = true             # the default
tools      = ["*"]            # globs, path.Match; the default is every tool
hide_tools = ["delete_*"]     # globs; applied after tools
read_only  = false            # true lists only tools marked readOnlyHint
```

`[gateway.mcp]` lives in `config.Gateway` as `MCP`, and is only valid with
the gateway enabled. `[mcp_gateway]` is validated like every other manifest
table: a bad glob is an error, and setting anything in it without `mcp_path`
is a warning, like `mcp = true` without one today. The filters apply at `/mcp`
only, never at `/mcp/<name>` (open decision 3).

## Code

- **`internal/mcpagg`** has no HTTP server and imports nothing from the
  gateway: merged names and splitting them; JSON-RPC messages as raw JSON;
  the eras, detection and the translation; header checks; reading a reply
  that is JSON or an event stream; the per-service list cache; legacy
  sessions; the filters. It reaches a service through an interface the
  gateway implements:

  ```go
  type Caller interface {
      // Call sends one message to service as the caller the context names,
      // and returns its status, headers and body, read up to the limit.
      Call(ctx context.Context, service string, h http.Header, body []byte) (Reply, error)
  }
  ```

  Tests drive it with fake services in both eras and no gateway at all.
- **`internal/gateway/mcpgateway.go`** serves `POST /mcp`: the token, the
  access checks, the Origin check, and the `Caller` built on `proxyAsTo` and
  a capture like `probeCapture`. `route` sends the exact path `/mcp` there
  only when the feature is on. When it's off, `/mcp` falls through as now: a
  token there is refused by `refuseAccessToken`, and anything else gets the
  portal's not-found page.
- **`internal/manifest`**: `[mcp_gateway]`.
- **`internal/config`**: `[gateway.mcp]`.
- Step 5 adds the status everywhere else: `outpost status` and the TUI say
  whether an app is in the gateway and why not; the Connect page offers the
  one URL; the own MCP server reports the same.

The supervisor isn't involved: nothing here is reconciled, and the route
table the gateway already has carries what it needs.

## Testing

- **Access**, at `/mcp` against `/mcp/<name>` for the same token: scope,
  `allow`, a disabled user, a revoked token, two tokens, a cookie alone.
  Each forbidden case gives the same answer as a missing tool.
- **Identity**: a service sees its own identity token and no access token,
  for every call in a request that reaches several apps.
- **Eras**: a matrix of legacy and modern clients against legacy and modern
  services, list and call, with a service that answers in an event stream.
- **Headers**: every `-32020` case on the way in, and `Mcp-Name` and
  `Mcp-Param-*` as the service needs them on the way out.
- **Sessions**: one per token, expiry and the retry, revocation and restart.
- **Failure**: a stopped service, one that hangs past the deadline, one that
  sends a reply over the limit; the others keep working.
- **Off**: with `enabled = false`, `/mcp` with and without a token answers as
  it does today, and every existing endpoint's tests pass unchanged.
- **The issue's acceptance**: Claude Code and Hermes each connect with one URL
  and one token and call tools on three services (by hand, written up in the
  PR); the Pi 4 benchmark.

## Implementation plan

As in #254:

1. This note.
2. `internal/mcpagg`.
3. `POST /mcp`, config, listing, calling and the access-log fields: the first
   usable version.
4. `[mcp_gateway]` in the manifest.
5. CLI, TUI, portal and own-MCP status; user docs, with the risk above.
   (No REST endpoint lists services, so REST has nothing to report it in.)
6. Search mode.
7. External MCP servers over HTTPS, keys from the secrets store (after v1).
8. The merged endpoint on the internet, after its own design note (after v1).

## Alternatives considered

- **MetaMCP or another gateway, run as a service.** It would need its own
  users, tokens and access rules beside Outpost's, and the apps would see the
  gateway as the caller, not the person.
- **Proxying the client's request to each service** in place of building
  new ones. A list has to go to many services and be merged, and a call's
  headers have to change, so the gateway reads replies in any case. Building
  each request keeps the client's headers out of the services' entirely.
- **Sessions toward clients.** Legacy clients would keep one, but it would be
  state to expire and clean up, for nothing the gateway needs.
- **Shortening names over 128 characters.** The name a model saw would be one
  no app knows, and two could collide.

## Open decisions

From the issue, with the proposals carried forward:

1. **Internet before external servers?** Proposed: no. One approval would
   open several apps, which reverses today's limit of one app per internet
   token.
2. **Do services join by default once it's on?** Proposed: yes, since the
   same token already reaches each one.
3. **Do the filters also apply at `/mcp/<name>`?** Proposed: no.

New here:

4. **Legacy version for a client we don't know.** Proposed: 2025-11-25, the
   newest legacy version, as the spec asks a server to offer its latest.
5. **Progress notifications.** Dropped in v1. If a long tool needs them, the
   gateway can answer that call as an event stream and forward them.

## Spec points still to confirm

These come from reading the 2026-07-28 pages, but not `schema.ts`, and step 2
checks each one there before relying on it: the exact name and `data` shape of
the unsupported-version error (`-32022`); the `server/discover` result's
fields; the encoding rules for `Mcp-Param-*` values; and whether
`annotations.readOnlyHint` is still the field name in 2026-07-28.
