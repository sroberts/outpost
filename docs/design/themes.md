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
- **Under a theme the theme wins.** An app gives up its own palette,
  typefaces and corners to the theme, fonts included; only colours that
  encode data (zones, syntax, diffs, statuses) stay its own. Spec §18's
  "Roles, not colours" says how, and §11 has a checklist. The primary
  action is ink, not the accent, as it is on the portal.
- **Apps opt in.** Outpost won't inject CSS into proxied HTML, because that
  breaks an app's CSP and subresource integrity and edits the bytes an app
  sent. An app links the stylesheet and uses the variables. An app that
  ignores the theme is unaffected.

## Tokens

A fixed, versioned set of CSS custom properties, all `--op-*`:

```
--op-bg  --op-surface  --op-surface-raised  --op-rule
--op-text  --op-text-press  --op-text-dim  --op-field-edge  --op-layer-edge
--op-accent  --op-on-accent  --op-focus  --op-focus-core
--op-danger  --op-danger-plate  --op-on-danger  --op-danger-ink
--op-ok  --op-warn
--op-font-sans  --op-font-mono  --op-radius  --op-radius-pill
--op-text-base  --op-text-sm  --op-text-lg  --op-text-xl  --op-text-2xl
--op-text-ratio  --op-leading  --op-weight-strong
--op-space  --op-control-height  --op-density
--op-border-width  --op-shadow-1  --op-shadow-2  --op-overlay
--op-focus-width  --op-focus-offset
--op-duration-fast  --op-duration  --op-ease
--op-icon-size  --op-icon-stroke  --op-icon-join  --op-icon-cap
```

