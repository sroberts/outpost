# Operating Outpost

Where files live, running at startup, updating Outpost itself, and backups.

## Layout

Everything lives under `~/.outpost` (or `$OUTPOST_HOME`, or `--home`):

```
~/.outpost/
  services/<name>.toml     service manifests — the source of truth
  data/<name>/             default location for service storage
  logs/<name>.log          stdout and stderr, each line stamped with its time and
                           stream, rotated at 10 MiB, 3 kept
  backups/<name>/<ts>.tar.gz
  tsnet/<name>/            per-service Tailscale node identity
  state.db                 SQLite observed state and event log
  auth.db                  users, password hashes, sessions, signing keys,
                           linked tailnet logins (0600)
  secrets.db               secrets and their bindings, values sealed (0600)
  secrets.key              the key that seals them (0600)
  exposure.db              public paths, Funnel and MCP endpoints on the
                           internet, set on the portal, over the
                           manifests' (0600)
  ai.db                    AI models and their apps chosen on the portal,
                           and the key apps' AI tokens come from (0600)
  bus/                     embedded NATS/JetStream store, NKey seeds
                           (keys.json, 0600), and per-app creds/ (0600)
  config.toml              global settings, mode 0600 (optional)
  outpost.sock             control socket, mode 0600
  outpost.pid              running daemon's PID
  logs/outpost.log         the daemon's own log, rotated like a service's
  logs/outpost-access.log  every request the gateway answered, one JSON object
                           each, rotated the same way
  logs/outpost.out.log     the daemon's output as launchd keeps it (macOS;
                           journal on Linux)
```

`state.db` is a cache of observed reality, not the source of truth. Deleting it
and re-running `outpost apply` converges to the same running state; there is a
test for exactly that. The one thing it holds that is *not* a cache is your
intent: `outpost stop` records that a service should stay down.

`auth.db` is the opposite: nothing can rebuild it. It holds users, argon2id
password hashes, sessions (stored only as SHA-256 hashes of their tokens) and
the keys that sign identity tokens, so it lives apart from `state.db` and
should be backed up with the manifests. `outpost backup` covers service
storage, not this file. The same goes for `secrets.db`, which must be kept
with `secrets.key`, and for `exposure.db`, which records what the portal
set over the manifests: without it, each app goes back to its manifest's
public paths and Funnel. Without `ai.db`, the models go back to
`config.toml`'s and every app gets a new AI token when it next starts.

> **Note on socket paths.** Unix domain sockets have a hard length limit in the
> kernel (104 bytes on macOS). `~/.outpost/outpost.sock` is well under it, but a
> deeply nested `--home` can exceed it; Outpost reports this explicitly rather
> than failing with a bare `bind: invalid argument`.

## Running at startup

Outpost supervises the services; the init system supervises Outpost. Both
platforms are supported, and the generated file is the same shape either way:
start at boot or login, restart the daemon if it dies, and give it enough time
on the way down to stop its services in order.

```sh
outpost install            # write the launchd job / systemd unit
outpost install --enable   # write it and start it
outpost install --print    # print it without writing anything
outpost install --system   # boot-time service instead of per-user (needs root)
outpost uninstall          # stop it and remove it
outpost daemon restart     # restart the daemon through it
```

`install` writes the file and prints the commands that would enable it, rather
than running them — registering a background service should be a deliberate act.
Pass `--enable` to have Outpost run them for you.

Pass `--authkey` to save a Tailscale auth key to `config.toml`, as
`outpost config --authkey` does; that reads it from the terminal instead, out of
the process table and shell history. `TS_AUTHKEY` in the shell running
`install` isn't copied into the unit file, which other users can read.

If `config.toml` doesn't yet say whether to use Tailscale, `install` checks
whether Tailscale is running on the machine, says what it found, and asks
whether each service should get its own Tailscale identity. The answer is
written to `config.toml`, so it's asked once. `--tailscale` and
`--no-tailscale` answer without asking, and so does an auth key: `--authkey`
means on, unless the home already has a setting or
`--no-tailscale` is given. Otherwise, with no terminal, a new install gets
Tailscale off and an existing one is left as it is.

### Updating Outpost itself

