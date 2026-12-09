# Design: managing people from the portal

Status: being built. PRs 1 (#202), 2 (#203), 4 (#211, #217) and 5 (#218, #219, #222) merged; PR 6 (emailed links and "Forgot your password?") written; PR 7 (who can open which app) written.
Branch: `feat/user-management`
Date: 2026-12-03

## Summary

Outpost can already hold several people, but you have to be at a terminal to
manage them. `internal/auth` has users, groups, admins, disabling,
sessions, security keys (WebAuthn, passkeys included), recovery codes,
per-user and global "require a key", and tailnet login links. The CLI and the
TUI reach all of it over IPC. The portal has `/setup` for the first admin and
`/account`, where you can change your own password, end sign-ins and manage
your own keys. **There's no admin page for people**, and getting someone
started takes an admin who picks a password and passes it to them somehow.

This change makes the portal the normal place to manage people, and makes
joining and recovering possible without a terminal or a technical helper:

1. **A People page** for admins: list, invite, edit, disable, remove, groups,
   admin, sign out everywhere, reset a lost key.
2. **Invite links** in place of admin-chosen passwords.
3. **Reset links**, made by an admin or, when mail is set up, asked for from
   the login page.
4. **A welcome flow** that sets a password and offers a passkey in one
   sitting.
5. **Profile editing** on `/account` (name and email).
6. **Who can open which app**, editable from the portal, the same way
   internet access already is.
7. **TOTP as an optional second factor.** This one needs a decision; see
   open questions.

## What exists, and what's missing

| Area | Today | Gap |
|---|---|---|
| Create, remove, disable, admin, groups | `auth.Store` + CLI + TUI | No web UI |
| Getting a new person in | Admin sets a password (`user add`) or `--no-password` | No invite. The password goes out of band |
| Forgotten password | Admin runs `outpost user passwd` | No reset link, no self-service |
| Second factor | Security keys and passkeys, 10 recovery codes, `2fa reset`, `2fa require` | No TOTP. Reset only from the CLI or TUI |
| Profile | Set at `user add` | Nobody can change it afterwards, from anywhere |
| App access | Manifest `allow` (usernames and groups) | You edit TOML to give someone an app. Nothing shows a person's reachable apps |
| Sign-ins | Own sign-ins on `/account`. `user sessions` / `logout` in the CLI | Admins can't see or end other people's sign-ins in the web UI |
| Audit | Activity feed has sign-in events | No events for changes to people |
| Mail | A Gmail account that apps send through, each from its own plus address (`mail.Service.Send` is per app) | Outpost has no sender of its own |

Things already in place that this builds on, rather than rebuilding:

- `SetPassword` already ends every session and token (`endUserAccess`), so a
  reset by link gets the same guarantee for free.
- `AddUser` with no password already makes a user who can't sign in yet.
  That is what an invited user is.
- `guardLastAdmin` already refuses to remove, disable or demote the last
  admin.
- `recheck` already re-asks for the password under the sign-in throttle. It
  covers dangerous admin actions too.
- The portal's Internet access settings already override the manifest
  (`FromPortal`, `MCPFromPortal`). App access can follow the same pattern.

## Design

### One-time links (`internal/auth`)

Invites and resets are the same mechanism with different purposes.

```sql
CREATE TABLE IF NOT EXISTS user_links (
    id          INTEGER PRIMARY KEY AUTOINCREMENT, -- never reused, like tokens
    token_hash  TEXT NOT NULL UNIQUE,
    user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose     TEXT NOT NULL,            -- 'invite' | 'reset'
    created_by  TEXT NOT NULL DEFAULT '', -- username, or '' for self-service
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    UNIQUE (user_id, purpose)
);
```

- The token is random and only its hash is stored, as with sessions. The
  token reaches the user only inside a link.
- Invite links last 7 days, reset links 1 hour. Using a link deletes it.
  Making a new link for a user and purpose deletes the older one, so there is
  never more than one live link to worry about.
- Removing the user takes their links with them (`CASCADE`). Disabling the
  user deletes their links, and a link whose user is turned off refuses.
- A user is shown as **invited** when they have no password hash and haven't
  signed in. `ListUsers` reports this and the invite's expiry, so the People
  page can say "Invited, link expires Friday" or "Invite expired, send a new
  one".
- New table, no column changes, so the migration is just
  `CREATE TABLE IF NOT EXISTS`. `schemaVersion` stays put, as the earlier
  additions did.

New methods: `CreateLink(username, purpose, by) (token, expires, err)`,
`LookupLink(token, purpose) (Link, err)` (read-only, so the page can greet
the user by name), `UseLink(token, purpose, newPassword) (User, err)` (one
transaction: check, `SetPassword`'s work, delete). Also `SetProfile(username,
display, email)`.

Using a reset link **doesn't skip the second factor.** It only sets the
password. Someone with a security key still needs it at their next sign-in.
Someone who has lost both their password and their key needs an admin to
reset their key as well. That's deliberate: a reset link sent to an email
inbox mustn't be enough to take over an account protected by a key.

### Delivering a link

Three ways, in order of how likely each is to be available:

1. **Copy or QR code**, always. The admin sees the link, a QR code, and a
   "Copy message" button with ready-written text ("Scott has invited you to
   Outpost. Open this link to choose a password: …"). That covers "I'll text
   it to Mum", which needs no mail setup at all.
2. **Email**, when `[mail]` is set up and the user has an email address. The
   mail package gains an internal sender (`Service.SendSystem`) from its own
   `+outpost` address. It isn't a service, so it doesn't go through
   `canSend`, and apps can't reach it.
3. **CLI**: `outpost user invite <name>` and `outpost user reset <name>`
   print the link, for scripts and for admins who live in the terminal.

Links are built on the portal's `public_url`. If the portal can only be
reached on the tailnet, the invite page says so in plain words: the person
also needs to be on the tailnet, and here's how to share the machine with
them. Otherwise the link opens nothing and they think Outpost is broken.

### The welcome and reset pages (`internal/gateway`)

`/welcome?t=…` and `/reset?t=…` render before sign-in. The token comes off
the URL into a short-lived cookie on first load, with a redirect to the
bare path, so it doesn't stay in history, `Referer` or request logs. Then:

- "Hi Alex. Choose a password." One field with a show/hide toggle and the
  rule stated up front (12 characters minimum; a short sentence works well),
  not a failed submit that only then explains it.
- After that, "Want to sign in with your fingerprint or face next time?"
  offers a passkey through the existing `keysBegin` ceremony. Skippable,
  unless `require_2fa` applies, in which case `enrolGate` already insists.
- Then straight into the catalog, signed in. The person never sees `/login`
  on day one.

Both pages share the login throttle on token guesses. Every bad token, used
token or expired token gets the same reply: "This link has expired or has
already been used. Ask Scott for a new one." That names the admin who made
the link, so the person knows who to ask.

### Forgot password (only with mail)

`/login` shows "Forgot your password?" only when mail can send. It asks for a
username or email and always answers "If that matches an account with an
email address, we've sent a link." That way the form can't be used to find
out which accounts exist. It's throttled by IP and by target, and sends at
most one link per user per 15 minutes. Without mail the link says "Ask your
Outpost admin to send you a new sign-in link" and names the admins, because
for a household that's the real answer.

### The People page (`/people`, admins only)

Called People, not Users. Non-admins get a 404, like the other admin pages.

The list has one row per person: name, username, status chip (Active ·
Invited · Invite expired · Can't sign in · Needs a security key), admin
badge, groups, last signed in, and the number of apps they can open.

Actions:

| Action | Notes |
|---|---|
| Invite someone | Name, username (suggested from the name), optional email, admin yes/no, apps or groups they get. Shows the link, QR code and copy message, and sends email if possible |
| Send a new invite or reset link | Same output |
| Set a password for them | Behind a disclosure. For the person sitting next to you. Not the default |
| Edit name, email, groups | `SetProfile`, `UpdateGroups` |
| Make or stop being admin | Asks for your password again (`recheck`). Last-admin guard |
| Turn off or on | Turning off ends access now (existing `SetDisabled`) |
| Sign out everywhere | Existing `RevokeUserSessions` plus tokens |
| Reset security keys | `ResetSecondFactor`. Asks for your password again and says what it removes |
| Require a security key | `SetRequire2FA` |
| Remove | Asks for your password again and asks you to type the username. Last-admin guard |

Each person's detail view also lists their sign-ins (device, place, when) and
connected clients (OAuth grants), each with its own end button, through the
same store calls `/account` uses.

Every action writes an activity-feed event ("Scott invited alex", "Scott
reset alex's security keys") with the admin's name. All forms POST with the
existing CSRF check. Nothing changes state on GET.

### Your own account (`/account`)

- Edit display name and email. Changing the email asks for your password
  again, because the email is where reset links go.
- A read-only "Apps you can open" list, so people can see what's open to
  them.

### Who can open which app

Today `allow` lives only in the manifest. This adds a portal override with
the same mechanics as the Internet access override. A per-app "Who can open
this" section in each app's Manage menu offers "Everyone" or a pick-list of
people and groups. It's stored where the funnel overrides are, flagged
`AllowFromPortal`, with "Go back to the manifest's setting" offered. The
People page's invite form writes the same override when you tick apps.

The owner agreed (resolved question 2). It means the manifest is no longer
the only source of `allow`, as `FromPortal` already is for internet access.

### TOTP (optional, needs a decision)

Passkeys are the easier second factor for most people now: phones and
laptops sync them, and enrolling is one tap. TOTP is what people already
know from banking apps, and it works when someone's passkey setup doesn't.
If wanted, it'd be a `totp_secrets` table (an encrypted seed, the last used
step to stop replays), enrolment by QR code on `/account`, and the existing
second-factor page offering "Use a code from your authenticator app". Recovery
codes already cover losing it. If we don't want it, the welcome flow's
passkey prompt has to be good enough on its own.

### Interfaces and parity

New IPC commands: `user.invite`, `user.reset-link`, `user.edit`. CLI:
`outpost user invite <name> [--email E] [--admin] [--group G]... [--send]`,
`outpost user reset <name> [--send]`, `outpost user edit <name>
[--display-name N] [--email E]`. The TUI gets matching actions:
`tui_parity_test` expects every IPC command to have a TUI entry. The gateway
calls `auth.Store` directly for page work, as `/account` does today.

## Security notes

- Link tokens: at least 32 random bytes, stored hashed, single use,
  purpose-bound, short-lived, gone when the user is removed, refused when
  disabled.
- A reset never skips a second factor, and always ends existing sessions and
  tokens (it reuses `SetPassword`'s transaction).
- Self-service reset answers the same whether or not the account exists, and
  is throttled and rate-limited per target.
- Admin actions that take over or remove an account re-check the admin's
  password.
- The welcome and reset pages come after the identity-header strip like
  everything else, and set no identity until the password is set.
- Email bodies hold the link and the admin's display name, never the
  username and password together.

## Delivery: one logical change per PR

1. **auth: one-time links and profile edits.** The `user_links` table,
   `CreateLink` / `LookupLink` / `UseLink`, invited status in `ListUsers`,
   `SetProfile`. Store tests: expiry, single use, replacement, removal
   cascade, disabled refusal, second factor kept.
2. **ipc/cli/tui: invite, reset-link, edit.** Links printed. Parity entries.
3. **gateway: welcome and reset pages.** Token-to-cookie handoff, set
   password, optional passkey, sign-in, throttle, uniform errors.
4. **gateway: the People page.** List, invite (copy, QR), edit, admin, turn
   off, remove, reset keys, sign-ins, activity events, re-check.
5. **gateway: profile on /account** and "Apps you can open".
6. **mail: Outpost's own sender.** Invite and reset email, and "Forgot
   password" on `/login` when mail is set up.
7. **Who can open which app, from the portal.** Needs sign-off first.
8. **TOTP.** Only if wanted.
9. **e2e:** invite, accept, sign in, reset, sign in again, in `e2e/`.

PRs 1–5 are a working system without mail. 6–8 are independent of each other.

## Resolved questions

Answered by the owner on 2026-12-03: yes to all four.

1. **Admin web UI:** a People page is fine. `spec.md` is the owner's to
   update.
2. **App access from the portal** (PR 7): the portal may override `allow`,
   as it does funnel and public paths.
3. **TOTP** (PR 8): build it.
4. **Link lifetimes:** 7 days for invites and 1 hour for resets.
   **Self-service reset:** on whenever mail can send.

## Changes during implementation

- **PR 1:** `SetProfile` refuses an email another user already has, matched
  case-insensitively and ignoring surrounding spaces. Reset emails go to it,
  and `UserForTailnetLogin` matches users by it. An older database that
  already holds a shared email keeps it.
- **PR 1:** `endUserAccess` now deletes the user's links too. A link sets a
  password without the old one, so every path that shuts someone out (a
  password change, turning them off, `logout`, a second-factor reset) has to
  take it.
- **PR 1:** an expired invite stays in `user_links` until it's replaced or
  used. That's bounded at one per user and purpose, and it lets the People
  page say "invite expired" instead of nothing.
- **For PR 5:** letting people edit their own email needs more than the
  uniqueness check. An unlinked tailnet login matches the one user whose
  email it is, so someone who sets their email to another person's
  Tailscale login gets matched to that person's tailnet devices. Either a
  self-service email change shouldn't count for tailnet matching, or it
  needs an admin's say-so.
- **PR 5: a self-set email doesn't match a tailnet login** until an admin
  saves it, as the owner chose on 2026-12-07. `users.email_self` marks it;
  `UserForTailnetLogin`'s email fallback skips it; the People page marks it
  "set by them", and saving their Edit form vouches for it. Renaming someone
  from the CLI, API or MCP without giving an email (`SetDisplayName`) leaves
  the mark alone. Changing your own email asks for your password; your name
  doesn't. "Email taken" on `/account` doesn't say who has it. An admin's
  own save on `/account` vouches for their email, as the owner chose in the
  #218 review. Nor do apps get a self-set email (`appEmail`): it's left out
  of `X-Outpost-Email` and the identity token's `email` until an admin
  confirms it, so an app that links accounts by email can't be claimed by
  typing someone's address.
- **PR 6: links are emailed by choice, not instead of being shown.** The
  invite form and the invite and reset confirms on the People page have an
  "Email it" box, ticked when mail is set up and the person has an email;
  `--send` does it from the CLI. The link still shows, since it's made by
  then and can't be shown again, so a failed send says why and the admin
  sends it another way. Mail comes from `+outpost` (`mail.SendSystem`, which
  apps can't reach), signed with the portal's name, with answers going to
  the admin when Outpost has a confirmed email for them.
- **PR 6: "Forgot your password?"** is always on `/login`. Without mail
  `/forgot` names the admins to ask. With it, the form takes a username or
  email and always answers the same, after redirecting, and the link is made
  and sent in the background, so neither the words nor the time taken say
  whether anyone matched; the lookup itself is in the background too, since
  a name that matches takes different queries from one that doesn't. Only
  someone with a password and an email an admin set or confirmed, not
  turned off, is sent one: a self-set email gets nothing until an admin
  saves it, the rule apps follow since #222. At most one per person per 15
  minutes (kept in memory, so a restart forgets it), and every request
  counts against the address under a throttle of its own, taken the way
  sign-in takes it so a burst can't slip through together. A live reset
  link an admin made, at the portal or the CLI, is never replaced by one
  the form makes (`auth.AskReset`). Outpost's own mail has its own
  100-a-day limit, apart from every app's, and what the form asks for has
  20 a day of its own, apart from that, so the form can't use up the
  admins' invites and resets.
- **PR 6 leaves out** a "send" choice in the TUI's invite and reset actions,
  and a QR code, as PR 4 did.
- **PR 5: "Apps you can open"** says why each app is open to you (everyone,
  a group, by name), and isn't shown to admins, who open every app.
- **PR 2 took in the plan's PRs 3 and 4 in part,** at the owner's asking
  for the CLI, TUI, web UI, HTTP API and MCP at once. A link made anywhere
  has to open something, so the welcome and reset pages came with it. The
  People page has the list, invites, reset links and editing; turning people
  off, removing them, admin, groups, sign-ins and key resets on it are still
  PR 4.
- **PR 2: people get their own MCP server,** `/.outpost/mcp/people`, rather
  than tools on `/.outpost/mcp`. That server returns the apps' own log output,
  which anyone who can make an app log a line can write, and account tools
  next to it would be one prompt injection away. On its own, connecting it is
  a separate choice.
- **PR 4: each person has their own page,** `/people/<username>`, rather
  than every action on the list's rows. Turning off, removing, admin rights,
  key resets and setting a password are what shut someone out or take over
  an account, and a page away from the list they're a deliberate visit rather
  than a slip on a long page. The list keeps invites, reset links and edits.
  Your own page leaves out what would shut you out (another admin can) and
  sends you to `/account` for your own password, keys and sign-ins.
- **PR 4 leaves out** the invite link's QR code (it needs a dependency), the
  list's "number of apps they can open" (it comes with PR 7's access
  overrides), and a person's connected clients, which their access tokens
  count covers for now and `outpost token clients` lists.
- **PR 2: MCP never hands out a credential.** `add_person` adds someone with
  no link; a person sends the invite. There's no reset tool, no admin flag, and
  `rename_person` changes only the name, because an email is where reset mail
  will go (PR 6). Arguments a tool doesn't take are refused, not ignored, so a
  model that sends `admin` hears no.
- **PR 2: the HTTP API lists and edits, and makes no link.** The admin
  token an assistant needs for the people MCP server works on the API too,
  so an assistant with an HTTP tool could have asked it for an invite or
  reset link. Links come from the People page, the dashboard, or the CLI
  over the local socket. Edits take an admin's token for every app, on POST
  only; a session reads but can't change anything.
- **The HTTP API changes no email (review of 2026-12-05).** It first could,
  which gave the token above the power the MCP tools withhold: an unlinked
  tailnet login matches a person by email, so setting one would let that
  login through the tailnet's tcp forwards with no invite. `edit` with an
  `email` answers 403; emails change on the People page, the dashboard or
  the CLI.
- **PR 2: the link pages throttle by their own key,** `link-ip:`, not
  sign-in's, so a dead link opened twice doesn't slow that address's
  sign-ins.
- **PR 2: `NoteSignIn`** records a sign-in made without `Authenticate`: by a
  link, and by the setup link, which until now left the first admin showing
  "hasn't signed in yet".
- **PR 7: ticking nobody is refused,** in the Manage menu, the CLI and over
  the socket, because an empty `allow` means everyone. Over the socket,
  everyone has to be said (`Everyone`), so a list emptied by mistake can't
  open an app to all. Admins aren't offered: they open every app either way.
  An entry naming nobody here yet stays ticked, so saving keeps it.
- **PR 7: the invite form offers only apps not open to everyone.** Adding a
  name to an app open to everyone would shut everyone else out. An admin's
  invite adds nobody, nor does one whose groups already open the app. Each
  grant is recorded in the activity feed.
- **PR 7: an invite's grant replaces the manifest's list, as every override
  does** (owner's call, review of 2026-12-09). Ticking an app whose `allow`
  comes from its manifest copies that list into a portal setting with the
  new name added, so later edits to the manifest's `allow` don't reach that
  app until someone goes back to the manifest's setting. The panel says
  "Set here, over the manifest". An add-only override was considered and
  left out: it would need its own table and rules for showing and resetting.
- **PR 7 puts "apps they can open" on each person's page,** hidden apps
  included and with the reason, rather than as a count on the People list.
  A removed person's name stays in a portal-set list, as it would in a
  manifest's, shown ticked as "nobody here by that name yet" until someone
  unticks it.