The stylesheet also sets `color-scheme` on `:root` in each rendition
(`light dark` for auto's light one). `internal/theme.Tokens` is the list.

The presets keep their roles apart, and `internal/theme`'s tests hold them
to it, because apps inherit the roles along with the colours:

- focus (the lamp) is at least 60° of hue from the accent (the line);
- ok is at least 30° of hue from the accent;
- warn is at least ΔE 15 from focus, danger and ok, and reads on the
  ground: amber lamps get an orange warning, the peach and orange lamps a
  yellow one;
- text, dim text, danger ink and the on- pairs meet AA; the accent, focus
  and field edge reach 3:1 on the ground, and the layer edge 1.6:1 on the
  ground and on surface-raised;
- lengths carry a unit, `0px` included;
- night and terminal are flat (both shadows `none`), and every other
  preset lifts a floating layer; the hairline and the focus ring are the
  same in both renditions, and the ring is at least 2px;
- at either density, text is at least 12px, body text at least 14px,
  controls at least 32px (44px when comfortable), and each step of the
  type scale is larger than the one below it.

## Sizes

Colour and type faces alone left the presets feeling like recolours of
each other: `graphite` was meant to be dense but couldn't make an app any
denser. So a theme carries sizes too (#181):

- **A density** sets body text, the spacing unit and control height
  together. `comfortable` is 16px text, an 8px unit and 44px controls, the
  portal's own and the touch target; `compact` is 14px, 6px and 32px. Night
  and paper are comfortable, graphite, ledger and terminal compact.
  `[theme] density` sets it for every preset, the portal's pick included,
  since it's about the operator's screens more than the look. The Theme
  page can pick one too, which wins over the file's as its name and mode
  do; its first choice leaves the sizes to the file, and so to the preset.
- **The type scale** is the body size stepped by the preset's ratio:
  `text-sm` is one step down and `text-lg` to `text-2xl` one to three up,
  each rounded to a whole pixel and never under 12px. Overriding
  `text-base` or `text-ratio` moves every step the operator hasn't set.
  The ratio, the line height and the strong weight are the preset's, so
  paper's headings rise further (1.25) than terminal's (1.125).
- **Everything is in `rem`,** so a viewer's own default font size still
  scales the page, which `px` would override.
- **The header doesn't carry the density.** Apps already parse
  `X-Outpost-Theme`, some strictly, so it's in `theme.json` and the
  `--op-density` token instead, and the spec now says to ignore parameters
  an app doesn't know, which leaves room to add it later.

## Elevation

A theme also says how surfaces are separated (#182), so `terminal` can't
pick up soft drop shadows in one app and `paper` hairlines in another:

- **`border-width`** is the hairline's weight: borders and rules. An
  operator can set `0px` for a borderless look; the portal still keeps a
  pixel on a field's or a pill's edge, since that's how a control is seen to
  be one, and apps should too.
- **`shadow-1` and `shadow-2`** are a raised control and a floating layer
  (menus, popovers, dialogs). They differ by rendition, because a shadow
  that reads on a light ground vanishes on a dark one. Night and terminal
  set both to `none`, DESIGN.md's One Glow Rule; ledger lifts only floating
  layers; paper and graphite lift both. There's no computed fallback for
  `none`: the spec says a floating layer always takes `surface-raised` and
  a `border-width` border of `layer-edge`, so it stands off in a flat theme
  and the shadow adds to that in the others.
- **`layer-edge`** is that border. It used to be `rule`, which is a
  hairline between rows and sits at 1.07:1 on night's dark
  `surface-raised`: in a flat theme a menu had no visible edge at all.
  Every preset sets it halfway between `rule` and `field-edge`, about 1.7
  to 2:1, so it reads without making a menu look like a field.
- **`overlay`** is the scrim behind a dialog, a colour with alpha.
- **`focus-width` and `focus-offset`** are the lamp's ring, which apps drew
  at five different weights. The width is never under WCAG 2.2's 2px.
- **Shadows are validated** by a narrow grammar: `none`, or a
  comma-separated list of an optional `inset`, two to four lengths and a
  colour, in that order, built from the same pieces as a length and a
  colour. Keyword colours, `var()`, `url()` and anything that could close
  the declaration are refused.

The portal takes the hairline and the ring, and no shadow under any theme.

## Motion

Apps animated at their own speeds, and honoured reduced motion or didn't,
each on its own (#183). A theme now carries:

- **`duration-fast`** for hover and press, **`duration`** for something
  entering or leaving, and **`ease`**, one curve for both. Night's are the
  portal's own 0.2s on the station's curve; paper is gentler, graphite and
  ledger quicker, and terminal `0ms`: it changes state the way a terminal
  does.
- **Reduced motion is the stylesheet's job.** `theme.css` ends with a
  `prefers-reduced-motion: reduce` block setting both durations to `0ms`,
  after the dark rendition's block so it wins over that too. An app that
  times its motion with the tokens honours the setting with no work.
- **No operator switch.** An operator who wants no motion anywhere
  overrides both durations to `0ms` in `[theme.light]` and `[theme.dark]`;
  a separate `motion = "none"` would be a second way to say the same thing.
- **Validation:** durations are a number with `ms` or `s` (CSS refuses a
  bare `0` there); the curve is a keyword or `cubic-bezier()` with both x
  values from 0 to 1, as CSS requires. `steps()` and `linear()` are
  refused, to keep the grammar small.
- **A 0ms transition fires no `transitionend`.** The spec says so, so no
  app waits on one.

## Icons

Every app brings its own icons, and under one theme they clashed: rounded
fills beside thin outlines beside `terminal`'s square corners (#184). A
theme can't ship an icon set without making every icon's name a contract,
so it sets how icons are drawn instead:

- **`icon-size`** in `em` of the text beside the icon, so it follows the
  type scale and the density with no arithmetic: `1em` for night,
  graphite and terminal, `1.125em` ledger, `1.25em` paper.
- **`icon-stroke`** is a plain number in units of a **24-unit grid**, the
  grid most open icon sets are drawn on, because `stroke-width` on an SVG
  is in the icon's own units. An app whose icons are on another grid
  scales it: on 16 units, `calc(var(--op-icon-stroke) * 16 / 24)`, which
  is what the portal does. Night's 2.25 is the portal's 1.5 on 16.
- **`icon-join` and `icon-cap`** follow the corners: `round` everywhere,
  `miter` and `square` for terminal, whose radius is 0. Keywords only, from
  a fixed pair each.
- **The spec's rule:** inline SVG (or a same-origin sprite), outline, with
  `stroke="currentColor"`, coloured by role: the ink of the text beside it,
  never the accent by default, and always with a word for a screen reader.
- **No sprite yet.** A shared `/.outpost/icons.svg` waits on the apps'
  adoption showing the same icons drawn several ways; when it ships, its
  names are a contract like the tokens'.
- **App icons on the portal** (each `outpost.toml`'s icon) are left as
  they are. Tinting them would mean asking every app for a monochrome mask,
  which is its own change.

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
- `GET /.outpost/frame.json`: not the theme, but its companion for the frame
  (issue #185): the portal's name and URL, the app's title, and, with a
  session for this app, the user and the sign-out form. It's per user, so
  `no-store`, with no CORS header, and `user` is `null` without a session.
  A token is refused there like anywhere under `/.outpost/`.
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
  density = "compact"     # comfortable | compact; default the preset's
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
- The portal's Theme page lets an admin pick a preset, a mode and a
  density, with a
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
  A pick kept before there was a density has none, which leaves the sizes
  to the file, so an upgrade changes nothing. The density is a method on
  its own interface, `DensityChooser`, beside `ThemeChooser`, so a chooser
  without one still serves and the page only shows the sizes in use.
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
