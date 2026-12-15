# Tailscale

A tailnet address per app, gateway-only apps, TCP forwards and Funnel.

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
[login gateway](gateway.md#the-login-gateway) on, it serves HTTPS and proxies to the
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
  DNS described under [The login gateway](gateway.md#the-login-gateway). With the portal
  [on the tailnet](gateway.md#the-portal-on-the-tailnet) and no `[gateway] domain`, the
  address is under the portal's node, which MagicDNS doesn't resolve, so only
  the next way in works; `outpost apply` warns about that.
- **From an MCP client** with an access token, at
  `https://<portal>/mcp/<name>`, when the app has an
  [`mcp_path`](gateway.md#mcp-clients).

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
[security key](gateway.md#security-keys) is never asked for here, even of a user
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

On claude.ai, add a custom connector with that URL and nothing else. Claude
opens Outpost's sign-in in your browser, on the tailnet; sign in and press
**Allow**, and Claude renews its own access from then on, with no token to
make. The portal's **Connect an assistant** page lists these addresses. The
design is in `docs/design/mcp-oauth.md`. A token made with `--internet` also
works, sent under the connector's **Request headers**, where Anthropic offers
them. Claude's phone apps then have it like any other connector. Add the
connector for yourself, not for a Team or Enterprise organization, which
would act as you for every member.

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