```sh
outpost update --self --check   # what is installed, what is latest; changes nothing
outpost update --self           # install the latest release and restart the daemon on it
outpost update --self --to v0.2.0
```

`update --self` downloads a release of Outpost from GitHub, checks it against the
release's `SHA256SUMS`, and replaces the binary the daemon's launchd job or
systemd unit runs. Before anything stops, it runs the download to make sure it
is the release asked for and runs on this machine, and copies `auth.db` to
`~/.outpost/backups/auth-<old release>-<time>.db`, since a new daemon may
migrate it and nothing else can rebuild your users. Only the two newest of
those copies are kept, since each holds password hashes and keys as they were,
including ones you have since changed. Then it restarts the daemon
through the job, so **every service restarts with it**, just as with
`outpost daemon restart`.

If the new daemon doesn't come back as the new release within `--wait`, the old
binary is put back and the daemon restarted on that. `auth.db` isn't put back:
the copy is there if you need it. Otherwise the old binary is kept as
`<binary>.previous`.

It needs the job, since nothing else could start the new daemon, so install one
first. It refuses, changing nothing, when:

- this `outpost` is a development build with uncommitted changes, or from
  `go install`. There's no telling which release is newer than that; `--to` a
  tag, or `--force` for the latest. A clean `make build` between tags, such as
  `v0.2.0-30-g6c3ba82`, is the exception: it was made from v0.2.0, so any
  later release is an update for it, and it is refused only when the latest
  is no later than v0.2.0.
- the job runs a different binary from the `outpost` you ran. It names the one to
  run instead.
- the binary belongs to a package manager, such as Homebrew or Nix, or to another
  user, or its directory isn't writable. Update it the way it was installed.
- the release publishes no checksum for it. `--allow-unverified` installs it
  anyway.
- a service update is running, since the restart would end it with no rollback.
  Wait for it to finish.
- a manifest doesn't validate, since the new daemon wouldn't start and every
  service would stay down. Fix it first.
- another `update --self` is running, for this home or for another home whose
  daemon runs the same binary.

`--force` reinstalls the release that is already installed, or installs over a
development build; it doesn't override any of the above.

While it runs, `outpost daemon restart` refuses unless given `--force`, naming
the update of Outpost itself.

Going back works as it does for a service: an older release is only installed
when you name it with `--to`, and then with a warning.

#### From the portal

With the gateway on, the Updates page has a row for Outpost, and an admin can
install its latest release from there. It is `update --self` with no flags:
the same checks, download, `auth.db` copy, wait and rollback. Pressing the
button starts `outpost __self-update` as a process of its own, since the
daemon can't outlive its own restart. That process replaces the binary and
stops the daemon with SIGTERM, and launchd or systemd starts it again on the
new binary. **Every app restarts with it.** The page waits it out and reloads
once Outpost is back, with the result. The activity feed records who started
it and how it ended.

The row says why instead of offering the button when Outpost can't be updated
from there: a development build (other than a clean one made from a release older than the latest), a binary a package manager or another user
owns, a daemon that wasn't started by its launchd job or systemd unit (and so
wouldn't be started again), or a systemd system service, which has to be
updated on the host with `sudo outpost update --self`. While it runs, apps'
Update buttons are turned off and the catalog's Manage actions are refused,
and it won't start while one of those is under way. Its progress is kept in
`~/.outpost/self-update.json`. Its output goes to
`~/.outpost/logs/self-update.log` on macOS, and to
`journalctl --user -u outpost-self-update-<label>` under systemd.

### Upgrading

```sh
make install              # replace the binary
outpost install           # if needed; same flags as before, such as --system
outpost daemon restart    # put the daemon on the new binary
```

`outpost install` is only needed if the binary has moved or a new version has
added a question: it rewrites the service file and asks. If the job is already
loaded it says so rather than offering to load it again. launchd keeps the
definition it loaded, so if the file changed it prints the commands that apply
it, and those restart the daemon too.

### Restarting the daemon

`outpost daemon restart` restarts the daemon through its launchd job or systemd
unit, then waits until a new daemon answers on the socket and reports its
version. It can tell the new daemon from the old one, which may still be
answering or stopping its services, and if none comes up in `--wait` (three
minutes by default) it says which of those it was waiting for and where the log
is.

