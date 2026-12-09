# Review flows

The portal's primary paths, for `/web-app-review`. Run against a throwaway home:
gateway on, Tailscale off, a few `fakeservice` apps. Never against the operator's
real home, and never with `outpost install`. Check each at 1280px and 390px.

## 1. First-run setup
1. With no users, open `/`. Expected: the sign-in page; setup isn't open to anyone who finds it.
2. Open the one-time setup link the daemon logs at start. Expected: the setup form.
3. Submit a mismatched or short password. Expected: an inline error, nothing created.
4. Submit a valid admin. Expected: signed in, on the catalog.

## 2. Sign in and out
1. Signed out, open `/`. Expected: the sign-in page.
2. Submit a wrong password. Expected: an error, no session.
3. Submit the right password. Expected: the catalog.
4. Sign out. Expected: back at sign-in; `/` no longer shows the catalog.

## 3. Catalog
1. Open `/`. Expected: one row per app with its state and a usage line in KB, MB or GB.
2. With 13 or more apps, type in the filter. Expected: rows narrow to matches; clearing restores them. It isn't there with fewer.
3. Open a row's usage panel. Expected: CPU, memory, traffic and storage sparklines.

## 4. Open an app through the gateway
1. Follow an app's link. Expected: the app answers at its own host with no second sign-in.
2. Go back and reopen the catalog within a minute or so. Expected: the app's traffic has grown; the sampler reads it every half minute.

## 5. App actions (admin)
1. Open a row's Manage menu and stop the app. Expected: a confirmation, then the row shows stopped.
2. Start it again. Expected: the row reads running without a manual reload.
3. Back it up. Expected: a result the row reports.
4. Open a usage panel during an action. Expected: the refresh still runs.

## 6. Updates page (admin)
1. Open `/updates`. Expected: an Outpost row, a row per app installed from a release, and a line naming the rest.
2. On a dev build. Expected: a one-line note and no update button for Outpost.
3. Fetch `/updates/self`. Expected: 200 JSON.
4. As a non-admin. Expected: `/updates` and `/updates/self` refuse.

## 7. Account
1. Open `/account`. Expected: username, sign-ins and the password form.
2. Change the password with a wrong current one. Expected: an error, password unchanged.
3. As bob, Your details: change only the name, no password. Expected: "Saved your details."; the lede uses the new name.
4. Change the email with a wrong current password. Expected: the error under the Current password field, the typed email kept, nothing saved. With admin's email: "Someone else here already has that email." under the Email field, without naming them. "me@x, you@y" or a direction-override character: refused. With the right password and a new email: saved.
5. Admin's `/people`. Expected: bob's email reads "(set by them)", and his Edit form's hint says saving it confirms it for the tailnet, and his person page says the same; saving the form clears the mark on both. Before that save, an app bob opens gets an empty `X-Outpost-Email` and his account page says apps won't see it until an admin confirms it; after, the app gets it.
6. bob's Apps you can open. Expected: each app he can open, named as in the catalog and linked, with why ("Open to everyone here", "Through the family group", "Shared with you"); none he can't. The admin's page has no such list.

## 8. Not found and wrong method
1. Open an unknown path. Expected: the portal's "Nothing here" page with a link back.
2. GET `/apps`. Expected: 405 with "Use the buttons".

## 9. MCP through the portal (access tokens)
Needs a service with `mcp_path` that answers MCP: a small stub that echoes what it received, and sets a cookie, is enough. Drive it with curl; there's no page.
1. `outpost token create <user> --app <svc>`, then POST an `initialize` to `/mcp/<svc>` with `Authorization: Bearer`. Expected: 200 from the app, which saw its `mcp_path`, its own host (port included), the token's user, `aud` its own host, and no token, Outpost cookie, `Forwarded` or `X_Outpost_*` header.
2. Check the response headers. Expected: no `Set-Cookie` or `Location`; `Cache-Control: no-store`, `nosniff` and a sandbox CSP; `Mcp-Session-Id` passed through.
3. No token, a token scoped to another app, an unknown app and an app without `mcp_path`. Expected: the first a 401 with `WWW-Authenticate: Bearer` and no redirect; the other three the identical plain 401.
4. A user the app's `allow` refuses. Expected: 403. `/mcp/<svc>/x`: 404. A token on `/`: 401. `/.well-known/oauth-protected-resource`: plain 404.
5. GET `/mcp/<svc>` with `Accept: text/event-stream`. Expected: events arrive as the app sends them, not all at the end.

