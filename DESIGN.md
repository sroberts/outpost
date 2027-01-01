---
name: Outpost
description: The gateway portal, drawn as a service line at night; one lamp, one line, a station per app.
colors:
  night: "#141a21"
  enamel-hi: "#222c36"
  rule: "#26313b"
  porcelain: "#f3f1e9"
  porcelain-press: "#d9d6cc"
  dim: "#a3abb1"
  field-edge: "#6f7c87"
  beam: "#79a59d"
  lamp: "#f1c191"
  lamp-core: "#fff3df"
  down: "#d9583b"
  down-plate: "#b8402a"
  down-ink: "#f29a85"
typography:
  headline:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "28px"
    fontWeight: 750
    lineHeight: 1.1
    letterSpacing: "-0.015em"
  headline-wide:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "32px"
    fontWeight: 750
    lineHeight: 1.1
    letterSpacing: "-0.015em"
  station-name:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "21px"
    fontWeight: 650
    lineHeight: 1.15
  row-name:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 650
    lineHeight: 1.2
  title:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "19px"
    fontWeight: 680
    lineHeight: 1.1
    letterSpacing: "-0.015em"
  body:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "16px"
    fontWeight: 400
    lineHeight: 1.4
  field-label:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 550
  meta:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 400
  hint:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
  status-label:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "11px"
    fontWeight: 650
    letterSpacing: "0.06em"
  mono-host:
    fontFamily: "ui-monospace, SF Mono, SFMono-Regular, Menlo, Consolas, monospace"
    fontSize: "13px"
    fontFeature: "tnum"
  mono-small:
    fontFamily: "ui-monospace, SF Mono, SFMono-Regular, Menlo, Consolas, monospace"
    fontSize: "12px"
    fontFeature: "tnum"
rounded:
  label: "3px"
  chip: "4px"
  control: "6px"
  pill: "999px"
  disc: "50%"
spacing:
  line-width: "6px"
  station: "26px"
  hub-column: "44px"
  column-gap: "14px"
  gutter: "20px"
  gutter-wide: "28px"
  measure: "40rem"
  door-measure: "26rem"
  station-row: "72px"
  tap-min: "44px"
  control-height: "46px"
components:
  button-primary:
    backgroundColor: "{colors.porcelain}"
    textColor: "{colors.night}"
    rounded: "{rounded.control}"
    padding: "0 1.1rem"
    height: "46px"
  button-primary-hover:
    backgroundColor: "{colors.porcelain-press}"
    textColor: "{colors.night}"
  button-destructive:
    backgroundColor: "transparent"
    textColor: "{colors.down-ink}"
    rounded: "{rounded.control}"
    padding: "0 1.1rem"
    height: "46px"
  pill:
    backgroundColor: "transparent"
    textColor: "{colors.porcelain}"
    rounded: "{rounded.pill}"
    padding: "0 0.95rem"
    height: "44px"
  pill-quiet:
    backgroundColor: "transparent"
    textColor: "{colors.dim}"
    rounded: "{rounded.pill}"
    padding: "0 0.95rem"
    height: "44px"
  input:
    backgroundColor: "{colors.night}"
    textColor: "{colors.porcelain}"
    rounded: "{rounded.control}"
    padding: "0.6rem 0.75rem"
    height: "46px"
  station-mark-up:
    backgroundColor: "{colors.porcelain}"
    rounded: "{rounded.disc}"
    size: "26px"
  station-mark-starting:
    backgroundColor: "{colors.night}"
    rounded: "{rounded.disc}"
    size: "26px"
  station-mark-down:
    backgroundColor: "{colors.night}"
    rounded: "{rounded.disc}"
    size: "26px"
  state-label-down:
    backgroundColor: "{colors.down-plate}"
    textColor: "{colors.porcelain}"
    typography: "{typography.status-label}"
    rounded: "{rounded.label}"
    padding: "2px 6px"
  state-label-starting:
    backgroundColor: "transparent"
    textColor: "{colors.beam}"
    typography: "{typography.status-label}"
    rounded: "{rounded.label}"
    padding: "2px 6px"
  tag:
    backgroundColor: "transparent"
    textColor: "{colors.dim}"
    typography: "{typography.status-label}"
    rounded: "{rounded.label}"
    padding: "2px 6px"
  command:
    backgroundColor: "{colors.enamel-hi}"
    textColor: "{colors.porcelain}"
    typography: "{typography.mono-small}"
    rounded: "{rounded.chip}"
    padding: "3px 7px"
  lamp:
    backgroundColor: "{colors.lamp}"
    rounded: "{rounded.disc}"
    size: "44px"
  button-outline:
    backgroundColor: "transparent"
    textColor: "{colors.porcelain}"
    rounded: "{rounded.control}"
    padding: "0 1.1rem"
    height: "46px"
  pill-manage:
    backgroundColor: "transparent"
    textColor: "{colors.dim}"
    rounded: "{rounded.pill}"
    padding: "0 0.8rem"
    height: "36px"
  station-mark-small:
    backgroundColor: "{colors.porcelain}"
    rounded: "{rounded.disc}"
    size: "16px"
  level-tag:
    backgroundColor: "transparent"
    textColor: "{colors.dim}"
    rounded: "{rounded.label}"
    padding: "0 5px"