Services go down with the daemon and come back with the new one, so expect a
short outage for each. The old daemon stops them in order, each with SIGTERM and
SIGKILL after 10 seconds. The new one starts them again, apart from any you
stopped and any halted after a crash loop, which stay that way. If stopping takes
longer than the job's 60-second limit, the init system kills the daemon; on
launchd services still running then are reclaimed as orphans when the new daemon
starts, and on systemd they're killed with it.

It refuses, changing nothing, when:

- no job is installed for this home. A daemon you started by hand in a terminal
  is left running; stop and start it there. A job with the same label that runs a
  different `--home` isn't touched either.
- an update is running, since the restart would end it with no rollback. `--force`
  goes ahead.
- a manifest doesn't validate, since the new daemon wouldn't start and every
  service would stay down. `--force` goes ahead here too.

It looks for a per-user job and then a boot-time one, and `--system` skips the
first. A boot-time job needs root, so it runs its commands through `sudo` unless
you are root already. A job installed with `--label` takes the same `--label`.

### User scope versus system scope

| | Starts | Needs root | Where |
|---|---|---|---|
| default | at login | no | `~/Library/LaunchAgents`, `~/.config/systemd/user` |
| `--system` | at boot | yes | `/Library/LaunchDaemons`, `/etc/systemd/system` |

**This distinction matters on a headless machine.** The default installs a
per-user service, which starts when you log in — so a Mac Mini that reboots
unattended will not start Outpost until someone logs in. Either enable automatic
login, or install with `--system`.

On Linux the equivalent trap is lingering: a systemd user unit stops at logout
and does not start at boot unless `loginctl enable-linger <user>` has been run.
`outpost install` prints that command along with the others.

### What the generated files do

**macOS (launchd):** `RunAtLoad` and `KeepAlive` start the daemon and bring it
back if it exits. `ThrottleInterval` stops a daemon that fails immediately from
spinning. `ExitTimeOut` gives Outpost 60 seconds to stop its services before
launchd escalates to SIGKILL. Outpost's own output goes to
`~/.outpost/logs/outpost.{out,err}.log`.

**Linux (systemd):** `Restart=always` with `RestartSec=5`, and
`StartLimitIntervalSec=0` so systemd never gives up restarting.
`KillMode=mixed` sends SIGTERM to the daemon alone, so it can stop its services
in order, and `TimeoutStopSec=60` bounds that before systemd kills what is left.
Outpost's own output goes to the journal — `journalctl --user -u outpost -f`.

Per-service logs are files under `~/.outpost/logs/` on both platforms either way.

### Surviving an unclean shutdown

A daemon killed with SIGKILL — an OOM kill, a power cut, `kill -9` — never runs
its shutdown path, so its services keep running, reparented to init and still
holding their ports.

On startup Outpost finds those processes, using the PIDs recorded in `state.db`,
and stops them before starting replacements. Without that, every service would
restart-loop against a port its own orphan still held. A recorded PID is only
acted on if the process is alive *and* its command line matches the manifest's
binary — PIDs get recycled, and killing an unrelated process would be worse than
leaving an orphan.

Orphans are stopped rather than adopted: a process that is not the daemon's own
child cannot be waited on, so the supervisor could not observe it exiting.

## Backups

```sh
outpost backup plumbline          # one service
outpost backup                    # every service, in turn
outpost backup --list plumbline
outpost restore plumbline
outpost restore plumbline 2026-09-08T23-04-11
outpost restore plumbline --to ~/plumbline-copy   # unpack it elsewhere instead
outpost restore --all                             # every service, from its newest
```

A backup stops the service, tars its storage directory to
`~/.outpost/backups/<service>/<timestamp>.tar.gz`, and restarts it if it was
running. A service you had already stopped stays stopped.

Restore stops the service, replaces its storage from the archive, and restarts
it. **Restore discards anything written since the backup**, including files the
archive does not contain. The previous directory is kept until the new one is
in place, so a failed restore does not destroy the data it was replacing.