## 10. Logs view

1. `/logs`. Expect: filter form (source, app, level, stream, lines, status, user, since/until, text) and recent lines.
2. `?service=flaky`. Expect: app select shows flaky; flaky's crash/restart lines.
3. `?source=events`. Expect: Outpost activity feed renders.
4. `?source=access`. Expect: gateway access log (sign-ins, refusals) renders.
5. `?source=daemon`. Expect: daemon log renders.
6. `?since=garbage`. Expect: a readable error, not a 500.

## 11. Non-admin views

Precondition: `outpost user add bob --password-stdin` (the portal has no user admin).

1. bob's `/`. Expect: no places nav, no Manage menus (app list per access rules).
2-7. bob opens `/updates`, `/add`, `/secrets`, `/ai`, `/mail`, `/logs`. Expect: each refused (4xx or redirected away), no admin content.
8. bob's `/account`. Expect: password form.
9. bob changes his password. Expect: confirmation, still signed in. (Script changes it back.)
10. Mismatched new passwords. Expect: inline error.

## 12. Add an app (admin)

1. `/add`. Expect: repo field and Look it up.
2. Submit `not a repo at all`. Expect: inline error.
- Preview and install from `https://github.com/owner/repo`: **skip locally** (needs a real GitHub release).

## 13. Shared secrets (admin)