---

# Design System: Outpost

## Overview

**Creative North Star: "The Service Line"**

The Outpost header made into the working page. Service health is drawn as one transit line that leaves a lit lamp and runs down the left edge through a station per app. A running app is a solid porcelain station on an unbroken line; an app on its way back is a half-lit station; an app that is down is a hollow red station with the line broken through its stretch. The operator reads the state of the whole place from the shape of the line before reading a word.

Night is the world it was drawn in, and the default theme. The operator can pick another Outpost theme (`[theme]` in config.toml, docs/design/themes.md), which the portal and every app that follows it share; the theme supplies the colours, fonts and corners, and the shapes described here stay the same in every one. The colour names below are the Service Line's roles, and the values are the night theme's. Everything sits on one flat enamel-night plane, divided by thin rules rather than boxed into cards, with the lamp as the single source of glow. The density is a phone held in one hand: generous 72px station rows, 44px-plus tap targets, a single narrow column capped at 40rem.

It is embedded in the binary and served under a strict CSP (`default-src 'self'`), so the system is built from what one stylesheet, one small script and one raster can carry: system fonts, CSS shapes, no fetched assets, nothing inline. It refuses the homelab icon-tile grid and the bare link list.

**Key Characteristics:**
- One continuous line (6px, beam teal) from the lamp to the last running station; status is drawn, not badged alone.
- Night ground by default; porcelain ink; a single amber lamp. Under another theme, its ground, ink and focus colour take those places.
- Rules, not cards; flat, with the lamp glow as the only shadow.
- System sans for everything people read; monospace only for machine strings.
- Phone first: 72px station rows, 44px minimum controls, one column.
- Still: the line never animates.

## Colors

A cold enamel night lit by exactly two warm things: the amber lamp and, when something is wrong, a red station.

### Primary
- **Beam Teal** (beam): the line itself, every station ring that is up, the hub tally, app addresses, link underlines, the notice text and hover borders on pills and inputs. It is the colour of "working".

