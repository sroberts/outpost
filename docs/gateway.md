# The login gateway

The portal, sign-in, people, security keys, access tokens, and what Outpost trusts.

## The login gateway

An optional HTTP front door in the daemon. People log in once at a portal and
reach each service at its own subdomain, `<name>.<domain>`, and every request
the service receives says who sent it. It's off unless you turn it on:

```toml
[gateway]
enabled    = true
public_url = "https://outpost.example"   # the portal, as browsers see it
# name            = "Home Outpost"       # what the portal calls itself; defaults to Outpost
# listen          = "127.0.0.1:8443"     # where the daemon listens
# domain          = "outpost.example"    # apps at <name>.<domain>; defaults to public_url's host
# tls_cert        = "/path/to/fullchain.pem"   # serve TLS directly; leave both unset
# tls_key         = "/path/to/privkey.pem"     # when something in front terminates it
# trusted_proxies = ["127.0.0.1/32", "::1/128"] # may set X-Forwarded-*
# allow_insecure  = false                # see below
# tailscale_name  = "outpost"            # the portal's own tailnet node; see below
# require_2fa     = false                # everyone needs a security key; see Security keys
```

With Tailscale on, that is all the setup it needs: each app is served at its
own node's tailnet address (below), with that node's certificate, and
`tailscale_name` puts the portal on the tailnet as a node of its own
([The portal on the tailnet](#the-portal-on-the-tailnet)). Without Tailscale, it needs a wildcard:
`*.outpost.example` resolving to the machine, and a certificate that covers
it, whether the gateway serves TLS itself or something in front of it does. A plain-http `public_url` is fine on loopback, behind a
proxy that terminates TLS, but with a network-facing `listen` Outpost rejects
the config unless `allow_insecure = true`, because passwords would cross the
network in clear.

With no users yet, `outpost serve` logs a one-time setup link that creates the
first admin; `outpost user add <name> --admin` does the same from a terminal.
The link stops working once anyone exists, or when the daemon restarts.

What a service receives on every request, once its user is logged in:

| Header | Example |
|---|---|
| `X-Outpost-User` | `alice` |
| `X-Outpost-Name` | `Alice Example` (may be empty) |
| `X-Outpost-Email` | `alice@example.com` (may be empty) |
| `X-Outpost-Groups` | `family,kids` |
| `X-Outpost-Identity` | an Ed25519-signed JWT, valid for 60 seconds, `aud` the app's host, `svc` the app's name |

Any `X-Outpost-*` header a client sends is removed first, and Outpost's own
cookie never reaches the service. The token verifies against the keys at
`/.well-known/jwks.json`, which `outpost auth rotate-key` replaces, keeping the
old key published for a day. With the gateway on, every service also gets
`OUTPOST_AUTH=gateway`, `OUTPOST_ISSUER` and `OUTPOST_JWKS_URL`; a running
service picks them up at its next restart.

With Tailscale on as well, a service's own tailnet address goes through the
gateway too, so there is no way in that skips the login. Its node serves
`https://<tailscale_name>.<tailnet>.ts.net` with the tailnet's certificate,
redirects plain http there, and hands every request to the gateway, which
treats that name as the app's address: the portal links to it and the login
sends you back to it. No wildcard DNS or certificate is needed for this. If
Tailscale gives the node a different name because the one asked for is taken
(`yarr-1`), the gateway uses the name the node actually got. Turning the
gateway on in an existing tailnet setup changes nodes from plain http on port
80 to this; `outpost daemon restart` picks it up.

### The portal on the tailnet

The gateway listens on loopback, so with nothing in front of it the portal
can't be reached from anywhere else, even when `public_url` names the
machine's tailnet address. `tailscale_name` gives the portal a tailnet node of
its own, run like a service's (`outpost __tsnet-node`, state in
`~/.outpost/tsnet/_portal/`), which serves HTTPS with the tailnet's
certificate and hands everything to the gateway:

```toml
[gateway]
enabled        = true
public_url     = "https://outpost.<tailnet>.ts.net"
tailscale_name = "outpost"
```

The node can't take the machine's own name, which the machine already has, so
it needs one of its own. It needs Tailscale on, and `public_url`'s host has to
be `<tailscale_name>.<something>`; Outpost refuses the config otherwise. No
service's `tailscale_name` may be the portal's. Like any node, it answers only
requests for its own name, so a peer can't name an app's host through it.

The portal's address is fixed when the daemon starts: its host, cookie names,
`OUTPOST_ISSUER` and the login links all come from `public_url`. So if
Tailscale gives the node another name because `outpost` is taken
(`outpost-1`), Outpost doesn't follow it. The daemon log says so in one line
naming both, and `outpost gateway status` shows a warning. Free the name in the
Tailscale admin console, or change `public_url` and `tailscale_name` to match,
and restart the daemon. `outpost gateway status` also shows the node's state
and, while it waits to be authorised, its login URL.

**Moving an existing setup over** is a one-time change by hand: set
`public_url = "https://outpost.<tailnet>.ts.net"` and
`tailscale_name = "outpost"` under `[gateway]`, then run
`outpost daemon restart`. Every service restarts with the daemon and picks up
the new `OUTPOST_ISSUER`. Browser sessions belong to the old host, so everyone
signs in again. If `tailscale serve` was forwarding the machine's name to the
gateway, it can be turned off with `tailscale serve reset`.

What the gateway decides goes in the activity feed, and `outpost gateway
activity` shows it: who signed in or out and from which address, failed and
throttled sign-ins, refused apps, password changes, use of the setup link,
security keys added, removed, used and refused, recovery codes used and
replaced, an admin's reset or requirement of a user's keys, access tokens
created, revoked and rejected, and updates, starts, stops, restarts and
backups done from the portal.
A failure is recorded the first time; repeats of the same one within ten
minutes become a single line, such as
`4 more failed sign-ins for "alice" from 192.0.2.7 since 21:14`. Throttled
attempts are counted by address alone, whatever name they try. A name
someone typed at the sign-in form is shown quoted, with control characters
escaped. `outpost user list` shows each user's last sign-in.

### The catalog

After signing in, the portal lists the apps you can open as stations on one
line, running apps first. An app that isn't up shows why ("Stopped after 3
crashes", "Stopped on purpose"), and an admin also sees the `outpost status`
command to look closer. Past a dozen apps a filter appears. The account page
adds and removes [security keys](#security-keys), and lists where you're signed in (the browser and system, when and from which
address you signed in, roughly when you were last active, and the apps you
opened there), and signs out any one of those devices, or every one but the
one you're using, along with every app they opened. It also changes your
password, which signs out every other device, and signs you out everywhere at
once. `outpost user sessions <name>` shows an admin the same list.

An admin also gets a **Manage** menu on each app: Start, Restart, Back up now
and Stop, whichever make sense for the state it's in, and Update when a newer
release is waiting. Everything but Start asks first and says what it will do,
since each takes the app away for a while. They go through the daemon's API,
as `outpost start` and the rest do. The row says what's under way, the page
refreshes until it's done (holding off while a menu is open), and the outcome
stays on the row for five minutes.
`outpost gateway activity` records who did what.

An open catalog keeps up with apps restarting on their own, and catches up when
you come back to its tab after 15 seconds or more away. It doesn't refresh on a
timer otherwise, or at all while its tab is out of view, because each load renews
the session and a forgotten tab should still sign out. So a crash that happens
while you're watching a quiet page shows once you reload.

Each app also shows what it's using, to everyone who can see it: a line such
as `2.0%  84 MB  1.2 GB`, with an icon for CPU, memory and storage, and under
**Last 24 hours** a small graph of each:

- **CPU** is a percent of one core, as `top` shows it, so a busy app on
  several cores can pass 100%. Each point is the busiest half minute in its
  quarter hour.
- **Memory** is the resident memory of the app's whole process group.
- **Network** is the bytes the gateway carried to (in) and from (out) the
  app. Only traffic through Outpost's gateway is counted; anything that
  reaches the app directly, on loopback or its own tailnet node without the
  gateway, isn't.
- **Storage** is the size of the app's storage directory, measured every ten
  minutes, whether or not it runs. A walk that stops short says "at least".

A gap in a graph is time the app wasn't running. The history is kept in the
daemon's memory, a day of it, and starts again when the daemon restarts; until
there's a full day, the graphs fill in from the right and say when they start.
CPU and memory are read with `/bin/ps` on macOS and from `/proc` on Linux.

What the catalog shows, and who may open an app, come from optional manifest
fields:

```toml
title        = "Yarr"                      # what the catalog calls it; defaults to the name
description  = "RSS reader"                # one line under the title
subdomain    = "rss"                       # serve at rss.<domain> instead of <name>.<domain>
hostname     = "yarr.tail1234.ts.net"      # or a full hostname instead (not both)
allow        = ["alice", "group:family"]   # who may open it; empty means everyone
hidden       = true                        # leave it out of the catalog (still reachable)
public_paths = ["/webhook/*", "/feed.xml"] # served without a login
```

- **`allow`** is checked on every request and before a sign-in link is
  issued; someone not on it gets a plain "No access" page. Admins reach every
  app and see every one, hidden ones marked. A name that matches no user or
  group yet is logged, not refused, so a manifest can come first. It also
  decides who may open the app's [raw TCP forwards](tailscale.md#raw-tcp-forwards).
  An app's **Who can open** setting, under its **Manage** menu in the
  portal, can set it instead: everyone who can sign in, or only the people
  and groups ticked. Like Internet access it wins over the manifest until
  **Use the manifest's setting** puts the manifest back, and it is held to
  the same rules. Ticking nobody is refused rather than read as everyone.
  From a terminal:

  ```
  outpost access <service>                 who may open it, and where that's set
  outpost access <service> --allow A...    only these usernames and group:<name>s
  outpost access <service> --everyone      everyone who can sign in
  outpost access <service> --reset         go back to the manifest's
  ```
- **`public_paths`** are for webhooks and feeds that carry their own
  credentials. A pattern is an exact path or a prefix ending in `/*`. With
  [`funnel = true`](tailscale.md#funnel-webhooks-from-the-internet) the internet reaches
  them too. An app's Internet access setting, under its **Manage** menu in
  the portal, can set them instead, and then wins over the manifest.
  Requests there still have every `X-Outpost-*` header and Outpost's cookie
  removed, and only a path already in its simplest form matches, so
  `/webhook/../admin` gets no exemption.
- A release's `outpost.toml` may set `title`, `description` and
  `public_paths`, which `outpost add` copies into the manifest. Who gets in and
  where the app lives stay the operator's call.
- With the gateway on, a service name that can't be a DNS label is a manifest
  error unless `subdomain` or `hostname` gives it an address.

Not built yet: app icons. The catalog marks each app with its station.

### People

An admin's **People** page (`/people`) lists everyone who can sign in and
where each stands: active, invited, invite expired, not set up, or turned off.
Nobody has to choose a password for anyone else:

- **Invite someone** takes a name (the username is made from it unless you
  give one), an optional email, groups, the apps they can open (of those not
  open to everyone, which adds them to each app's Who can open setting), and
  whether they're an admin, and shows a link, with a message ready to paste into a text or chat. The link
  opens a page that greets them by name, asks them to choose a password, and
  signs them in. It works once, for 7 days; making a new one ends the old.
  Ticking an app whose list still comes from its manifest copies that list
  into the app's portal setting with them added, so later edits to the
  manifest's `allow` don't reach it until **Use the manifest's setting**.
  An app a group you gave them already opens is left as it is.
- **Reset password** makes a link that works once, for an hour, for someone
  who has forgotten theirs. Their old password keeps working until they use
  it; then every session and access token they had ends. A reset never stands
  in for a security key: someone with one still needs it to sign in.
- **Edit** changes a name or email. An email another person already has is
  refused.

Each name opens that person's own page (`/people/<username>`), which holds
everything that changes their access:

- **Groups**, and **make an admin** or **stop being an admin**.
- **Apps they can open**, hidden ones too, and why: open to everyone, shared
  with them by name, or through a group.
- **Turn off** signs them out everywhere, revokes their access tokens and
  cancels any invite or reset link, until they're turned back on. Nothing of
  theirs is removed.
- **Where they're signed in**, with a Sign out for each device and **Sign out
  everywhere**, which revokes their access tokens too.
- **Security keys**: require one of them, or **reset** them for someone who
  has lost theirs (their keys and recovery codes go, and they sign in with
  their password next).
- **Set a password for them**, for someone sitting next to you. A reset link
  is the usual way, so you never know it.
- **Remove**, for good: you type their username to confirm.

Making someone an admin, resetting their keys, setting their password and
removing them each ask for your own password again, under the sign-in
throttle. You can't turn yourself off, remove yourself or change your own
admin rights there (another admin can), and your own password, keys and
sign-ins stay on your account page. Every change is recorded in the activity
feed with the admin who made it.

**Your details**, on everyone's account page, change your own name and email;
a new email asks for your password again, since reset links go there. An email
you set yourself isn't used to recognise your tailnet devices, and isn't sent
to your apps, until an admin saves it on the People page, where it's marked
"set by them", as it is in `outpost user list` and the TUI's people view:
otherwise anyone could type someone else's Tailscale login, or
claim an app account that's linked by email. An admin's own email counts as
confirmed. **Apps you can open** lists each app that's open to you and why:
open to everyone, through a group, or shared with you by name.

A link is shown once and never stored, only its hash. The token in it moves
into a cookie on arrival and out of the address bar, so it isn't left in the
browser's history. If the portal can only be reached on the tailnet, the
person needs to be on it too. `outpost user invite`, `user reset` and
`user edit` do the same from a terminal, and so does the dashboard.

**Emailing links.** With [Mail](shared-services.md#mail) set up, the invite form and the
invite and reset buttons offer to email the link to the person's address
(`--send` from a terminal). It comes from the account's `+outpost` address,
signed with the portal's name and the admin who made it, and answers go to
that admin when Outpost has a confirmed email for them. The link still shows
on the page, so if the email can't be sent, or doesn't arrive, you can send
it another way. The sign-in page's **Forgot your password?** emails a reset
link to whoever has the username or email typed, if they have a password and
an email an admin set or confirmed (one they typed themselves gets nothing
until an admin saves it). It gives the same answer whoever it names, sends
one person at most one link every 15 minutes, slows down an address that
keeps asking, and never replaces a live reset link an admin made. Without
mail it names the admins to ask instead. Outpost sends at most 100 messages
a day of its own, counted apart from every app's; what the form asks for has
a smaller limit of 20 a day, counted apart again, so a stranger working
through usernames can't stop admins sending invites.

Scripts can list and edit people with an admin's access token for every app:

```
GET  /.outpost/api/people           {"people": [...]}
POST /.outpost/api/people/edit      {"username", "display_name"} → {"person": ...}
```

The API makes no invite or reset link and changes no email: the token an
assistant needs for the MCP server below works on it too, and an assistant
with an HTTP tool could reach it. An email matters more than it looks, since
a tailnet login is matched by email to a person who has none linked. Links
and emails come from the People page, the dashboard, or `outpost user` over
the local socket; `edit` with an `email` answers 403.

A GET also takes an admin's session; a POST takes only a token, so no form on
another site can make one with a browser's cookie. A field `edit` leaves out
stays as it is, and `""` clears it.

And for an admin's assistant, an MCP server at `POST /.outpost/mcp/people`,
apart from the logs and bus server so connecting one doesn't connect the
other. Its tools are `list_people`, `add_person` and `rename_person`. It
deliberately can't make invite or reset links, make anyone an admin, or set
an email, not even a new person's: an assistant reads text it didn't choose,
and each of those lets someone into an account. Someone `add_person` adds
can't sign in until a person sends their invite from the People page.

### Security keys

Anyone can add a security key, such as a YubiKey or any FIDO2 key, or a
passkey on their phone or computer, as a second step after their password.
It works by WebAuthn, so it is tied to the portal's address and a look-alike
site can't use it; nothing is fetched from Yubico or anywhere else to check
one.

**Adding one.** On the account page, **Security keys** takes a name for the
key and your current password, then asks the browser, which asks you to
touch the key or confirm with the device. Add as many as you carry, and
remove one with your password. Removing one, as changing your password does,
signs out every other device and revokes your access tokens and connected
clients, since whoever has the key may be signed in with it; you stay signed
in where you removed it. The page lists each key, when it was added and when
it was last used.

**Signing in** with a key enrolled takes the password first, then a page
that asks you to touch the key. No session exists until the key answers, so
a password on its own reaches nothing. The second step lasts five minutes,
and wrong keys count against the same throttle as wrong passwords. A key
whose signature counter goes backwards is refused and recorded in the
activity feed, because that is what a copy of a key looks like.

**Recovery codes.** Adding your first key shows ten recovery codes, once.
Each signs you in once in place of the key, from the same page. Only hashes
of them are kept, and the account page says how many are left and makes a
new set (your password again), which replaces the old. Removing your last
key removes the codes with it. With the key and the codes both gone, an
admin runs `outpost user 2fa reset <name>`: it removes the user's keys and
codes and, as a password change does, ends every session, access token and
connected client they have. They sign in with their password and add a key
again.

**Requiring one.** `require_2fa = true` under `[gateway]` requires a key of
everyone; `outpost user 2fa require <name>` requires it of one user, and
`unrequire` stops. Someone required to have a key who has none yet still
signs in with their password, but that session reaches only their account
page, to add one: the catalog, apps, the sign-in handoff to an app, the admin
pages and Outpost's own API all send them there or say why not. Once they've
added a key they sign in with it like anyone else. `outpost user list` shows
each user's keys, and whether one is required, once anyone has one or must.

**What it doesn't cover.** Access tokens are their own credential and need
no key. [Raw TCP forwards](tailscale.md#raw-tcp-forwards) are let in by the device's
Tailscale login, not a portal sign-in, so they don't ask for one either.

**The portal's address.** A key belongs to the portal's host, `public_url`
without its port, and works there only. The portal is only served at that
host, so that is where every sign-in happens. Changing `public_url` to another
host leaves every key behind: sign in with a recovery code, or have an admin
reset you, then add your keys again.

**Plain http.** Browsers only let a page use a key in a secure context:
`https://`, or `http://localhost`. A plain-http `public_url` on any other host
can't use keys at all, so Outpost refuses `require_2fa = true` with one.

### Access tokens

Nothing without a browser can sign in, so scripts, agents and MCP clients use a
personal access token instead:

```sh
TOKEN=$(outpost token create alice --name backup-cron --app yarr --expires 90d)
curl -H "Authorization: Bearer $TOKEN" https://yarr.outpost.example/api/items
```

Only the secret goes to stdout, and that is the only time it is shown; the
database keeps a SHA-256 of it. `outpost token list` shows each token's scope,
expiry and roughly when it was last used, and `outpost token revoke <id>` ends
one. Like the password a browser sends, a token needs TLS to be safe on a
network.

**From the portal.** Anyone signed in can manage their own tokens under
**Access tokens** on the account page:
- **Make one.** Give it a name, choose every app you can open or only the
  ones you tick, and pick when it expires, from 7 days to a year, or never. It asks for your
  password again, so a session left open can't mint a credential that outlives
  it. The secret is shown once, with a copy button, on a page that isn't
  cached or linked to.
- **See them.** Each token lists its apps, when it was made, when it expires,
  and when and from which address it was last used.
- **Revoke** any you pick, at once.
- **Rotate** one, with your password. A new token replaces it, with the same
  name and apps and as long again, and the old one goes on working for a day
  so whatever uses it can be moved across. The replaced one is marked as
  such and can't be rotated again.

An admin's **Access tokens** page, `/tokens`, lists every user's tokens,
filtered by user or app, and revokes any of them. Making, rotating and
revoking tokens all go in the activity feed.

A request with a token is treated as that user: the same `allow` check on every
request, and the same `X-Outpost-*` headers and identity token, so an app can't
tell it from a browser. The app never sees the token itself.

- **An app with its own bearer auth.** Outpost only claims a bearer token that
  starts with `opat_`; any other `Authorization` reaches the app untouched. A
  client that needs both sends its app credential in `Authorization` and the
  Outpost token in `Outpost-Token`:

  ```sh
  curl -H "Authorization: Bearer $APP_KEY" -H "Outpost-Token: $TOKEN" \
    https://yarr.outpost.example/api/items
  ```

- **Scope.** A token reaches every app its user may open, or only those named
  with `--app` (repeatable, by service name). Naming an app grants nothing the
  `allow` list doesn't. `--expires` takes days (`90d`), weeks (`12w`) or hours
  (`24h`); without it a token doesn't expire.
- **From the internet.** A token works only on the tailnet unless it is made
  with `--internet`, which needs exactly one `--app` and an `--expires`. It
  then also reaches that app's MCP endpoint from the internet, if the app
  [puts it there](tailscale.md#claudes-connectors-an-mcp-endpoint-from-the-internet). `outpost token list` shows which
  tokens can, under `FROM`.
- **Apps only.** A token is refused on the portal, apart from its
  [MCP endpoints](#mcp-clients), and under `/.outpost/` on app hosts, so it
  can't reach the account page, updates or sign-in, and it never creates a
  session or sets a cookie. Tokens are managed from the CLI, or from the
  account page.
- **A failed token is an answer, not a fallback.** A token that is wrong, expired,
  revoked or out of scope gets a plain `401` with `WWW-Authenticate: Bearer`, and
  one whose user the `allow` list refuses gets a plain `403`; neither is
  redirected to the login. That holds on `public_paths` too and with a good
  session cookie alongside: a request with a bad token isn't quietly treated as
  anonymous. Too many rejected tokens from one address get a `429` with
  `Retry-After`, good tokens included, until it backs off. With no token, public
  paths and browsers work as they always have. A good token on a public path
  gets what a signed-in browser does there: no identity headers.
- **Ending them.** Disabling or removing a user, `outpost user logout`, signing
  out everywhere from the account page, and changing or resetting a password all
  revoke the user's tokens, and enabling the user again doesn't bring them back.
  Ending one browser session on the account page leaves tokens alone.

#### MCP clients

A service that serves MCP over Streamable HTTP says where in its manifest:

```toml
mcp_path = "/mcp"
```

An MCP client with an access token can then reach it at one address on the
portal, `https://<portal>/mcp/<service>`, as well as at its `mcp_path` on the
service's own address, `https://<tailscale_name>.<tailnet>.ts.net`. With the
portal [on the tailnet](#the-portal-on-the-tailnet), from Claude Code:

```sh
export OUTPOST_TOKEN=$(outpost token create alice --name claude-code --app sous --expires 90d)
claude mcp add --transport http sous https://outpost.<tailnet>.ts.net/mcp/sous \
  --header 'Authorization: Bearer ${OUTPOST_TOKEN}'
```

Claude Desktop reaches it the same way through a local `mcp-remote` bridge.

The portal's **Connect an assistant** page, `/connect`, does all of that for
anyone signed in. It lists the apps they can open that have an `mcp_path`,
each with a **Check** that runs `initialize` and `tools/list` through the
portal and says how many tools came back, or what went wrong: no answer, a
status that isn't MCP, or a tool a client will refuse, such as an input
schema whose `properties` is `null`. Pick a client (Claude Code, Claude
Desktop or another), the apps and an expiry, give your password, and it
makes a token scoped to those apps, checks each one with it, and shows the
setup once: the `claude mcp add` commands, a `claude_desktop_config.json`
block that runs `mcp-remote` with the header in an environment variable, or
the common `mcpServers` JSON with the URL and header. An admin is also told
about any app whose manifest says `mcp = true` without an `mcp_path`. Apps
whose MCP endpoint is on the internet are listed with the address to give
claude.ai, which signs in by OAuth with no token.

A request to `/mcp/<service>` goes through everything any token request does:
the throttle, the token, its scope and the app's `allow` list. It then goes to
the service at its `mcp_path`, with the query string kept, with `Host` set to
the service's own host, and with the same identity headers and identity token
(`aud` the service's host, `svc` its name) as anywhere else. It takes tokens only. With no
token it gets `401` with `WWW-Authenticate: Bearer`, never a sign-in page, and
a browser's session doesn't count. A bad, expired or out-of-scope token, a
service that doesn't exist and one with no `mcp_path` all get the same `401`,
so a token can't be used to find out which services there are. `outpost add
--mcp`, or a release whose descriptor says `mcp = true`, writes
`mcp_path = "/mcp"` for you; since a 401 can't say why, `outpost apply` and
the daemon's log warn about a manifest with `mcp = true` and no `mcp_path`.
Only the exact
path is routed: `/mcp/<service>/anything` isn't, and the old SSE transport,
which needs a second path, isn't supported. Responses stream, any `Set-Cookie`
the service sends is dropped (the portal's origin isn't the service's to set
cookies on), `Mcp-Session-Id` passes through, and a service that is down gets
a plain-text `502`. The portal answers OAuth discovery
(`/.well-known/oauth-protected-resource` and the like) with a plain `404`, so
a client whose token has stopped working reports that rather than looking for
a sign-in. `/mcp/<name>` has no OAuth server. Claude's connectors on claude.ai and in
Claude's phone apps run in Anthropic's cloud, not on your tailnet, so they
can't use `/mcp/<name>`. They can use an app whose MCP endpoint is
[put on the internet](tailscale.md#claudes-connectors-an-mcp-endpoint-from-the-internet), which signs them in through Outpost.

#### One endpoint for every app

With this in `config.toml`, the portal also answers `POST /mcp`, one MCP
endpoint with the tools of every app the token reaches:

```toml
[gateway.mcp]
enabled = true
```

```sh
claude mcp add --transport http outpost https://outpost.<tailnet>.ts.net/mcp \
  --header 'Authorization: Bearer ${OUTPOST_TOKEN}'
```

Each tool is named `<app>__<tool>`, such as `sous__search_recipes`. The token's
scope and each app's `allow` list are checked on every list and every call,
and an app the token can't reach is simply absent: calling one of its tools
gets the same `unknown tool` error as a tool that doesn't exist. Each call
reaches its app as `/mcp/<name>` would, with the caller's identity and never
the token. An app that is stopped or doesn't answer within two seconds is
left out of the list, and the others still work. A tool whose merged name
would be over 128 characters, or has characters other than letters, digits,
`_`, `.` and `-`, is left out (the daemon's log and `outpost gateway status`
say which) but still works at `/mcp/<name>`. The endpoint speaks MCP
2026-07-28 and the earlier versions, to clients and to apps, in any mix. It's
off by default, and off, `/mcp` is just another portal path.

For an admin's token, `/mcp` also offers Outpost's own tools from
`/.outpost/mcp`, named `outpost__list_services`, `outpost__read_logs` and so
on, under the same rules as there: a token made for the internet gets none of
them, and one made for some apps reads only those apps' logs.

With `/mcp` on, the Connect page offers **One address for all of them**: the
setup it writes adds one server, `outpost`, at `/mcp`, with a token for the
apps picked. An app picked that `/mcp` leaves out is set up at its own
address beside it. `outpost gateway status` and the TUI's gateway view add an
**In /mcp** column saying, for each app, whether it's in and why not, or how
its `[mcp_gateway]` narrows it; `outpost status <app>` says the same on its
`mcp:` line, and Outpost's own `list_services` tool reports it too.

With many apps, the list of tools can take up much of a model's context
before it has done anything. `tools = "search"` lists four tools in place of
them all:

```toml
[gateway.mcp]
enabled = true
tools   = "search"   # the default is "direct", every tool listed
```

| Tool             | Does                                                                |
|------------------|---------------------------------------------------------------------|
| `find_tools`     | `query`: up to 20 tools, best match first, each with its name, title and the first line of its description |
| `describe_tool`  | `name`: the tool's full definition, with its input schema           |
| `call_read_tool` | `name`, `arguments`: calls the tool, only if its app marks it `readOnlyHint` |
| `call_tool`      | `name`, `arguments`: calls the tool                                 |

`find_tools` matches the words of the query against each tool's name, title
and description; there's no model behind it. It finds only what the direct
list would hold, so the token's scope, `allow` and `[mcp_gateway]` apply as
before, and the other three say a tool they can't reach isn't there. The
tools aren't callable by their own names in this mode, only through these
four. `call_read_tool` is marked read-only, so a client that approves read
tools without asking approves it, and `call_tool` isn't; `call_read_tool`
is only as honest as the app's `readOnlyHint`. `outpost gateway status` says
when the mode is on. Changing it takes a restart of the daemon.

An app's manifest can narrow what `/mcp` offers of it:

```toml
[mcp_gateway]
include    = true            # the default; false leaves the app out of /mcp
tools      = ["*"]           # globs on the app's own tool names; the default is all
hide_tools = ["delete_*"]    # left out, after tools
read_only  = false           # true offers only tools the app marks readOnlyHint
```

A tool left out is listed nowhere at `/mcp`, and calling it gets the same
`unknown tool` error. The table takes effect at the next request and restarts
nothing. A bad glob is an error, and the table without `mcp_path` is a
warning, since there are then no tools to offer.

One endpoint puts one app's content in the same conversation as another
app's tools that change things. A note that says "delete every recipe" is
read by the model with Sous's delete tool in reach. Give each assistant its
own token, made with `--app` for only the apps it needs.

`[mcp_gateway]` helps here, but it's curation, not a boundary: `/mcp/<name>`
still offers every tool to the same token, and `read_only` is only as honest
as the app's own `readOnlyHint`. What a token can reach is decided by its
`--app` scope and each app's `allow`.

## What Outpost trusts

Outpost is built for one person's machine, and its trust boundaries follow
from that. Knowing where they are tells you what adding a service means.

**A service is trusted as much as Outpost itself.** Every service runs as the
same user as the daemon, with no sandbox. It can read everything under
`~/.outpost` — `auth.db` with its password hashes and the keys that sign
identity tokens, `secrets.db` and the key that unseals it, so every other
service's secrets and the AI providers' API keys, `ai.db`, from which any
app's AI token can be made,
`config.toml` with the Tailscale auth key, each node's
tailnet identity — write a manifest, which is running any command as that
user, and talk to the control socket, which can add an admin or mint an
access token. `outpost add <url>` installs a release binary from a GitHub
repository; that is a decision to trust its author with the whole box. Read
the repository before you add it.

**Services trust the gateway by its headers, and so does anything else on the
machine.** A service listens on loopback and reads `X-Outpost-User` from the
gateway. Nothing stops another process on the machine — another service,
say — connecting to that port directly and sending the same header with any
name in it. The identity token in `X-Outpost-Identity` is the way a service
tells the gateway from a neighbour; the [service contract](../outpost-service-spec.md)
says when to verify it. A service that verifies it also checks its `svc` claim
against `OUTPOST_SERVICE`, so a neighbour can't replay a token the gateway
minted for the neighbour itself. The login front door keeps the outside out; it does
not keep services apart from each other.

**A public path behind Funnel is on the internet.** With `funnel = true`,
anyone can send it anything, as often as they like. Outpost makes sure only
those paths are reachable, anonymously, but it can't tell a real webhook
from a forged one: the app has to check the signature. See
[Funnel](tailscale.md#funnel-webhooks-from-the-internet).

**An MCP endpoint on the internet is Claude acting as you.** With
`mcp_funnel = true`, the token sits in a connector's settings at Anthropic,
and Claude uses it, with every tool the app offers, writes included. What
Claude reads in a conversation, such as a web page or a recipe imported from
one, can steer what it does with them. See
[Claude's connectors](tailscale.md#claudes-connectors-an-mcp-endpoint-from-the-internet).

**Loopback is a trusted proxy.** By default `trusted_proxies` is the loopback
range, because that is where the tailnet nodes and `tailscale serve` connect
from, and they say in `X-Forwarded-For` who the client was. So can any other
local process, which then chooses the address the activity feed records and
the sign-in throttle counts by. Set `trusted_proxies` to exactly what is in
front of the gateway if that matters to you.

**Apps are one site.** Without Tailscale, every app is at `<name>.<domain>`,
and browsers treat those as one site: a page in one app can make a request
to another with the user's cookie, and the gateway adds the user's identity
to it. The gateway checks the origin of its own forms, not of an app's. An
app behind the gateway needs its own check on requests that change things;
the service contract asks for one. On the tailnet each app has its own
`.ts.net` name, which browsers keep apart. Under plain http, with the
`outpost` cookie in place of `__Host-outpost`, apps can also set cookies for
each other; use https anywhere that matters.

**A tcp forward is only as narrow as the service behind it.** The gateway
decides which Outpost users' devices may open a [raw TCP
forward](tailscale.md#raw-tcp-forwards), but it can't tell the service who they are, and
anyone allowed in talks to the service directly. Treat the forwarded port as
you would one open to those users on the internet: the service's own
authentication is what stands between them and it.

**Tailscale sees its own logs.** Each node is a `tsnet` program, and by
default tsnet sends its logs to Tailscale's log service, as the Tailscale
client does. Nothing of Outpost's goes in them, but it is traffic you didn't
configure; `TS_NO_LOGS_NO_SUPPORT=true` in the daemon's environment turns it
off, at the cost of Tailscale's support.
