# Shared services

What Outpost provides to the apps it runs: secrets, AI models, mail, notifications and the event bus.

## Secrets

API keys and other credentials don't have to sit in a manifest's `env`, where
anything that reads `~/.outpost/services/` sees them and changing one means
editing files. A secret is kept by the daemon instead and handed to services as
an environment variable:

```sh
outpost secret set openai-key --service tasking   # prompts for the value
outpost secret set sentry-dsn --global --value-stdin < dsn.txt
outpost secret list
```

A secret has a name, the variable it becomes (by default the name in upper
case, `openai-key` → `OPENAI_KEY`) and a value. It reaches a service through a
binding: to that service by name, or `--global` to every service. A secret bound
to a service by name wins over a global one for the same variable, so one app
can have its own key while the rest share one. Two secrets for one variable
can't be bound at the same level. A secret also wins over the manifest's own
`env` for the same variable, and the daemon logs that it did; `OUTPOST_`
variables, and `PATH`, `HOME` and the like, can't be secrets.

**Rotating restarts what uses it.** `outpost secret set` on a secret that
exists replaces its value. The supervisor notices on its next tick and restarts
every running service that gets it, since a process only reads its environment
once and the point of rotating is that the old value stops working. Binding,
unbinding and removing restart the services they affect the same way; a service
you stopped stays stopped and picks the change up when it next starts.