If the backup was made by a newer release of the app than the one installed,
for example after rolling an update back, the restore says so and asks first:
the newer release may have changed the data in a way the older one can't read.
`outpost update <service>` installs the newest release. Without a terminal to
ask on, it stops there unless given `--yes`.

**To look inside a backup without touching the service**, unpack it into an
empty or new folder with `--to`. The service isn't stopped or changed. It works
as a test restore, to fetch one file back, or for a service whose manifest is
gone. The folder can't be inside any service's storage or the backups
directory.

`outpost restore --all` restores every service from its newest backup. It lists
which backup each one gets, and any it has none for, then asks once (or takes
`--yes`). It carries on past one that fails and says which did. Outpost's own
data isn't part of it: that's `restore --outpost`, below.

Archives are plain `tar.gz` and can be unpacked with standard tools. Extraction
refuses entries that escape the target directory, including absolute paths,
`../` traversal, and writes through a symlink the archive itself created.

### Outpost's own data

`outpost backup` with no service named also archives Outpost's own data, to
`backups/_outpost/<timestamp>.tar.gz`, after the apps:

- the databases holding users and passwords, sessions and access tokens,
  secrets, Funnel settings, AI, push and mail settings (`auth.db`,
  `secrets.db`, `exposure.db`, `ai.db`, `push.db`, `mail.db`), copied while
  the daemon runs;
- `secrets.key`, which the secrets can't be read without;
- `portal-theme.json`, `config.toml`, the manifests in `services/` and the
  tasks in `tasks/`.

