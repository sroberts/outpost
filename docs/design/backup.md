# Backup and restore: decisions to make

Status: **proposal, for the owner to decide** (#109). Nothing here is built.
Once the decisions below are made, they go into `spec.md` §10 and §14, which
are the owner's to edit, and each part becomes its own issue.

## In short

Backups today cover each app's `storage` directory and nothing else, and
nothing removes old ones. On the Mac mini this repository runs on:

- `~/.outpost/backups` holds **7.1 GB** of archives for **927 MB** of app
  data. yarr has 23 archives and domestique has 20 at 121 MB each.
- **No backup schedule is installed.** Every archive was made by
  `outpost update` before an upgrade, so how recent an app's backup is
  depends on when it last had a release.
- The daemon's own data, which nothing can rebuild, isn't in any backup.
  The exception is two copies of `auth.db`, made before the last two
  `outpost update --self` runs.

The recommendations, in order of value:

1. **Keep fewer old archives.** Add a retention rule and prune after each
   backup.
2. **Back up the daemon's own data**: `auth.db`, `secrets.db` with
   `secrets.key`, the other databases, `config.toml` and the manifests.
3. **Write a small metadata file next to each archive**, and check archives
   after writing them, so a restore can tell a good archive from a damaged
   or mismatched one.
4. **Keep the operating system's scheduler** for scheduled backups, which
   settles §14.2, and give each app's last backup time somewhere it can be
   seen.
5. **Write down the disaster-recovery path**: Outpost restored onto a new
   machine.

Off-machine copies and encryption are left to existing tools (restic, Time
Machine, rsync) for now. The reasons are under 5 and 6.

## Decisions, at a glance

| # | Question | Recommendation |
|---|---|---|
| 1 | What a full backup holds | Every app's storage, plus the daemon's data that can't be rebuilt. Not `state.db`, logs, binaries, the event bus or Tailscale state |
| 2 | How to get a consistent copy | Apps: stop, archive, start, as now. Daemon databases: `VACUUM INTO` while running. Still no hooks |
| 3 | Format | Keep tar.gz. Add a `<timestamp>.json` beside each archive |
| 4 | Retention | Keep the newest 7, plus 1 a week for 4 weeks and 1 a month for 6 months, set in `config.toml`. Prune after each backup |
| 5 | Destinations | Local only, with a configurable directory. Off-machine copies are a job for restic or Time Machine |
| 6 | Encryption | None built in for now. Revisit if Outpost ever sends data off the machine itself |
| 7 | Scheduling (§14.2) | launchd or systemd, as built. No scheduler in the daemon, and none from Hermes |
| 8 | Restore | One app (exists), the daemon's data (new), and a written process for a new machine |
| 9 | Verification | Read every archive back after writing it. `restore --to <dir>` to test one without touching the app. Failures go in the activity feed |
| 10 | Interfaces | CLI first. The portal and TUI show the last backup and can start one, but don't restore |

The rest of this doc gives the reasons for each.

## What's stored today, and what a backup covers

Under `~/.outpost` (`docs/operations.md` has the layout):

| Path | What it is | Can it be rebuilt? | Backed up today |
|---|---|---|---|
| `data/<app>/` | Each app's `storage` | No | Yes, by `outpost backup` |
| `auth.db` | Users, password hashes, sessions, signing keys, access tokens, security keys | No | Only the two copies `update --self` keeps |
| `secrets.db` + `secrets.key` | Sealed secrets, and the key that opens them. Each is useless without the other | No | No |
| `exposure.db` | Public paths and Funnel set from the portal, over the manifests | No: apps fall back to their manifests | No |
| `ai.db` | Model choices and apps' AI tokens | Partly: models fall back to `config.toml`, and apps get new tokens | No |
| `push.db` | Devices' push subscriptions and the VAPID key | No: everyone would have to turn notifications on again | No |
| `mail.db` | Mail settings and grants | No | No |
| `portal-theme.json` | The portal's theme | No (small) | No |
| `config.toml`, `services/*.toml` | Configuration and manifests | No, but often kept elsewhere by the operator | No |
| `state.db` | Observed state (cache) | Yes, from the manifests (`TestStateRecovery_…`) | No, deliberately |
| `bin/` (727 MB) | Installed app binaries | Mostly: each manifest names its `source` and `release` | No |
| `bus/jetstream/` | Events of the last 7 days, and the dead-letter queue | No, but it's short-lived | No |
| `bus/keys.json` | The bus's operator key | Yes: apps' credentials are minted again at every start (`internal/bus/auth.go`) | No |
| `tsnet/<node>/` | Each Tailscale node's identity and certificates | Yes, by joining the tailnet again | No |
| `logs/` (159 MB) | Logs | No, and not needed | No |

The issue says `auth.db` isn't covered. That is still true of
`outpost backup`, but since then the daemon has gained five more databases
that are just as hard to replace. The worst one to lose is `secrets.db`
without `secrets.key`, or the other way round: either alone recovers
nothing.

## 1. Scope

**Recommendation.** "Full backup" (`outpost backup`, no app named) means:

- every app's storage, as now, one archive per app; and
- **one archive of the daemon's data**, `backups/_outpost/<timestamp>.tar.gz`,
  holding a copy of `auth.db`, `secrets.db`, `exposure.db`, `ai.db`,
  `push.db` and `mail.db`, plus `secrets.key`, `portal-theme.json`,
  `config.toml` and `services/`. It's small: under 1 MB here.

Left out on purpose:

- **`state.db`**: it's a cache, and the CLAUDE.md invariant that it must
  never be authoritative stays. One thing is lost with it: which apps were
  stopped with `outpost stop` come back up after a restore. That is worth
  saying in the restore output rather than worth backing up.
- **`bin/`**: 727 MB, and every manifest here names its `source` and
  `release`, so `outpost update` can fetch it again. The metadata file (3)
  records each binary's checksum. A binary with no `source`, such as a local
  build, is named in the restore output as something to copy by hand.
- **The event bus**: seven days of events that apps have mostly consumed
  already. Restoring it would replay them out of order with the restored
  app data. Losing the dead-letter queue is the real cost, and it's an
  acceptable one.
- **Tailscale state.** A node's identity is a credential. If two machines
  hold the same one, they fight over it. After a restore onto a new machine,
  the nodes join the tailnet again with the auth key (see 8).
- **Logs.**

`_outpost` needs to become a reserved app name, as `_portal` is
(`internal/manifest/manifest.go`), so an app can't be called that.

**Decision needed:** whether `config.toml` belongs in the archive. It can
hold the Tailscale auth key (`internal/config/config.go`). Including it makes
a restore complete. Leaving it out keeps a reusable credential out of
archives. **Recommendation: include it, with the auth key removed**, and
have the restore say to set the key again (or set `TS_AUTHKEY`).

## 2. Consistency

**Apps: keep stop, archive, start.** It works for every app without knowing
what's inside: SQLite, flat files, anything. The service contract already
promises it (`outpost-service-spec.md`, "Backups"). It costs a few seconds
of downtime for each app, once a night. Snapshotting a running app would
need every app's cooperation, and none has asked for it.

**Daemon databases: `VACUUM INTO` while running.** The daemon can't stop
itself to copy its own databases, and doesn't need to: `auth.Snapshot`
(`internal/auth/snapshot.go`) already does this safely for `auth.db`,
writing an owner-only file. The same function, generalised, covers the
other five.

**Hooks: still no.** §10 said to add pre-backup and post-restore hooks
"when a specific service needs" them. None has so far. Leave them out until
one does.

## 3. Format and metadata

Keep tar.gz: it can be opened with standard tools, which matters most on
the day something has gone wrong. Beside each archive, write
`<timestamp>.json`:

```json
{
  "outpost": "v0.9.29",
  "service": "yarr",
  "release": "v2.97s",
  "source": "sroberts/yarr",
  "binary_sha256": "…",
  "manifest_sha256": "…",
  "archive_sha256": "…",
  "size": 121053804,
  "files": 412,
  "created": "2026-12-22T14:17:48Z"
}
```

A restore uses it to:

- **refuse a damaged archive**: the checksum doesn't match;
- **warn about a mismatch**, such as an archive made by a newer release of
  the app than the one installed now. That release may have migrated the
  data in a way the older one can't read. The restore asks before going
  ahead.

A sidecar file, rather than an entry inside the archive, keeps the archive
exactly the app's storage, as it is now. Archives made before this have no
sidecar and still restore, with a note saying they couldn't be checked.

## 4. Retention

This is the most urgent part: as things stand, the disk fills up.

**Recommendation:** grandfather-father-son, set per installation, with
defaults:

```toml
[backup]
keep_last    = 7   # the newest 7, whatever their age
keep_weekly  = 4   # then the newest of each of the last 4 weeks
keep_monthly = 6   # then the newest of each of the last 6 months
```

Rules:

- Prune **after a backup succeeds**, and only that app's archives.
- Never remove the archive just made, and never leave an app with none.
- Remove an archive's sidecar file with it, and only files Outpost named.
  The existing auth snapshot pruning works the same way
  (`pruneAuthSnapshots`).
- **Daemon archives keep less: 7, with no weekly or monthly copies.** Each
  one holds password hashes and keys as they were, including ones since
  changed or revoked. That's why `update --self` keeps only two copies of
  `auth.db`. Those two copies become daemon archives and follow this rule.

**Decision needed: the first prune on an existing install.** On this
machine, the defaults would delete roughly 6 GB the first time they run.
Deleting backups automatically after an upgrade is the kind of surprise
that should be someone's choice.

**Recommendation:** retention is on by default for new installs. An
existing install with no `[backup]` section prunes nothing until either:

- `outpost backup --prune` is run once (`--dry-run` lists what would go);
  or
- a `[backup]` section is added to `config.toml`.

Until then, `outpost status` notes how much space the backups take up.

## 5. Destinations

**Recommendation: local only, to a directory that can be changed.**

```toml
[backup]
dir = "/Volumes/Backup/outpost"   # default: ~/.outpost/backups
```

That covers an external disk or a mounted NAS. For off-machine copies,
point restic, Borg, rsync or Time Machine at that directory. They already
handle encryption, deduplication, remote storage and their own retention,
and better than Outpost would. Building S3 or "copy to another tailnet
node" into Outpost means credentials, retries and partial uploads, all to
reproduce those tools. The pure Go rule doesn't prevent it, but nothing
calls for it yet.

`docs/operations.md` should give one worked example. restic is the best
fit: it encrypts, it's one static binary, and it works with a schedule from
launchd or systemd.

## 6. Encryption at rest

Archives on the same machine sit in a directory only the owner can read
(0700, files 0600), the same protection as the live data beside them.
Encrypting them there protects nothing the live files don't already expose.

The daemon archive puts `secrets.key` next to `secrets.db`, which undoes
the separation the secrets store relies on (`internal/secrets/store.go`).
On the same machine that's no worse than the live files. Off the machine,
it's the reason those copies must be encrypted, which is restic's job
under 5. The restic example in `docs/operations.md` should say so in so
many words.

**Recommendation:** no encryption built into Outpost for now. If Outpost
ever sends archives off the machine itself, encrypt them with age
(`filippo.io/age`, pure Go) to a key the operator holds, and decide then
how that key is recovered.

## 7. Scheduling (settles §14.2)

**Recommendation: launchd and systemd, as built**
(`outpost backup --schedule`, `internal/autostart`). They're already built
and tested on both platforms, they run on schedule, and they catch up after
the machine sleeps. A scheduler inside the daemon would duplicate them.
Hermes would make backups depend on another program being installed and
running.

Two changes:

- **`outpost install` offers to set up a daily backup.** None is installed
  on this machine, and it's the kind of thing nobody comes back to set up.
- **The last backup is visible** (see 9 and 10), so a schedule that stopped
  working doesn't go unnoticed.

## 8. Restore

**One app (exists).** `outpost restore <app> [timestamp]`, unchanged, except
that it checks the sidecar file (3) first.

**The daemon's data (new).** `outpost restore --outpost [timestamp]`:

- It refuses while the daemon runs, because the databases are open.
- It moves the current files aside to
  `backups/_outpost/replaced-<timestamp>/` before writing anything, as an
  app's restore already does.
- It then says plainly what goes back in time:
  - sessions and access tokens made since are gone;
  - users and passwords go back to how they were;
  - secrets rotated since go back to the old values, which may be revoked
    upstream;
  - push subscriptions made since are gone.

**A new machine (disaster recovery).** A written process in
`docs/operations.md`, using only the commands above:

1. Install Outpost. Copy the backup directory across, or point
   `[backup] dir` at it.
2. Run `outpost restore --outpost`. That brings back the configuration,
   manifests, users, secrets and the portal's settings.
3. Set the Tailscale auth key again.
4. Remove the old machine's devices in the Tailscale admin console
   **first**. Otherwise the new nodes find their names taken and Tailscale
   renames them, to `yarr-1` for example. The gateway follows the name a
   node reports (CLAUDE.md, "With the gateway on…"), so this still works,
   but every bookmark and app setting that uses the old address would break.
5. `outpost update --all` fetches each app's binary from its `source` and
   `release`. Any binary without a source was listed by step 2 and has to
   be copied by hand.
6. `outpost restore --all` restores each app's newest archive. This is a new
   shortcut for running `restore <app>` once per app.
7. `outpost apply`, then `outpost list`.

Sessions survive as long as the portal's address hasn't changed, because
they're stored in `auth.db`.

## 9. Verification

- **After writing an archive**, read it back in full (gzip and tar), and
  record its checksum and file count in the sidecar file. A backup that
  can't be read back fails then and there.
- **`outpost backup --verify [app]`** re-reads archives against their
  sidecars, to catch disk damage. It's cheap enough to run weekly from the
  same scheduled job.
- **`outpost restore <app> --to <dir>`** extracts into an empty directory
  without stopping or touching the app, as a test restore, or to fetch one
  file back.
- **Failures** go in the activity feed (`EventBackup` exists in
  `internal/state`) and the daemon log. The catalog shows a warning on an
  app whose last backup is older than twice the schedule's interval, or
  that has never been backed up while a schedule is installed.

## 10. Interfaces

Everything goes through the daemon's API, as always. The one exception is
`restore --outpost`, which has to run while the daemon is stopped, as
`update --self` does its swap.

- **CLI:** everything above.
- **Portal:** an admin can see each app's last backup and its size, and back
  one up now. The catalog's Manage menu already has Back up
  (`internal/gateway/actions.go`). **No restore from the portal for now**:
  it destroys data, it's rare, and a phone isn't the place for it.
- **TUI:** the last backup on each app's detail screen.

## Build order

Each step is its own issue and PR, in this order, because each makes the
next safer:

1. **Retention and `backup --prune [--dry-run]`.** Frees the disk, and
   needs nothing else.
2. **Sidecar files and checking after write**, plus `backup --verify`.
3. **The daemon archive** (`_outpost`): `VACUUM INTO` for each database,
   the reserved name, the config with the auth key removed, and
   `restore --outpost`.
4. **`restore --to`** and **`restore --all`**.
5. **Last-backup visibility** in status, the portal and the TUI, and the
   schedule offer in `outpost install`.
6. **Docs**: the disaster-recovery process and the restic example in
   `docs/operations.md`.

#104 (the key-value store) then adds `kv.db` to the daemon archive in
step 3. If it's built first, it should come with that line ready.