**From the portal.** With the [login gateway](gateway.md#the-login-gateway) on, an admin
sets an app's own secrets under that app's **Manage** menu in the catalog: add
one for it, replace a value by pasting a new one, or take one away. Secrets
given to every app are on the **Secrets** page, linked from the catalog, which
also lists any no app gets. Each change goes in the gateway's activity feed
with who made it, never with a value.

**Values go in, never out.** Nothing reads a value back: not the page, not
`outpost secret list`, not the control socket. To check one, look at what the
service received. Values are typed at a prompt with no echo or piped in, never
put on the command line.

Secrets live in `secrets.db`, sealed with AES-256-GCM under a key in
`secrets.key` beside it, both mode `0600`. That keeps a copy of the database on
its own, such as a stray backup, from giving the values away. It isn't a wall
between local processes: anything running as you can read both files, and every
service runs as you (see [What Outpost trusts](gateway.md#what-outpost-trusts)). Back the
two files up together; without the key, the database is unreadable, and the
daemon refuses to start rather than make a new key and lose them.

## AI models

Apps can use AI without each one choosing a model, pointing at a server and
holding a key. Outpost has one **LLM**, which generates text, and one
**System 1** model, which answers typed questions about an input with
probabilities in a single pass. Each comes from one provider:

| Provider | LLM | System 1 | Key |
|---|---|---|---|
| [Ollama](https://ollama.com), on this machine | Gemma 4, Qwen 3, … | Laya | none |
| OpenAI | GPT models | `gpt-6-luna`, through its Decisions API | yes |
| Anthropic | Claude models | — | yes |
| OpenRouter | its 380 or so chat models | its decision models: Jev, Liquid d1, … | yes |
| TypeSafe | — | Jev | yes |

Every app reaches them through Outpost, never the provider directly:

```
OUTPOST_AI_URL=http://127.0.0.1:47901
OUTPOST_AI_TOKEN=oai_…            # each app its own
```

An app calls the API it already speaks, with its SDK's base URL pointed at
Outpost and the token as the API key, and asks for `llm` or `system1`:

| API | Base URL | Model |
|---|---|---|
| OpenAI Chat Completions | `$OUTPOST_AI_URL/openai/v1` | `llm` |
| Anthropic Messages | `$OUTPOST_AI_URL/anthropic` | `llm` |
| System 1 | `POST $OUTPOST_AI_URL/systemone/v1/systemone` | `system1` |

Outpost replaces the `model` an app sends with the one chosen now, adds the
provider's key, and sends the request on, so changing the model, or the
provider, reaches every app on its next request with nothing restarted. Two
combinations need more than that:

- **OpenAI doesn't take the Anthropic Messages API.** While the LLM is an
  OpenAI model, an app calling `/anthropic` gets a 400 telling it to use
  `/openai/v1/chat/completions`; the page and `outpost ai` warn about this.
  Every other LLM provider takes both APIs.
- **OpenAI's decision model speaks its own Decisions API.** Apps still send
  System 1; Outpost translates the questions there and the answers back.

`outpost-service-spec.md` §15 has the app's side: the endpoints, worked
calls, the System 1 request and answer, and errors.

**Choosing them.** Either in `config.toml`:

```toml
[ai]
llm              = "claude-haiku-5-5"
llm_provider     = "anthropic"          # unset is ollama
system1          = "laya:latest"
# system1_provider = "ollama"
# llm_apps       = ["sous", "tasking"]  # unset is every app; [] is none
# system1_apps   = ["tasking"]
# ollama_url     = "http://127.0.0.1:11434"
# listen         = "127.0.0.1:47901"

# Only to move a provider, or keep its key under another secret's name:
# [ai.openai]
# base_url       = "https://my-proxy.example/openai"
# api_key_secret = "openai-api-key"
```

or, with the [login gateway](gateway.md#the-login-gateway) on, on the admin-only **AI
models** page, which wins over the file, the same as an app's Internet access
setting does for Funnel. What each app may use, its token and what it has asked
for are under the app's **Manage** menu in the catalog. For each kind it offers:

- **Ollama's models** each time the page loads, sorted by what Ollama says
  each can do: `completion` for an LLM and `decision` for System 1, so Laya
  can't be picked as the LLM or Gemma as System 1;
- **each hosted provider's models,** from its own model list, kept for ten
  minutes, to search and pick from. OpenAI's decision model and TypeSafe's Jev
  have no list, so their usual names are suggested and any model ID can be
  typed in.

Saving checks the model is in the provider's list, when there is one; if the
list can't be had, nothing is saved. **Test** sends the model one small
request and shows the reply. "Use config.toml's" forgets the page's choice.

From the CLI:

```sh
outpost ai key anthropic                         # prompts for the key, hidden
outpost ai set llm claude-haiku-5-5 --provider anthropic
outpost ai set system1 typesafe/jev-1.14 --provider openrouter
outpost ai apps llm sous tasking                 # or --all, --none, --reset
outpost ai test llm
```

**Keys.** A hosted provider's key is entered on the page's Providers section
or with `outpost ai key <provider>`, and kept as a secret in `secrets.db`
(`openai-api-key` and so on), so it's sealed, shown on the Secrets page and
replaceable there. It isn't given to any app: Outpost adds it to each request
itself, so a key never sits in an app's environment or logs. Replacing it
takes effect on the next request.

**Which apps may use each.** Hosted models cost money per request, so each
kind can be given to every app, which is the default, or to the apps you
choose, on the page's **Apps…** or with `outpost ai apps`. An app left out
gets a 403 saying so, and isn't shown the model in `/openai/v1/models`.
Every app still gets the variables either way.

Outpost doesn't pull Ollama models. Run `ollama pull` yourself; if a chosen
model is later removed, or a provider stops listing it, the page and
`outpost ai` say so, the daemon logs it at start, and apps get a 503 naming
it until you choose another.

**What's counted.** Each request is one line in the daemon's log: the app,
the kind, the provider and model, the status, the time taken and the tokens.
Prompts and replies are never logged. The page and `outpost ai` show each
app's requests, failures and tokens since the daemon started. Changes go in
the gateway's activity feed, a key only as having changed.

**Tokens.** An app's token is derived from its name and a key in `ai.db`, so
it is the same every time the app starts, across daemon restarts too, and
nothing that can be read back is stored. **New token** on the page, or
`outpost ai regenerate <app>`, replaces it and restarts that app; the old one
stops working at once. The token is how Outpost tells apps apart, for
counting and for who may use what.

The endpoint listens on loopback only. It isn't on the tailnet, behind the
gateway or reachable through Funnel. The design is in
`docs/design/ai-models.md`.

## Mail

Apps can get and send email through one Gmail account, each at its own
**plus address**: mail to `you+yarr@gmail.com` is Yarr's, and so is mail to
`you+k7q2@gmail.com` when `k7q2` is a random alias made for Yarr. Outpost
checks the inbox every minute over IMAP, keeps each routed message for its
app, labels it `Outpost/<app>` in Gmail and archives it. Mail to no route is
never opened or moved.

Every app is started with:

```
OUTPOST_MAIL_URL=http://127.0.0.1:47902
OUTPOST_MAIL_TOKEN=omail_…        # each app its own
```

and reads its mail at `GET $OUTPOST_MAIL_URL/v1/messages`, and sends at
`POST /v1/send` if it's been allowed to. Each address also has an **Atom
feed**, so a feed reader subscribes to the newsletters sent to it: give a
newsletter `you+k7q2@gmail.com`, paste that alias's feed link into Yarr, and
each issue arrives as an article, with no change to Yarr.
`outpost-service-spec.md` §16 has the app's side.

**Setting it up.** Turn on 2-Step Verification for the Google account, make an
[app password](https://myaccount.google.com/apppasswords), and enter the
address and app password on the admin-only **Mail** page, which tries the
login before saving it, and lists every app with who may send as you. The password is kept
as the secret `gmail-app-password` in `secrets.db`, never given to an app. Or,
without the portal:

```toml
[mail]
address = "you@gmail.com"
# password_secret = "gmail-app-password"   # set it with: outpost secret set gmail-app-password
# poll   = "1m"
# imap   = "imap.gmail.com:993"
# smtp   = "smtp.gmail.com:587"
# listen = "127.0.0.1:47902"
```

**Per app,** under its **Manage** menu in the catalog: its addresses and their
feed links, **New address…** to make an alias with a note saying what it's
for, **Remove…** to retire one, whether it may **send** (off by default; up to
100 messages a day, from its own address, so replies route back to it), and
its token. An app's inbox keeps its newest 500 messages.

## Notifications

With the login gateway on, Outpost and its apps can put a notification on
people's devices through standard Web Push: Safari on a Mac, Outpost added to
an iPhone or iPad's Home Screen, Chrome and Firefox. There's no Apple
developer account or Firebase project to set up.

**Turning them on** is each person's own doing, on their **Account** page:
**Turn on notifications** on each device, then choose which apps may send
them. On iPhone and iPad, add the portal to the Home Screen first (Share,
then Add to Home Screen), open it from there and sign in; iOS gives web
notifications only to an installed app. **Send a test notification** checks a
device end to end.

A device gets notifications while it's signed in. Signing it out, from the
account page's list of sign-ins or with **Sign out everywhere**, stops them.

**What sends them.** Outpost tells every admin when it gives up restarting an
app. Every app is started with:

```
OUTPOST_PUSH_URL=http://127.0.0.1:47903
OUTPOST_PUSH_TOKEN=opush_…        # each app its own
```

and sends with `POST $OUTPOST_PUSH_URL/v1/send`, naming users, not devices.
Apps can also publish CloudEvents under `outpost.<app>.notification.created`
on the [event bus](#event-bus), which the push service subscribes to with
deduplication on CloudEvents `id`.
Only users who can open the app receive its notifications, and an app may send
300 an hour. `outpost-service-spec.md` §17 and §19 have the app's side.

**Setting it up.** Nothing to do when `public_url` is https: push services are
given it as the contact for this server. With an http portal, give them an
address instead, though browsers only allow notifications on an https page
or `localhost`:

```toml
[push]
contact = "mailto:you@example.com"
# listen = "127.0.0.1:47903"
```

`push.db` holds the key every subscription was made against. Keep it in your
backups: if it's lost, everyone has to turn notifications on again.

## Event bus

Outpost embeds a NATS server with JetStream so managed apps can exchange
durable CloudEvents 1.0 messages without running an external broker. An app
declares what it publishes and subscribes to under `[bus]` in its manifest;
[the service contract](../outpost-service-spec.md) §19 says how an app uses it,
and `docs/design/bus.md` how it's built.

Every app is started with:

```
OUTPOST_BUS_URL=nats://127.0.0.1:47904
OUTPOST_BUS_CREDS=~/.outpost/bus/creds/<app>.creds
OUTPOST_APP=<app>
```

Each app's `.creds` file lets it publish only the events declared under
`[bus] publishes` in its manifest, plus `outpost.<app>.notification.created`
for push notifications, and consume only from the subjects declared under
`[bus] subscribes`; undeclared publishes, undeclared subscriptions and
dynamic consumers are rejected by the broker. An app with no `[bus]` can send
notifications and nothing else.
`outpost add` copies the `[bus]` from a release's `outpost.toml` into the
manifest it writes, and says what it grants. `outpost update` never changes
`[bus]`. If a new release declares a different one, update prints that release's
table and leaves it to you to paste it in and run `outpost apply`.
New credentials are minted when the daemon restarts and when an app's `[bus]`
changes, and the app is restarted to pick them up. An app's name has to be
letters, digits, `-` or `_` (and not `dlq`) for it to get the bus.

Events are kept for 7 days. Each declared subscription gets a durable
consumer, which has 30 seconds to acknowledge an event before it's delivered
again. By default an event over 1 MiB is refused, the event stream is capped
at 1 GiB and the dead-letter stream at 256 MiB; past its cap, a stream drops
its oldest first. All three can be changed under `[bus]`, below.

**Dead letters.** An event an app fails to take in 5 tries, or refuses
outright with a reason (`TermWithReason`), moves to `outpost.dlq.<app>`. A
dead letter keeps the event as it was sent, which app and subscription
failed it, how many tries it had, when, and the app's reason if it gave one.
Replaying one puts the event back on the bus as it was sent and takes it
out of the dead letters. Every app subscribed to its subject gets it again,
not only the one that failed it; apps are expected to skip an event id
they've already handled (§19 of the contract), so the others should ignore
it. Fix whatever made the app fail it first, or it comes straight back. A
replayed event is marked as one on `/bus`, and carries `replayed_from` in the
API and `outpost bus events --json`.

Every bus capability (listing streams, browsing and searching events, live
tailing, inspecting subscriptions and how far behind they are, viewing and
replaying dead letters, and publishing a test event) is in each of:

- **the CLI**: `outpost bus …` (see [CLI](cli.md#cli)).
- **the dashboard**: the **Bus** tab, and the `Event Bus` commands in the
  `:` palette; `t` tails, `f` filters, `p` publishes, `r` replays the
  selected dead letter.
- **the portal**: an admin's **Event bus** page, `/bus`. It shows what
  needs attention first: dead letters grouped by subject and app, then each
  subscription with its waiting and being-handled counts (marked when it's
  behind), then the events, filtered by subject (`*` for one word, `>` for
  the rest), user, type, text and count, with a live tail. A test event and
  the streams' storage are folded below.
- **a JSON API** on the portal, under `/.outpost/api/bus/`:
  - `GET streams`: `{"running":…,"streams":[…]}`, each stream's subjects,
    events, bytes, subscriptions and retention.
  - `GET events`, with `stream`, `subject`, `user`, `type`, `q`, `since`,
    `until` (RFC 3339 or a length of time such as `15m`) and `limit` (default
    50, up to 500): `{"events":[…]}`, each with its `stream`, `sequence`,
    `subject`, `published_at`, `replayed_from` if it's a replay, and `event`,
    the CloudEvent.
  - `GET tail`, with `subject` (default `outpost.>`), `limit` (up to 500)
    and `timeout` (up to 30s): Server-Sent Events, one `cloudevent` per
    event, shaped like `events`'s.
  - `GET consumers`, with `stream`: `{"consumers":[…]}`, each with its
    `name`, `app`, `filter_subject`, `delivered`, `num_pending`,
    `num_ack_pending`, `num_redelivered` and `max_deliver`.
  - `GET dlq`, with `app` and `limit` (default 50): `{"entries":[…]}`, each
    with its `id`, `app`, `consumer`, `original_subject`, `deliveries`,
    `failed_at`, `reason` if the app gave one, and `event`.

    A browse of `events` or `dlq` reads for at most 5 seconds. If it runs out
    of time it answers with what it found and
    `"partial":{"stream":…,"through":N}`: messages older than sequence `N`
    weren't searched. A narrower subject or time range searches further.
  - `POST dlq/replay` with `{"id":"…"}`, a dead letter's `id` or its event's.
  - `POST publish` with `{"subject":…,"data":…}`, and optionally `user`,
    `type`, `source` and `subject_id`. The subject has to be an app's
    (`outpost.<app>.<object>.<action>`), never a wildcard or `outpost.dlq.*`.
- **an MCP server**: `POST /.outpost/mcp`, with the tools `bus_streams`,
  `bus_events`, `bus_tail` (up to 100 events or 30 seconds),
  `bus_consumers`, `bus_dlq_list`, `bus_dlq_replay` and `bus_publish`.

Events hold whatever apps send, and a test event reaches real apps, so only
admins use the bus from outside. The page takes an admin's portal session,
and its forms refuse a request from another site. The API's `GET`s take an
admin's session or an admin's access token; its `POST`s take only a token,
since a cookie would let another site's form send one. The MCP tools take
only a token. In each, a token made for some apps, or for the internet, is
refused: the bus carries every app's events.

Configure it in `~/.outpost/config.toml` if needed:

```toml
[bus]
# listen = "127.0.0.1:47904"   # loopback, with a fixed port
# retention_days = 7           # 1 to 365
# max_deliver = 5              # tries before a dead letter, 1 to 100
# max_events_mb = 1024         # disk for stored events, in MiB; the oldest go first past it
# max_dead_letter_mb = 256     # the same for dead letters
# max_event_kb = 1024          # the largest one event may be, in KiB, up to 8192
```

A changed cap takes effect at the next daemon restart.

If the bus can't start, for instance because its port is taken, the daemon
says so and runs on without it: apps get no `OUTPOST_BUS_*` variables until
it's fixed and the daemon restarts. Go apps can test against an in-process
bus with `github.com/sroberts/outpost/pkg/bustest`.