Nothing is stopped for it. `outpost backup _outpost` makes one on its own.
The archive leaves out the **Tailscale auth key**: `config.toml` goes in
with that line replaced by a comment. Also left out are `state.db` (a cache
the manifests rebuild), `bin/` (`outpost update` fetches the binaries
again), `tasks.db` (the record of tasks' runs), the event bus, Tailscale's node state, and logs.

These archives hold password hashes and keys as they were, so **only the
newest 7 are kept**, whatever `[backup]` says for apps.

To put it back, stop the daemon first (`outpost uninstall` if it runs at
startup, `outpost install` afterwards), then:

```sh
outpost restore --outpost                       # the newest
outpost restore --outpost 2026-12-22T03-00-00   # a particular one
```

Before anything is written, the files it replaces are moved to
`backups/_outpost/replaced-<time>/`. If the home's `config.toml` has an auth
key, it's kept in the restored one. If not, set it again with
`outpost config --authkey`. Users, passwords, secrets and push subscriptions
go back to how they were when the backup was made, and sign-ins and access
tokens made since are gone. Apps' data isn't part of it: restore each app
with `outpost restore <app>`.

### Checking backups

Each backup is read back in full once it's written. One that doesn't read back
fails then, and nothing is left in the backups directory. Beside each archive
goes `<timestamp>.json`, recording what it should read back as and what made
it:

```json
{
  "outpost": "v0.9.31",
  "service": "plumbline",
  "release": "v1.4.0",
  "source": "sroberts/plumbline",
  "binary_sha256": "…",
  "manifest_sha256": "…",
  "archive_sha256": "…",
  "size": 121053804,
  "files": 412,
  "created": "2026-12-22T14:17:48Z"
}
```

To check that the backups you have are still sound, for example after a disk
problem:

```sh
outpost backup --verify              # every service's archives
outpost backup --verify plumbline    # one service's
```

Each archive is read back and compared with its `.json` file, and is reported
as `ok`, `damaged`, or `unchecked`. An unchecked archive reads back but has no
`.json` to compare with: it was made before Outpost wrote them. The command
fails if any archive is damaged, and damage goes in the activity feed, so it
can run unattended. It reads every archive in full, so it takes about as long
as copying them.

A restore checks the archive the same way first and **refuses a damaged one**,
before the service is stopped, so its data stays as it is. An archive with no
`.json` still restores, with a note that it couldn't be checked.

### Keeping fewer backups

Each backup adds an archive, so without a limit they fill the disk. Set how
many to keep in `config.toml`:

```toml
[backup]
keep_last    = 7   # the newest archives, whatever their age
keep_weekly  = 4   # then the newest of each week, for this many weeks
keep_monthly = 6   # then the newest of each month, for this many months
```

An archive is kept if any of the three rules keeps it, so they overlap rather
than add up. A week or month with no backup isn't counted: a service backed up
only now and then keeps its history rather than losing it to the calendar.
Weeks and months are in UTC, as archive names are. A service's newest archive
is always kept.

With a `[backup]` section, each backup removes that service's older archives
the rules don't keep, once the new archive has been written. Only files named
the way Outpost names its archives are ever removed. Removals go in the
activity feed. The daemon reads the section when it starts, so restart it
after changing it (`outpost daemon restart`).

A new install writes these defaults. **A home without the section keeps every
archive**, as it always has. To see what the policy would remove, and then
remove it:

```sh
outpost backup --prune --dry-run         # list what would go; remove nothing
outpost backup --prune                   # remove it
outpost backup plumbline --prune         # one service rather than all
```

`--prune` goes by `[backup]` as the file is now, or by the defaults above when
it has no such section. Run for real on a home without one, it writes the
defaults into `config.toml`, so later backups prune the same way.

### Scheduling

Outpost has no scheduler of its own. It writes one for the init system instead —
a launchd calendar job on macOS, a systemd timer on Linux — so the scheduling is
handled by something already designed for it (spec §10, open question 2).

```sh
outpost backup --schedule daily --at 03:30      # write the job
outpost backup --schedule daily --enable        # write it and activate it
outpost backup --schedule hourly
outpost backup --schedule weekly --at 04:00
outpost backup plumbline --schedule daily       # one service rather than all
outpost backup --unschedule                     # remove it
```

As with `install`, it writes the file and prints the command that activates it
rather than running it; `--enable` opts in, and `--system` makes it a boot-time
job.

The systemd timer is `Persistent=true`, so a backup missed while the machine was
off runs once it comes back. Both jobs are one-shots — nothing restarts them
when the backup finishes.

On Linux the units are `outpost-backup.timer` and `outpost-backup.service`, so
`journalctl -u outpost-backup` shows the runs. v0.1.0 and earlier named them
`backup.timer` and `backup.service`; scheduling again with `--enable`, or
`--unschedule`, clears those old units, and only if Outpost wrote them.

`outpost install` offers to schedule a nightly backup of everything, at 03:00,
when there's a terminal to ask on and no schedule yet. Without a terminal it
says how to set one up. `--backup-schedule daily` (or `hourly`, `weekly`) sets
one up without asking, and `--backup-schedule none` skips the question.

### Seeing that backups happen

`outpost status <service>` shows when the service was last backed up, the
backup's size, and how many there are:

```
  last backup:   9h ago (42 MB)
  backups:       12, 480 MB in all
```

The TUI shows the same on a service's screen, and the portal's **Back up now**
prompt says when the app was last backed up.

With a schedule installed, a service with no backup in twice the schedule's
interval, or none at all, is flagged: `status` shows a warning pointing at the
scheduled job's log, the TUI shows it in red, and an admin sees **Backup
overdue** beside the app in the portal. That usually means the scheduled job
isn't running, or is failing. While `config.toml` has no `[backup]` section,
`status` also notes that no backup is ever removed.

### Copies off the machine

Every backup is in `~/.outpost/backups`, on the same disk as the data it
protects. A copy somewhere else is what survives losing the machine. Outpost
doesn't make that copy itself. Point a tool that already does it at the
backups directory: restic, Borg, rsync to a NAS, or Time Machine.

**That copy must be encrypted.** The archive of Outpost's own data holds
`secrets.key` next to `secrets.db`, and the users' password hashes. On this
machine they're no more exposed than the live files beside them, but a copy
anyone else can read gives away every secret. restic encrypts everything it
stores, which is why it's the example here.

```sh
brew install restic                   # or your distribution's package
export RESTIC_REPOSITORY=sftp:nas:/backups/outpost   # or s3:…, b2:…, rest:…
export RESTIC_PASSWORD_FILE=~/.config/restic/outpost-password
restic init                           # once
restic backup --tag outpost ~/.outpost/backups
restic forget --tag outpost --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune
restic check
```

**Keep the restic password somewhere other than this machine**, such as a
password manager. Without it the copy can't be read, and the copy is only
needed once the machine is gone.

Run it after the nightly backup. `outpost install` schedules that for 03:00, so
03:30 is a good time. On macOS, save the commands above as an executable
script, say `~/.local/bin/outpost-offsite`. Then write a launchd job to
`~/Library/LaunchAgents/com.example.outpost-offsite.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.example.outpost-offsite</string>
  <key>ProgramArguments</key>
  <array><string>/Users/you/.local/bin/outpost-offsite</string></array>
  <key>StartCalendarInterval</key>
  <dict><key>Hour</key><integer>3</integer><key>Minute</key><integer>30</integer></dict>
  <key>StandardOutPath</key><string>/Users/you/.outpost/logs/offsite.log</string>
  <key>StandardErrorPath</key><string>/Users/you/.outpost/logs/offsite.log</string>
</dict>
</plist>
```

and load it with `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.example.outpost-offsite.plist`.
On Linux, use a systemd user timer:

```ini
# ~/.config/systemd/user/outpost-offsite.service
[Service]
Type=oneshot
ExecStart=%h/.local/bin/outpost-offsite

# ~/.config/systemd/user/outpost-offsite.timer
[Timer]
OnCalendar=*-*-* 03:30
Persistent=true

[Install]
WantedBy=timers.target
```

and start it with `systemctl --user enable --now outpost-offsite.timer`.

Backups are always written to `~/.outpost/backups`; there's no setting to put
them elsewhere yet. Retention (`[backup]`, above) and restic's `forget` are
separate: Outpost decides what stays on the machine, and restic decides how far
back the copy goes.

### A new machine

To move Outpost onto a new machine, or rebuild after losing one, you need:
- the backups directory, copied across or restored from wherever it was copied;
- the binaries the apps were installed from, which `outpost update` fetches again.

The steps below have been run end to end, from a restic copy onto an empty home.

1. **Install Outpost** as in the [README](../README.md#install), but don't start
   it yet. Use the same user name as the old machine if you can: manifests
   record absolute paths such as `/Users/you/.outpost/bin/yarr`. Under a
   different home, edit `binary` and `storage` in each manifest after step 3.

2. **Put the backups back** at `~/.outpost/backups`. From restic, this restores
   the directory's contents rather than its full original path:

   ```sh
   restic restore "latest:/Users/you/.outpost/backups" --tag outpost --target ~/.outpost/backups
   ```

3. **Restore Outpost's own data**, with the daemon not running:

   ```sh
   outpost restore --outpost
   ```

   That brings back `config.toml`, the manifests, users and passwords, secrets
   with their key, Funnel, AI, push and mail settings, and the portal's theme.

4. **Tailscale.** In the Tailscale admin console, **remove the old machine's
   devices first**: the Outpost portal and one per app. If they're still there,
   the new nodes find their names taken and Tailscale renames them, to `yarr-1`
   for example. The gateway still works with the new names, but every bookmark,
   and every app setting that uses the old address, breaks. Then set the auth
   key, which the backup doesn't hold:

   ```sh
   outpost config --authkey
   ```

5. **Fetch the apps' binaries:**

   ```sh
   outpost update --all
   ```

   Each app with a `source` is reinstalled at the release its manifest
   records, not the latest, because that's the release that wrote its data.
   Apps listed under "No source to update from" were added with `--binary`:
   copy those binaries across by hand, to the path in their manifest.

6. **Start the daemon**, under launchd or systemd as before:

   ```sh
   outpost install --enable
   ```

   It offers to schedule the nightly backup again; the old machine's schedule
   was a launchd job or systemd timer, not part of any backup. The apps start
   with empty storage until the next step.

7. **Check the archives and restore every app:**

   ```sh
   outpost backup --verify
   outpost restore --all
   ```

8. **Check it:** `outpost list` shows every app running, and signing in to the
   portal works with the old passwords. Sign-ins survive if the portal's
   address is the same as before, since sessions are in `auth.db`.

What doesn't come back: the activity feed and other observed state, which
`state.db` rebuilds; events on the bus that hadn't been delivered yet; the
logs; and any TLS certificate `config.toml` names by a path outside
`~/.outpost`, which you copy across yourself. Set up the off-machine copy again
too, with the same restic repository.
