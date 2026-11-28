# Unified themes

Every app on an Outpost has its own look, and so does the portal. This is
the design for one theme, chosen by the operator, that the portal and every
app that opts in share. The app's side will be `outpost-service-spec.md` §18.

Status: built.

## Decisions

- **Operator-wide.** An admin picks one theme for the whole Outpost. Each
  viewer's device can pick light or dark (`mode = "auto"`, following
  `prefers-color-scheme`), or the operator can pin one. Unset is the
  preset's own: dark for `night`, `graphite` and `terminal`, so the default
  Outpost looks as it always has, and auto for `paper` and `ledger`.
- **Presets plus overrides.** A handful of built-in themes, each with a light
  and a dark rendition, in the binary. `[theme]` in `config.toml` names one
  and may override any token. The presets are original palettes in the spirit
  of familiar tools, not copies of them, and don't carry their names:
  - `night`: today's Service Line, the default, so nothing changes until an
    operator chooses.
  - `paper`: light, airy, a calm blue accent, generous radius (Things-like).
  - `graphite`: dense, cool greys, a violet accent, small radius (Linear-like).
  - `ledger`: neutral greys, a green/blue accent, square-ish (GitHub-like).
  - `terminal`: monospace everywhere, phosphor green on black, no radius.
- **The portal follows the theme.** DESIGN.md's Night Only Rule becomes
  "Night is the default theme". The line, the stations and the lamp keep
  their shapes, and only their colours come from tokens. The One Lamp and
  Red Means Down rules hold in every theme as roles: whatever colour is
  `--op-focus` is used only for the lamp and the operator's own instruments,
  and `--op-danger` only for down and destructive.
- **Apps opt in.** Outpost won't inject CSS into proxied HTML, because that
  breaks an app's CSP and subresource integrity and edits the bytes an app
  sent. An app links the stylesheet and uses the variables. An app that
  ignores the theme is unaffected.

## Tokens

A fixed, versioned set of CSS custom properties, all `--op-*`:

```
--op-bg  --op-surface  --op-surface-raised  --op-rule
--op-text  --op-text-dim  --op-field-edge
--op-accent  --op-accent-ink  --op-on-accent
--op-focus  --op-danger  --op-danger-ink  --op-warn  --op-ok
--op-font-sans  --op-font-mono  --op-radius  --op-radius-pill
--op-color-scheme   (light | dark)
```

Adding a token is backward compatible. Renaming or removing one is a contract
change. `portal.css` keeps its own names (`--night`, `--beam`, …) as aliases
for `--op-*`, so the stylesheet's rules don't churn.

## Delivery

On every app host, under the reserved `/.outpost/` prefix that the gateway
already answers before proxying (`internal/gateway/app.go`):

- `GET /.outpost/theme.css`: the `:root` block with both renditions, the
  dark one under `@media (prefers-color-scheme: dark)` (or only one when the
  mode is pinned). It is same-origin, so it passes an app's `style-src
  'self'`. Its ETag is a hash of the resolved tokens, and it's served
  `no-cache`, so changing the theme restyles every app on the next load with
  no restart.
- `GET /.outpost/theme.json`: the same tokens as JSON, for apps that render
  server-side, native apps, or TUIs.
- The proxy's `Rewrite` sets `X-Outpost-Theme: <name>; mode=<auto|light|dark>`
  on the outgoing request, so a server can pick a class or skip the fetch.
  It goes with the identity headers, after the inbound `X-Outpost-*` strip,
  so a client can't set it.
- `outpost.json` lists the feature `{name: "theme", section: "18. Using the
  Outpost theme"}`.

The portal serves the same two files at the same paths.

## Setting it

- `config.toml`:

  ```toml
  [theme]
  name = "paper"          # a preset; default "night"
  mode = "auto"           # auto | light | dark
  [theme.light]           # optional overrides, per rendition
  accent = "#3b6fd4"
  [theme.dark]
  accent = "#7aa2f7"
  ```

  Validation rejects an unknown preset, an unknown token, and a value that
  isn't a colour, length or font list. Values go into CSS, so nothing that
  could close the declaration (`;`, `}`, `<`, `\`) is allowed.
- The gateway resolves the theme once, at start, and the config fingerprint
  covers it, so a running daemon with an older theme reads as stale, as with
  the log level. Apps revalidate `theme.css` by ETag, so they pick up the
  change on their next load.
- The portal's Theme page lets an admin pick a preset and a mode, with a
  light and dark preview of each (`theme-swatches.css`, generated from the
  presets, since the CSP refuses inline styles). The pick takes effect at
  once: the gateway holds the rendered theme in an atomic pointer and swaps
  it.
- The pick is kept in `~/.outpost/portal-theme.json`, not written into
  `config.toml`. `config.Save` re-renders the whole file, which would drop
  the operator's comments (and, today, `[log]`, which `Render` doesn't
  write). It follows the Internet access page's precedent: the portal's
  choice wins over the hand-written one, and can be forgotten to fall back
  to it. The file's token overrides apply over whichever preset is picked.
  A pick that no longer resolves (say, a preset a downgrade lacks) is
  reported at start and set aside, rather than keeping the gateway down.

## Build order

1. `internal/config`: `Theme` with validation and tests.
2. `internal/theme`: presets, resolution (preset plus overrides), rendering
   CSS and JSON. Pure and table-tested.
3. Gateway: `/.outpost/theme.css` and `theme.json` on app hosts and the
   portal, the `X-Outpost-Theme` header in `Rewrite`, and the capability
   feature.
4. Portal: alias `portal.css` variables to `--op-*`, link `theme.css` first
   in `layout.html`, and set `color-scheme` and `theme-color` from the theme.
5. Spec §18 with a copy-paste snippet. DESIGN.md rule rewrite. README
   section.
6. The portal's Theme page, and the pick kept beside `config.toml`.
