# Configuration

`~/.outpost/config.toml`, themes, and running without Tailscale.

## Configuration

Global settings live in `~/.outpost/config.toml`. Everything per-service belongs
in that service's manifest instead. The file is optional — Outpost works with no
configuration at all — and `outpost config --init` writes a commented starter.

```toml
[tailscale]
enabled  = false
# auth_key = "tskey-..."
```

| Setting | Default | Meaning |
|---|---|---|
| `tailscale.enabled` | see below | Whether services get a Tailscale identity |
| `tailscale.auth_key` | — | Registers nodes unattended; `TS_AUTHKEY` wins over it |
| `gateway.require_2fa` | `false` | Everyone signs in with a [security key](gateway.md#security-keys) after their password; needs an https `public_url`, or `http://localhost` |
| `backup.keep_last` | `7` on a new install | How many of each service's newest archives to keep; at least 1 |
| `backup.keep_weekly` | `4` on a new install | Then the newest of each week, for this many weeks |
| `backup.keep_monthly` | `6` on a new install | Then the newest of each month, for this many months |

New installs start with Tailscale off: the first command to create
`~/.outpost` writes `enabled = false`, and `outpost install` asks (see
[Running at startup](operations.md#running-at-startup)). A home with no setting at all keeps
running with it on, since that was the default before, and existing installs
shouldn't lose their tailnet on upgrade. `outpost config --tailscale on|off`
changes it at any time; run `outpost daemon restart` afterwards.

`[backup]` sets how many old backups to keep; see
[Keeping fewer backups](operations.md#keeping-fewer-backups). A home with no
`[backup]` section keeps every archive.

`[gateway]` turns on the login gateway; its settings are in
[The login gateway](gateway.md#the-login-gateway). `[ai]` chooses the models apps are
given; see [AI models](shared-services.md#ai-models).

The daemon reads the file only when it starts. Manifests reload by themselves,
but a change here waits for a restart, so `outpost list`, `status`, `config`
and `gateway status` say when the file no longer matches what the daemon is
running. Comments and layout don't count as a change.

The file may hold an auth key, so every save makes it `0600`, including a file
first written by hand. `outpost config --authkey` writes one without
reinstalling; it reads the key from the terminal or stdin, never an argument,
and `outpost config` shows only that one is set. `outpost install --authkey`
saves it to the same file, never to the unit, which other users can read.
`TS_AUTHKEY` in the daemon's own environment wins over the file. Services and
tsnet nodes never inherit it, nor `GITHUB_TOKEN`.

## Themes

With the login gateway on, the portal and every app that follows Outpost's
theme share one look. Pick it in `~/.outpost/config.toml`:

```toml
[theme]
name = "paper"   # night (the default), paper, graphite, ledger or terminal
mode = "auto"    # auto follows each device's light or dark setting; or light, or dark
density = "compact"  # comfortable (16px text, 44px controls) or compact (14px, 32px); default the theme's own

# Optional: change any token, in either rendition.
[theme.light]
accent = "#3b6fd4"
[theme.dark]
font-sans = '"Inter", system-ui, sans-serif'
```

Each theme has a light and a dark rendition. `night` is the portal as it
has always looked, and stays dark unless `mode` says otherwise. Each also
has a density: night and paper are comfortable, graphite, ledger and
terminal compact. Apps that follow the theme take their type sizes, spacing
and control heights from it. The gateway
reads `config.toml` when it starts, so restart the daemon after editing it.

An admin can also pick the theme, its light or dark, and its sizes on the
portal's **Theme** page, with a preview of each. That takes effect at once,
with no restart, and is kept in `~/.outpost/portal-theme.json` rather than
written into `config.toml`, so your file and its comments stay as you wrote
them. A pick on the portal wins over the file's `name` and `mode`, and over
its `density` when the pick names one; the file's `[theme.light]` and
`[theme.dark]` colours still apply on top. **Use config.toml's theme** on
that page forgets the pick.

Apps opt in. The theme is served on every app's own host at
`/.outpost/theme.css` and `/.outpost/theme.json`, and an app that links the
stylesheet and uses its `--op-*` variables follows whatever you pick. An app
that doesn't is unaffected. Beside them, `/.outpost/frame.json` gives an app
the portal's address and the signed-in user, so it can link home and offer
sign-out without hard-coding either. What an app has to do is in
[`outpost-service-spec.md`](../outpost-service-spec.md) §18, and why it works
this way is in [`docs/design/themes.md`](design/themes.md).

## Running without Tailscale

Tailscale is off for new installs and never required. To turn it off on an
existing install, run `outpost config --tailscale off`, or set:

```toml
[tailscale]
enabled = false
```

Then `tailscale_name` is no longer required in a manifest, `outpost add` stops
generating one, and the daemon never contacts Tailscale. Everything else —
supervision, health checks, restarts, backups, the dashboard — is unchanged, and
`outpost list` simply shows `-` in the tailnet column.

`outpost serve --tailnet=false` does the same for a single run without editing
the config; `--tailnet` forces it on.

Services still bind loopback, because that is what the service contract asks
for. Without Tailscale they are reachable from the machine itself; exposing them
further is between you and whatever you put in front of them — Outpost has no
`bind` setting, because it never binds the port itself.