1. `/secrets`. Expect: Share a secret form.
2. Name `Bad Name`. Expect: inline error.
3. Add `review-key`. Expect: listed; the value never shown. (Restarts every app, since it's global.)
4. Click Remove…. Expect: confirm opens.
5. Confirm. Expect: gone from the list.

## 14. Mail (admin)

1. `/mail`. Expect: Gmail account form, How it works.
- Saving an account, Check now, app addresses and feeds: **skip locally** (needs a real Gmail account and app password).

## 15. AI models (admin)

1. `/ai`. Expect: model kinds and providers render.
- Saving a provider key and Test: **skip locally** (needs a real provider key or local Ollama).

## 16. OAuth consent

1. `/oauth/authorize` naming no funnelled MCP app. Expect: "Can't connect" message page.
- The consent screen itself (Allow / Don't allow): **skip locally**. It needs an app with `mcp_funnel` on a Tailscale Funnel listener and an https client metadata document.


## 17. Security keys
Drive it in Chrome with a CDP virtual authenticator (`WebAuthn.addVirtualAuthenticator`, ctap2, resident keys, user verification). Chrome picks among several virtual authenticators at random, so to add a second key set the first aside (save its credentials, remove it, add a fresh one, then restore it).
1. Admin's `/account` with no keys. Expected: a Security keys panel offering to add one, with a name and the current password.
2. Add a key with a wrong current password. Expected: an inline error in the panel; no key added, no browser prompt.
3. Add a key with the right password and touch it. Expected: the recovery codes page, shown once, with a way back to the account.
4. Back on `/account`. Expected: the key listed with its name and a Remove… confirm; "Add another key…" folded away.
5. Add the same key again. Expected: refused with "That key is already added to your account."; still one key.
6. Add a second key (a different authenticator). Expected: a notice; two keys listed.
7. Open a key's Remove… and confirm with a wrong password. Expected: an error inside the confirm; the key stays. With the right password the key is removed.
8. Sign out, then sign in with the password. Expected: `/login/key`, asking for a touch; the session isn't granted yet (`/` sends you back to sign-in).
9. Touch the key. Expected: signed in, on the catalog.
10. Sign out, sign in, open "Use a recovery code" on the key page and submit one of the codes. Expected: signed in.
11. Repeat with the same code. Expected: refused; not signed in.
12. `outpost user 2fa require bob`; bob signs in with his password. Expected: sent to `/account` to add a key; `/`, `/logs` and an app host all send him back there; `/account`, `/login` and sign out work.
13. bob adds a key, then tries to remove it. Expected: he reaches the catalog; removing his only key is refused while it's required.
14. `outpost user 2fa reset bob`. Expected: his keys are gone and his open session is ended (the next request lands on sign-in).

## 18. Theme and sizes (admin)
1. Admin opens `/theme`. Expected: the preset, "Light or dark" and "Sizes" choices, with the current ones checked; Sizes offers the theme's own (naming the preset's density), comfortable and compact. A non-admin gets no Theme page.
2. Pick graphite, leave Sizes as the theme's own, and press Use this theme. Expected: a notice; the portal redraws compact (smaller text, shorter controls) at 1280px, while at 390px on a touch device controls stay at least 44px tall.
3. Pick night with Sizes = compact. Expected: night's colours at compact sizes; `/.outpost/theme.css` on an app host serves `--op-density: compact`.
4. Use config.toml's theme. Expected: the pick and its density are forgotten; the page returns to the file's theme at its own density.
5. Walk home, account, logs and an app's page under night (comfortable) and graphite (compact). Expected: no clipped or overlapping text, no horizontal scroll at 390px, every text at least 12px (11px for the uppercase tag).
## 19. Event bus (admin)
Precondition: the bus is on (the default) and at least one `fakeservice` app declares `[bus] subscribes`. Check at 1280px and 390px.
1. Admin's places nav. Expected: an "Event bus" link; `/bus` marks it current.
2. `/bus`. Expected: a summary line (running, subscriptions, waiting, dead letters; a live tail open in another tab or `outpost bus tail` is not counted or listed as a subscription), then Dead letters, Subscriptions (one durable per declared subscription, with waiting and being-handled counts), Events, and folded "Send a test event" and Storage (`OUTPOST`, `OUTPOST_DLQ` with counts).
3. Publish a test event to `outpost.<app>.thing.happened` with data `{"n":1}`. Expected: redirect with "Published test event to the bus."; the event is listed under Events with its subject, `#seq` and data (the type shows only when it isn't the default `<subject>.v1`).
4. Publish with data `not json`. Expected: an inline error; the form keeps what was typed; nothing is published.
5. Publish to a subject outside `outpost.` (`foo.bar`) or with a wildcard (`outpost.x.>`). Expected: an inline error, nothing published.
6. Filter Events by subject `outpost.<app>.>` and by `q`. Expected: only matching events; `limit=9999` clamps to 500; a junk `limit` (only reachable by editing the URL) or a malformed subject (`foo bar`) answers 400, shows a readable error on the field, and lists nothing. The subject field keeps what was typed; the Events field is a number field, so the browser shows it empty rather than the junk value.
7. Tick "Tail live events" and publish another event (CLI: `outpost bus publish …`). Expected: it appears at the top without a reload.
8. Publish an event whose data holds `<img src=x onerror=alert(1)>`. Expected: shown as text in Events and in the live tail; no script runs.
9. Dead letters with an entry (a consumer that never acks past max_deliver). Expected: listed with subject, app, tries, time, short event id and payload; the owning subscription is marked with a link to them; Replay… opens a confirm, and replaying redirects with a notice naming the subject and short event id ("Replayed <subject> (event <id>) to every app subscribed to it.").
10. Non-admin (bob) opens `/bus` and POSTs to it. Expected: refused; no "Event bus" in his nav. `/.outpost/api/bus/streams` with bob's cookie: refused.
11. A cross-origin POST to `/bus`. Expected: refused.

## 20. People (admin)
Precondition: admin and bob exist (bob has a password). Check at 1280px and 390px.
1. Admin's places nav. Expected: a "People" link with its icon; `/people` marks it current.
2. `/people`. Expected: each name links to that person's page (flow 22); one row per person with a plain status (active, invited, invite expired, not set up, turned off), last sign-in, admin and groups; "Invite someone" sits above the list with an "Add someone…" toggle, open while the admin is the only person; the admin's own row offers "Change your password" (to `/account`), not a reset link.
3. Invite with a name only (`Jo Bloggs`, groups `family`). Expected: a panel with a ready-to-send message and the link (`/welcome?t=…`), each with a Copy button (shown by people.js), a Send button where the browser has a share sheet, and Done; Jo listed as invited with when the link stops working; the username made from the name (`jo.bloggs`).
4. Invite again with a username that exists. Expected: an inline error naming it; the form keeps what was typed; nobody added.
5. Open the link in another browser. Expected: the address becomes `/welcome` (token gone), "Welcome, Jo Bloggs", "You'll sign in as jo.bloggs" before the form, a password form with the 12-character rule stated up front, and "Show password" (shown by people.js), which switches both fields.
6. Submit a short or mismatched password. Expected: an inline error; the link still works.
7. Submit a good password. Expected: signed in, on the catalog; Jo's row reads "Last signed in today".
8. Open the same link again. Expected: "This link has stopped working", naming nobody, with a way to sign in.
9. An invited person's "New invite link…" opens a confirm saying the link sent before stops working. Bob's "Reset password…", then "Make a reset link". Expected: a `/reset?t=…` link; bob's old password still works until it's used. Using it: a new password, bob's other sessions end; with a security key, sent to sign in ("…and your security key") rather than signed in.
10. Bob's "Edit…": set an email. Expected: "Saved Bob's details."; an email another person has is refused inline.
11. As bob: `/people` refused (403), no People in his nav; a cross-origin POST to `/people` refused.
12. API: `GET /.outpost/api/people` with the admin's session works; `POST /.outpost/api/people/edit` with the session is 401, with an admin token for every app changes the name, with a scoped or non-admin token is 403; `POST …/invite` and `…/reset` are 403 with no link, whatever the token.
13. MCP: `POST /.outpost/mcp/people` `tools/list` with an admin token. Expected: `list_people`, `add_person`, `rename_person`; `add_person` adds someone with no link and no password; `admin` or `email` in arguments is refused.
14. Without mail set up: no "Email it" checkbox anywhere on the page. With mail set up (needs a Gmail account): the invite form has "Email the invite to them", ticked; the invite and reset confirms of someone with an email have "Email it to <address>", ticked. Ticked: the panel says "Emailed to <address>" and still shows the link; the message arrives from `+outpost`, signed with the portal's name. If sending fails: "It couldn't be emailed: …" and the link, to send another way.

## 21. Access tokens in the portal
Precondition: an admin and a user (bob) with a password; bob has a CLI token (`outpost token create bob --name backup-cron --app <app> --expires 90d`). Check at 1280px and 390px.
1. bob opens `/account#tokens`. Expected: an "Access tokens" panel listing backup-cron with its apps, when made, when it expires and "Never used"; no "Access tokens" link in his places nav.
2. Make a token (Make a token… when he already has one) with a name, one app, 7 days, and a wrong password. Expected: an inline error; the form stays open and keeps what was typed; no token is made.
3. The same with his password. Expected: a page titled "Your new access token" showing the `opat_` secret once (and nowhere else on the page); `Cache-Control: no-store`; Copy puts it on the clipboard.
4. Use it: `curl -H "Authorization: Bearer <secret>" http://<app>.<host>/up`. Expected: 200 for the app it was scoped to; 401 for another app.
5. I've saved it. Expected: a real page load (`/account?token=saved#tokens`) that no longer shows the secret; the token is listed as "Used in the last hour from <address>".
6. Rotate… on it, with his password. Expected: a new secret, a note saying when the replaced one stops working (a day on); the old secret still works until then.
7. Pick a token and Revoke the ones picked… then confirm. Expected: "1 token revoked."; it's gone from the list; anything using it gets 401.
8. bob opens `/tokens` and POSTs to it. Expected: refused (403); nothing revoked.
9. Admin opens `/tokens`. Expected: "Access tokens" current in the places nav; every user's tokens with the user's name; User and App filters narrow the list (a token for every app is kept by any app filter).
10. Admin picks one of bob's tokens and revokes it (behind the confirm). Expected: "1 token revoked."; the filter is kept; the feed records who revoked it.
11. A cross-origin POST to `/account` (action token-revoke) or `/tokens`. Expected: refused.

## 22. A person's page (admin)
Precondition: admin and bob exist (bob has a password, groups `family`, and is signed in in another browser). Check at 1280px and 390px.
1. `/people`: bob's name is a link. Expected: `/people/bob`, "Bob" as the heading, "Back to people", People current in the places nav; sections Access, Where they're signed in, Security keys, Password, Remove.
2. Groups: set `friends, book-club`, Save groups. Expected: "Saved Bob's groups." in Access; a bad group (`no/slashes`) is refused inline.
3. Make an admin… with a wrong password. Expected: "That isn't your current password." in Access; bob unchanged. With the right one: "Bob is now an admin."; Stop being an admin… undoes it.
4. Where they're signed in: bob's other browser listed, none marked "You're using this one"; Sign out on it. Expected: "That sign-in is over…"; bob's browser goes to sign-in on its next page.
5. Sign out everywhere…, then confirm. Expected: the notice names revoked tokens if bob had any; the admin stays signed in.
6. Require a key. Expected: the notice says what it means; Stop requiring a key undoes it after asking for your password. With `[gateway] require_2fa` on, the button isn't offered.
7. Set a password for them…: a mismatch is caught before it's sent (people.js); with the right admin password it works, and bob is signed out everywhere.
8. Turn off…, then confirm. Expected: "Bob is turned off…", bob's row on `/people` reads Turned off, bob can't sign in; Turn back on restores it.
9. Remove Bob… with a wrong typed name, then a wrong password: each refused inline, the confirm left open. With both right: back on `/people` with "Removed bob."; `/people/bob` is 404.
10. The admin's own page (`/people/admin`): "This is you", with a link to the account page; no Turn off, Remove, admin change, sign-ins, key reset or password. A POST of any of those is refused.
11. As bob: `/people/admin` refused (403); a cross-origin POST refused.

## 23. Forgot your password
1. Signed out, `/login`. Expected: "Forgot your password?" under the form, linking to `/forgot`.
2. Without mail: `/forgot`. Expected: "Ask <admins' names> to make you a link to choose a new one", no form, "Back to sign in".
3. With mail (needs a Gmail account): `/forgot`, enter bob's username, then his email in another case. Expected: both answer "If that matches someone here with an email address…" (via `/forgot?sent=1`); one email arrives (one per person per 15 minutes); its link opens "Choose a new password".
4. Enter a name nobody has. Expected: the same answer; nothing sent.
5. Ask seven times quickly. Expected: "Too many tries from here. Wait a minute, then try again." (429).
6. A cross-origin POST to `/forgot`. Expected: refused; nothing sent.

## 24. Who can open an app (admin)
Precondition: admin and bob exist; apps echo, flaky and span; bob has groups `family`. Check at 1280px and 390px.
1. Catalog, echo's Manage menu. Expected: "Who can open Echo" reading "everyone", Everyone chosen, bob and the family group offered unticked, the admin not offered; "Admins open every app either way."
2. Choose "Only some people and groups" with nothing ticked, Save. Expected: refused inline in that panel, "Tick at least one person or group, or choose everyone", with "Only some" still chosen; nothing changed. The ticks are hidden while Everyone is chosen.
3. Tick "The family group: Bob", Save. Expected: "Saved: only the family group can open Echo, besides admins."; the summary reads "the family group"; "Set here, over the manifest, which lets everyone open it." and "Use the manifest's setting…" appear; the feed records it.
4. As bob: echo still in the catalog and opens. Untick family and tick nobody but a new user: bob no longer sees echo, and its address gives "No access".
5. Use the manifest's setting…. Expected: a confirm, "Everyone who can sign in will be able to open Echo again.", then "Let everyone open Echo"; after it, "Back to the manifest: everyone who can sign in can open Echo."
6. `/people/bob`. Expected: "Apps they can open" listing each with why (open to everyone, shared with them by name, through the family group) and a Change link that opens that app's panel.
7. With echo set to family only: Invite someone shows "Apps they can open" with Echo under Admin (apps open to everyone not listed; ticking Admin hides them). Invite Jo with Echo ticked. Expected: "Jo can open Echo, and every app open to everyone here." in the link panel; echo's list now has jo. With groups `family` typed as well, no name is added.
8. CLI: `outpost access echo` says who and where it's set; `--allow bob`, `--everyone`, `--reset` each work; `--allow` and `--everyone` together refused.
9. As bob: a POST of `access-save` refused (403); a cross-origin POST refused.