### Secondary
- **Lamp Amber** (lamp, with lamp-core at the disc's hot centre): the hub lamp, and the operator's own instruments: the focus ring, the text caret, the text selection, a checkbox's tick or a radio's dot, and the skip link. Nothing else.

### Tertiary
- **Signal Red** (down): the ring of a down station. Nothing else.
- **Signal Red Plate** (down-plate): the fill behind the porcelain DOWN label, darkened from Signal Red so porcelain text on it stays legible (about 4.9:1).
- **Signal Red Ink** (down-ink): readable red text on night: a down station's reason, form error messages, the border of an invalid field, the destructive ghost button, and the tag of an error-level line on the Logs page (the tag only; the line itself stays porcelain).

### Neutral
- **Enamel Night** (night): the ground of every page, the input fill, and the hollow centre of starting and down stations. Also the browser `theme-color`.
- **Raised Enamel** (enamel-hi): the command chip's fill, the only lifted surface.
- **Rule** (rule): hairline dividers between stations and panels, the rail's bottom edge, pill and tag outlines, the scrollbar.
- **Porcelain** (porcelain): primary ink, station fills, the primary button.
- **Porcelain Pressed** (porcelain-press): primary button hover only.
- **Dim Porcelain** (dim): secondary text: the host in the rail, descriptions, ledes, hints, the quiet pill, the station tags.
- **Field Edge** (field-edge): input borders at rest (about 4.1:1 on night).

### Named Rules
**The One Lamp Rule.** Amber belongs to the lamp and to the operator's own instruments (focus ring, caret, selection, checkbox tick or radio dot, skip link). It never marks a status, a link, a heading or a button.

**The Red Means Down Rule.** Signal Red is spent only on a down station and on destructive actions; its ink variant also carries form errors and invalid fields. A screen with nothing down and nothing destructive shows no red.

**The Theme Rule.** Colours, fonts and corner radii come from the Outpost theme's `--op-*` tokens, through the role names in `portal.css` (`--night` is `--op-bg`, `--beam` is `--op-accent`, `--lamp` is `--op-focus`, and so on), never from a literal. Night is the default and must look exactly as described here. A theme changes colour and type, never shape: the line, stations, lamp and rules are drawn the same way in all of them, and the One Lamp and Red Means Down rules apply to the tokens that play those roles.

## Typography

**Display Font:** none; headings use the system sans.
**Body Font:** system-ui (with -apple-system, Segoe UI, Roboto, sans-serif)
**Label/Mono Font:** ui-monospace (with SF Mono, SFMono-Regular, Menlo, Consolas, monospace), tabular figures

**Character:** The platform's own humanist sans at a few fixed label sizes, heavy where it names something (650 to 750) and plain everywhere else; monospace appears only where the text is something a machine reads back.

### Hierarchy
- **Headline** (750, 28px, rising to 32px at 42rem, line-height 1.1, -0.015em): the portal name in the hub and each page's h1. Balanced wrapping.
- **Station name** (650, 21px, 1.15): each app's name on the line; wraps anywhere rather than overflowing.
- **Row name** (650, 17px, 1.2): the name heading a row that isn't a station: a secret, a provider, an app in a list.
- **Title** (680, 19px, 1.1): panel headings (Sign in, Change password).
- **Body** (400, 16px, 1.4): running prose, ledes, messages.
- **Field label** (550, 15px): form labels, stacked above their inputs.
- **Meta** (400, 14px): station descriptions, down reasons, pill text, the filter label.
- **Hint** (400, 13px): field hints and footnotes.
- **Status label** (650, 11px, 0.06em, uppercase): only the station state (DOWN, RESTARTING) and the station tags (HIDDEN, PUBLIC, GATEWAY ONLY).
- **Mono** (13px for the rail host; 12px for addresses, the tally, and commands): tabular figures.

### Named Rules
**The Machine Strings Rule.** Monospace is for the host, app addresses, the hub tally, the footer's build, and `outpost` commands or usernames in `code`. Names, descriptions and prose are never mono.

**The Status Label Rule.** Uppercase tracked text is reserved for the state label and the station tags sitting beside a station name. It is never used as a heading or a label above a heading.

## Layout

A single column, phone first. Pages are capped at a 40rem measure plus gutters; the "door" pages (sign in, setup, messages) narrow to 26rem. The gutter is 20px, widening to 28px at the one breakpoint (42rem), where the h1 also steps to 32px and the page's top padding grows from 1.75rem to 2.25rem.

The hub and every station share a two-column grid: a 44px left column that holds the lamp and carries the line, and the content column, 14px away. That shared 44px column is what makes the line run straight from the lamp's centre down through every station's centre.

Rhythm: station rows are at least 72px with 13px vertical padding; panels open 1.5 to 1.75rem below what precedes them with 1.5rem of padding under their rule; form fields stack on a 1rem gap with 0.35rem between label and field. The station's meta row puts the description left and the address right-aligned, wrapping as needed.

The rail across the top holds the host (left, truncating with an ellipsis) and the account pill and sign-out pill (right, never shrinking), under a single rule.

## Elevation & Depth

Flat. Every surface sits on the same night plane; separation comes from 1px rules and from the line. The only depth in the system is the lamp's glow, and the only lifted fill is the command chip's slightly raised enamel.

### Shadow Vocabulary
- **Lamp glow** (`box-shadow: 0 0 0 6px rgba(241, 193, 145, 0.16), 0 0 30px 2px rgba(241, 193, 145, 0.4)`): the hub lamp only, over a radial fill from lamp-core to lamp.

### Named Rules
**The One Glow Rule.** Nothing casts a shadow except the lamp. Cards, buttons, inputs and stations are flat.

## Shapes

Round where the world is round, square-ish where the user works. The lamp and every station are perfect discs; the line is a 6px bar whose final stretch ends in a 3px rounded cap at the last running station. Rail controls are full pills (999px). Buttons, inputs and the skip link have gently rounded 6px corners; the command chip and the focus ring 4px; status labels and tags 3px. Borders are 1px hairlines everywhere except the station ring, which is the line's own 6px width so a station reads as a knot in the line.

The sign-in plate is the lighthouse from the Outpost header, full-bleed past the gutters and masked into the night on all four edges with linear gradients (12% / 88% horizontally, 20% / 65% vertically), so it has no visible frame.

## Components

### Buttons
Plain and certain; one filled button per form.
- **Shape:** gently rounded (6px), at least 46px tall.
- **Primary:** porcelain fill, night text, 680 weight, 0 1.1rem padding. Hover darkens to Porcelain Pressed. No transition.
- **Focus:** the global amber ring (2px, offset 3px).
- **Destructive ghost:** transparent with Signal Red Ink text and a 1px Signal Red Ink border at 60% alpha; hover lays a 12% Signal Red wash. Used for "Sign out everywhere".
- **Link as button:** a link that continues a flow (the onward link on message pages) takes the primary button style.
- **Outline:** transparent with porcelain text and a 1px field-edge border, hover turning it beam. For a secondary action that isn't destructive.
- **Disabled:** the same button at half opacity with a not-allowed cursor, sized to its words, never stretched across the column; a hint beneath says when it comes back ("Once Outpost is back").

### Pills (rail controls)
- **Style:** full pill (999px), transparent, 1px rule outline, 14px porcelain text, 44px tall.
- **Quiet:** dim text, porcelain on hover (sign out).
- **Hover:** outline turns beam teal; the fill stays empty.
- **In rows:** the same pill with a field-edge outline is every per-row control (a row's actions, its one step back, a page's Check now). One row of pills sits on a single centre line.

### Inputs / Fields
- **Style:** night fill, porcelain text, 1px field-edge border, 6px radius, 46px tall, 0.6rem 0.75rem padding. Labels stack above in field-label type.
- **Hover:** border turns beam teal.
- **Focus:** border turns lamp amber, with the amber ring tightened to a 1px offset.
- **Error:** border in Signal Red Ink when `aria-invalid`, with the error message directly under the field at fault in Signal Red Ink, 550 weight, announced as an alert, and that field focused. An error that belongs to no one field (a conflict, a store failure) sits above the form instead.
- **Asked only when needed:** a password a form needs for one change (the account page's email) shows once that change is typed, and stays when it's the field at fault. Without script it is always shown.

### Navigation
The rail: a full-width bar with a 1px rule beneath. Left, the host in 13px dim monospace (porcelain on hover), padded to a tall tap area and truncated with an ellipsis. Right, the account pill and the quiet sign-out pill. A skip link ("Skip to apps") sits above the rail off-screen and drops in as an amber tab on focus.

An admin's places (Updates, Add an app, Secrets, AI models, Mail, Theme, Logs, Event bus, each only when it's there) are one list at the foot of every page, above the footer and under a rule: 14px dim links, each led by its glyph, on an even grid, 44px tall; underlined only under a pointer, so the list reads as one menu. The page you're on is porcelain, 600, not underlined, and marked `aria-current`. They sit at the foot so the catalog still leads with the line, and any page reaches any other in one tap.

The footer carries the build and, for an admin, an "App spec" link: the service spec as published with the running release, on GitHub so an assistant on the internet can read it. It is as quiet as the build until pointed at, in the body face because it is a name, its target extended past 44px.

### The Hub (signature)
The lamp (a 44px glowing amber disc) beside the portal name in headline type, with the tally beneath in 12px beam monospace ("3 running · 1 down · 1 stopped"). The tally is status only: the one link it may carry is updates waiting ("2 updates available"); places live in the list at the foot. The lamp sits in the same 44px column as the line, which starts just below it. On door pages without the line the hub may drop the lamp (sign-in, which carries the plate instead).

### The Line and its Stations (signature)
An ordered list; each station draws the stretch of line above it, so the line ends exactly at the last running station.
- **Up:** a 26px porcelain disc in a 6px beam ring on a solid line. The whole row is one link to the app. Name, then the description, with the usage figures right-aligned on its line. The address isn't repeated: the row is its link. Hover underlines the name in beam (2px, 4px offset) and scales the station to 1.15.
- **Starting / restarting:** the disc's centre goes night with a beam core inset 3px, "half lit"; the RESTARTING label is outlined in beam; the reason is dim; the inspect command follows in a command chip; the address remains as an "open anyway" link, the one place a station shows it.
- **Down:** the ring turns Signal Red around a hollow night centre; the line through the row becomes a broken stretch (beam dashes, 7px on, 7px off) that runs on past the station to the end of its row; the DOWN label is porcelain on Signal Red Plate; the reason is in Signal Red Ink; then the command chip and the address.
- **Stopped on purpose:** a hollow night centre in a Field Edge ring on the same broken line; the STOPPED label is dim on a rule outline and the reason is dim. Someone chose this, so it spends no red. Start sits in the row, not behind Manage.
- **Order:** running first, then starting, then down, then stopped, so the broken stretches gather at the end of the line.
- **Hidden:** admins see a HIDDEN tag (dim text, rule outline) beside the name.
- **Reach:** in the same tag style, admins see PUBLIC beside an app the internet reaches through Funnel (a link to its Internet access setting, its target extended past 44px) and GATEWAY ONLY beside an app with no tailnet node of its own. The default, an app on the tailnet, carries no tag; its address already says so.
- **Solo:** a message page can show a single station on a short line to explain why an app is unavailable.

### Command chip
`outpost status <app>` in 12px porcelain monospace on Raised Enamel, 1px rule border, 4px radius, selectable as a whole with one tap.

### Confirm
Every action that changes something is a disclosure, not a modal: its pill opens a short paragraph of consequences in 14px dim, then the one porcelain button that does it, named in full ("Update Sous to v0.14.0"). Tapping the pill again cancels; a `noscript` hint says so. An error inside a confirmation keeps the error style. Its button is sized to its words, with Cancel beneath, not stretched across the column like a panel form's: a confirm is a small decision inside a row, and a full-width button would read as the panel's main action. That is deliberate.

### Disclosure chevron
A drawn 6px chevron (two 1.5px currentColor strokes, rotated 45°) at the end of a summary line; open, it turns to point up (translateY(3px), rotate(-135deg)) over 0.2s on the station's curve, and doesn't move under reduced motion. Used by the Manage pill, usage figures, settings lines, folded sections and More filters. Never a Unicode arrow.

### Manage menu
An admin's actions on a station. Every row has one, so at rest it is only the sliders mark and the chevron in dim, with no outline, pinned to the row's top right, its target extended past 44px; the word Manage is there for a screen reader. The outline comes with a hover or with it open. Where raised text pushes it onto its own line, it is the full pill again, word and outline. It opens a strip of row pills beneath a rule at the foot of the row so nothing above moves. While an action runs, the station goes half lit as when starting and the state label, outlined in beam, says what is happening. The row's focus ring then rings the name rather than the whole row, stopping short of the pill.

### Usage figures and graphs
A line of figures on a station's description line, right-aligned (14px dim, tabular), each with its sprite icon; with no description, or with the text raised, they sit on their own line under the name. The figures are the disclosure for a day of graphs beneath a rule. Graphs are drawn like the line itself: beam strokes (2px, round joins) on the night with no frame or grid, only a rule-coloured baseline, a 5px round-cap dot at the latest value, and the stretch not yet measured drawn dashed in field-edge. Every graph shares one day-wide clock. A second series is porcelain, never a second accent, and a key names each in words. Tiles sit two across, four at the breakpoint, with a wide gap so one graph's end dot can't be read as the next one's start.

### Small station mark
A 16px station for a row that isn't on the line (an AI model, the mail account): porcelain in a 4px beam ring when it works, a hollow night centre in Signal Red when apps asking get an error, a hollow field-edge ring when it's off or unset, and a hollow beam ring on its way.

### Rows and settings lines
Lists that aren't stations (secrets, sign-ins, providers) are rows under 1px rules: a row name, a 14px dim meta sentence, then a row of pills. An app's own settings sit under its Manage menu as lines that open one at a time: a 15px 600 name on the left, a dim count on the right (Signal Red Ink when something needs attention), the chevron at the end. Reference matter read once (how apps call the AI endpoint) folds the same way under a real heading.

### Apps someone can open
`.open-apps`: on the account page and a person's page, the apps someone can open, as rows under 1px rules: the app's name as a 17px 650 link on the left, and on the right a 14px dim reason ("Through the family group", "Shared with you"), with a beam "Change" link on a person's page. A non-admin with none still gets the panel, saying "None yet" and who to ask; an admin gets no list, since they open everything.

### People
`/people` is the overview: an "Invite someone" fold with its "Add someone…" toggle (open while the admin is the only person), then one row per person with a small station mark, their name linking to their page, a 14px dim meta sentence (status, last sign-in, admin, groups, email), and a row of pills for their link and Edit. A link just made shows once in an issued panel above everything: the message to send and the link, each with Copy, a Send button where there's a share sheet, and Done.

### Access tokens
Your own tokens sit in a panel on the account page; an admin's `/tokens` lists everyone's, filtered by person or app. Each token is a row: its name, a dim meta sentence (apps, made, expires, last used and from where), and Rotate. Making one or rotating one asks for your password; the secret is shown once, on the page that answers the form, with Copy.

### Connect an assistant
`/connect`, for anyone signed in, linked from the account page's Access tokens panel and an admin's places. Three panels: the apps with tools, each a row with its portal address and a Check pill whose result sits under it (green `notice` when it connects, `check-err` with the reason when not); a form for the client, apps (all ticked), expiry (90 days) and password; and what claude.ai can reach. Making one answers with a shown-once page, like a new token: the check repeated with the token, the chosen client's setup with Copy, the other clients behind a confirm, and "I've set it up" as the only way off. The token is always scoped to the apps picked, never every app.

### Person page
Everything an admin can do to one person lives on their page, in panels: Name and email (edit, and Confirm their email for one they set themselves), Access, Where they're signed in, Security keys, Password (a reset or invite link, or setting one for someone beside you) and Remove. The People list is the overview, with each person's links and an Edit kept on their row for speed.

### Logs
The one page that leaves the 40rem measure: at the breakpoint it, its rail and its footer widen to 72rem, because log output is long and wrapping it wastes the screen. App, Level and Show share one row; Stream, Lines and Containing fold under a "More filters" disclosure that opens itself when one of them is set. Lines are monospaced; at the breakpoint they become columns (time, app when showing every app, level, message, with fields beneath the message) shared down the list through a subgrid, and below it each line keeps a wrapping meta row above its message. A level is a plain 12px word in a rule outline, not a status label: dim for info, porcelain on a field-edge outline for a warning, Signal Red Ink for an error. Amber marks no level.

### Event bus
Widens like Logs, and its events are Logs lines, but it answers "is anything stuck?" before listing anything. A 14px dim summary line under the lede, behind a small station mark (lit when running), reads running · subscriptions and how many are waiting · dead letters; a count that needs attention is a link to its section, kept whole when the line wraps: dead letters in Signal Red Ink at 550, waiting in porcelain, since behind is not broken (the Logs page's warning, not its error). Rows that are read as sentences keep the 40rem measure even where the page widens.
- **Dead letters** come first because they're what an admin acts on. One row per subject and app: a small station mark in Signal Red, the subject as an h3 linking to its events, and "N dead letters" in 13px dim beside it when there's more than one; under it a dim sentence naming the app ("span didn't take these") and a link to its logs. Each dead letter is a list item on a 1px rule down its left edge: "Event <short id> · after 5 tries" or "refused: “reason”" · time, its payload, and its own **Replay…** confirm, whose paragraph says every subscriber gets it again. A list past what's shown says "Showing the newest 50 of N" and names the CLI for the rest.
- **Subscriptions:** a row each, its small station mark Signal Red with dead letters, on its way when behind, lit when caught up; the app's name, then its filter subject as a dim link to its events. The meta line counts delivered, waiting, being handled and retried in tabular figures, with a waiting or being-handled count above zero in porcelain at 550, and "up to N tries"; dead letters link back up; the durable name sits beneath in 12px.
- **Events** take the Logs filter (Subject and User with Show on one row; Type, Events (how many) and Containing under More filters, opening itself when one is set; known values offered as suggestions) and its lines with the payload as the message and type, user, `#sequence` and short event id in the fields line beneath. A replay is timed by when it went back on the bus and says "Replayed, first sent …". A payload past 240 characters folds behind its first lines with the disclosure chevron; open, the summary becomes a "Less" line. Above the list a count and **Refresh**, and the checkbox that tails live events; under it Refresh and Filters again. A filter that can't be used marks its field in error and lists nothing.
- **Send a test event** and **Storage** are reference matter, folded under real headings like settings lines.

### Updates
The page answers "what can I update?" before listing anything: a summary line (how many apps have a newer release, when that was checked) with a quiet pill to check again, and, with two or more waiting, an **Update all** pill (porcelain outline, 600 weight) that confirms like every other update. Rows are ordered by need: apps with a release waiting, running or queued; then Outpost; then apps whose check failed (14px Signal Red Ink, not bold, since nothing is down); then an "Up to date" group, a single line each with name and installed release. A finished update reads "Updated from vX" with the raw output behind "What happened".

### Security keys
The account page's **Security keys** panel follows the sign-ins list: each key a row (name, then "Added … · Last used …" in 14px dim), with a **Remove…** danger pill (the key's name in it for a screen reader) that opens a `details.confirm` holding the current password and the red ghost button "Remove <name>". Under the list, an **Add another key…** confirm holds the add form (name, current password, one porcelain button) driven by `keys.js`; with no keys yet the form stands open under an "Add a security key" heading. A new account's **Make a token…** folds under its pill, so the page isn't a stack of forms each asking for the password. **Recovery codes** follow under their own heading: the count as a hint, then a **New recovery codes…** confirm (password, then an outline button). The panel's confirms share one `name`, so one is open at a time. An error from the server shows inside the confirm it came from, opened, on that confirm's password field (`aria-invalid`); one from the browser shows above the add form, in the error style.
- **Must-not-miss line:** a sentence the reader can't afford to skim (an account that must add a key and has none; codes that are shown only once) is set in porcelain at 600 weight, with no rule, stripe or box. It is a requirement, not a failure or a status, so it spends neither red nor beam. When an account must add a key, the panel moves to the top of the page and opens with it, and nothing else on such a page links away: the places list, Back to apps and notifications are left out.
- **Recovery codes** are machine strings read back by hand: 17px porcelain mono with slight tracking, in a grid two across, each selectable whole. They are shown once, on their own page, with one onward button and no places list; printed, the page drops to black on white and the codes alone.
- **The key page** is a door page like sign-in (plate, bare hub): "Touch your security key", one porcelain **Use security key** button, and a **Use a recovery code instead…** confirm pill holding a full-width mono code field and an outline button.

### Filter
Once the line is long, a "Filter apps" search field appears above it; it is present in the markup hidden and revealed by the one external script, so the page works without it.

## Do's and Don'ts

### Do:
- **Do** draw service state on the line: solid for up, half-lit for starting, a hollow red station and a broken stretch for down.
- **Do** keep every interactive control at least 44px tall (pills 44px, buttons and inputs 46px, station rows 72px); inline links in rows keep at least a 24px target.
- **Do** separate content with 1px rules in the rule colour, never with boxes.
- **Do** put the address, host, tally and commands in monospace with tabular figures, and nothing else.
- **Do** give every destructive action the red ghost button and every primary action the porcelain button.
- **Do** keep motion to the station's hover scale and the disclosure chevron's turn (0.2s, cubic-bezier(0.16, 1, 0.3, 1)), and turn both off under `prefers-reduced-motion: reduce`.
- **Do** ship styles and scripts as files from the binary, versioned by a hash of their content, so the CSP stays `default-src 'self'`.

### Don't:
- **Don't** use amber for anything but the lamp, the focus ring, the caret, the selection, a checkbox's tick or a radio's dot, and the skip link.
- **Don't** use red for anything but a down station, destructive actions, and form errors.
- **Don't** animate the line: no pulsing stations, flowing dashes or loading shimmer.
- **Don't** put apps in cards or icon tiles; an app is a station on the line.
- **Don't** add shadows other than the lamp's glow.
- **Don't** write inline `style` attributes or inline `<script>`; the CSP forbids them.
- **Don't** fetch fonts, icons or images from anywhere; everything is embedded.
- **Don't** draw an icon as a Unicode glyph or emoji; icons come from the one sprite in the page (16-unit grid, 1.5 stroke, round caps, shown at 14px in the colour of the text beside them), always with the word for a screen reader.
- **Don't** write a colour, font or radius literal in `portal.css`; take it from a theme token, so every theme reaches it.
