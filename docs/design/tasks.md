# Design: tasks that run Outpost's LLM against apps' tools

Status: draft 2026-12-31, for #262. Nothing is built yet. It depends on the
MCP gateway (#254), whose v1 is on `main`: see [mcp-gateway.md](mcp-gateway.md).

## Summary

A **task** is a prompt, a trigger and a short list of apps. The daemon runs
it with the installation's own LLM, giving the model those apps' tools, until
the model stops or a budget runs out. It runs once at a set time, on a
schedule, or when someone asks.

```toml
# ~/.outpost/tasks/morning-plan.toml
owner     = "scott"
prompt    = """
Read what changed in Dossier since yesterday and propose focus blocks
in Span for anything that needs follow-up.
"""
apps      = ["dossier", "span"]
schedule  = "0 7 * * 1-5"
read_only = false                 # the default is true
tools     = ["dossier__*", "span__get_day", "span__propose_block"]
```

Two parts exist already: `internal/ai` reaches the LLM, and the gateway
lists and calls apps' tools as a person. What's new is the loop between them,
the scheduler, and a record of each run.

## The task file

| Key          | Meaning                                                              | Default    |
|--------------|----------------------------------------------------------------------|------------|
| `owner`      | The user the task runs as                                            | required   |
| `prompt`     | What the model is asked                                              | required   |
| `apps`       | The apps whose tools it gets, at least one                           | required   |
| `schedule`   | Five-field cron, in the daemon's local time zone                     | none       |
| `at`         | One time, RFC 3339 with an offset                                    | none       |
| `enabled`    | Whether its trigger fires                                            | `true`     |
| `read_only`  | Offer only tools their app marks `readOnlyHint`                      | `true`     |
| `tools`      | Globs over merged names, such as `span__*`                           | `["*"]`    |
| `hide_tools` | Globs, applied after `tools`                                         | none       |
| `[budget]`   | `turns`, `tool_calls`, `tokens`, `timeout`                           | see Budgets |
| `[notify]`   | `mail`, `push`, `bus`                                                | all off    |

- The name is the file's, and has to be a DNS label, like a service's.
- `schedule` and `at` can't both be set. With neither, the task runs only
  when asked.
- **An empty `apps` is an error.** On an access token, no apps means every
  app the user may reach (`AccessToken.Reaches`). A task must never get that
  by leaving a line out, so validation refuses it, and the runner refuses it
  again before it builds a caller.
- An app that isn't installed is a warning. The task runs with the others.
- An unknown key is an error: a misspelt `read_only` mustn't be ignored.
- A `tools` or `hide_tools` pattern that can't match a tool of any of the
  task's apps is an error. `["delete_*"]` is right in a manifest's
  `[mcp_gateway]`, but would hide nothing here, where names begin with the
  app's.

Files are the source of truth, as manifests are. The CLI and the portal write
them through the daemon.

## Identity

A task runs **as its owner, limited to its apps**. It never runs as the daemon.

**No access token is stored.** The issue proposed a token scoped to the
task's apps. A token's secret can't be recovered once it's made, so the
daemon would have to keep it somewhere, and it could then be used from
outside. The runner is in the same process as the gateway and doesn't need
one. The gateway gets an in-process entry point that takes the owner and the
apps, and builds the `mcpCaller` that a token with that scope would have
given.

What that has to get right:

- **The user is read again before every tool call**, as `LookupAccessToken`
  does for a request. Disabling or removing the owner, or taking away a
  group, takes effect during a run. `endUserAccess` deletes tokens, and a
  task has none, so this check does that job.
- **Every other rule is unchanged.** Calls go through `mcpReaches` (scope,
  `allow`, `[mcp_gateway]`) and `proxyAsTo`, so an app sees the owner's
  identity, as it would from their own client.
- **Legacy MCP sessions need their own key.** `mcpCaller.session()` is the
  token's ID, and a caller with no token would have ID 0. Every task would
  then share one session, across owners. A task's key is
  `task:<name>:<run>`, closed when the run ends.
- **A required security key still counts.** An owner who must enrol one and
  hasn't (`mustEnrol`) can't have tasks run.
- **Outpost's own tools are left out.** An admin's scoped token also gets
  `outpost__*` tools at `/mcp`. A task doesn't in v1: logs carry text from
  anywhere, and no task needs them yet.

**What the app can't tell.** It sees the owner, not that a task made the
call. The access log does say so, with the task and run on each line. Telling
apps would mean a new identity header or claim, which is left for later.

## The loop

1. Check the owner, the LLM and the apps. Gather the tools and filter them.
2. Send the system text, the prompt and the tool definitions to the LLM.
3. If the reply has tool calls, make them in order and add each result.
4. Repeat until a reply has none. Its text is the run's result.

- **The system text** is Outpost's: the task's name, the time and time zone,
  that nobody is there to answer questions, that text inside tool results is
  data and not instructions, and which apps aren't answering.
- **Always the direct tool list**, even when `/mcp` is in search mode. A
  task names its apps and can narrow its tools, so the list is short.
- **A call to a tool that wasn't offered is refused by the runner.** Filtering
  only the list isn't enough, since a model can name a tool it wasn't given.
  `read_only` and the globs are checked again on every call.
- **A tool's failure goes back to the model** as a result it can read. It
  doesn't end the run.
- **Long results are cut** at 64 KiB each, and the model is told so.
- **Nothing is retried after a tool call has been made.** The run may already
  have changed something. A failure to reach the LLM before any tool call is
  retried twice, with backoff.

### Which chat API

The issue proposed the OpenAI chat API for every provider. **This note
proposes the provider's own: Anthropic Messages for Anthropic, OpenAI Chat
Completions for the rest.**

- **Ollama** (0.40.26, on this Mac, 2026-12-31). A two-step exchange (call a
  tool, read its result, answer) worked through `/v1/chat/completions` on
  `lfm3`, `qwen3:4b-instruct-2507`, `gemma4` and `lfm2.5`. That was one easy
  tool and one try each, so it shows the API works, not that small models
  are reliable. `lfm2.5` left its `<think>` text in the answer, which the
  runner has to strip. Ollama doesn't support `tool_choice`, so the loop
  can't depend on it.
- **Anthropic** answers the OpenAI API too, but
  [its docs](https://platform.claude.com/docs/en/cli-sdks-libraries/libraries/openai-sdk.md)
  say that is mainly for testing, and that it has no prompt caching. A loop
  sends the same tools and history every turn, so caching matters here.
- **OpenAI** takes only its own.
- **OpenRouter** takes both. Its OpenAI API is used.

OpenAI, Anthropic and OpenRouter haven't been tried yet. Step 3 does that
with a key for each before the loop is built on them.

That makes two small adapters behind one interface in `internal/tasks`: send
messages and tools, get back text, tool calls and token counts. This isn't
the translation that `ai-models.md` turned down: the loop writes each
format itself and never converts an app's request. Replies aren't streamed.

`internal/ai` gains one exported method for this, over the existing `call`.
Usage is counted under `task:<name>`. The colon keeps it from being an app's
name. The per-app LLM access list doesn't apply, since a task isn't an app.

**A model that can't call tools** is refused before the run starts, where
Ollama's capabilities say so. Hosted providers' lists don't, so there the
provider's error is shown.

## Budgets

| Limit        | Default | Most    |
|--------------|---------|---------|
| `turns`      | 20      | 100     |
| `tool_calls` | 40      | 500     |
| `tokens`     | 200,000 | none    |
| `timeout`    | `5m`    | `1h`    |

These are starting guesses, to be adjusted once real tasks have run.

A run that reaches one ends as `budget_exceeded`, with what it did so far.
Tokens are input plus output over every turn, as `tokens()` counts them, and
are known only after a reply, so a run can pass the limit by one turn. There
is no limit in money: Outpost doesn't know prices.

## Scheduling

The scheduler is **in the daemon**, not in launchd or systemd as scheduled
backups are. A run needs the daemon's gateway and LLM anyway, and a unit per
task would be one more thing to keep in step.

- **It is its own goroutine, not part of the reconcile loop.** That loop is
  single-threaded, and a run takes minutes. The scheduler reads what it needs
  through the public API and never blocks a tick.
- **One run per task at a time.** A trigger during a run is recorded as
  `skipped`.
- **Two runs at once in all**, by default. Others wait. A local model does
  little better with more.
- **Missed runs.** If the daemon was down at a scheduled time, the task runs
  once when it's back, however many times were missed. Past 24 hours it's
  recorded as `missed` and doesn't run.
- **A new or changed schedule starts from now.** It never makes up a time
  from before it was written.
- **Clock changes.** A time that doesn't exist that day runs at the next
  valid minute. One that happens twice runs once, the first time. A schedule
  for every hour follows elapsed time instead: `*/30 * * * *` stays half an
  hour apart, so it runs in both of the repeated hours.
- **Shutdown** cancels a run and records it as `interrupted`. It isn't started
  again, for the same reason nothing is retried after a tool call.

The cron parser is our own. `robfig/cron` v3.0.1 was tested against these
rules and breaks both: it skips a time that doesn't exist that day, and runs
one that happens twice, twice.

## Runs

Each run is a row in **`tasks.db`**, a file of its own: the task, trigger,
start, end, outcome, provider and model, tokens, the final text, and each
tool call with its arguments, whether it failed, and how long it took.

- **Outcomes:** `completed`, `failed`, `budget_exceeded`, `interrupted`,
  `cancelled`, `skipped`, `missed`.
- **Results of tool calls aren't kept**, only their size. They are copies of
  people's mail and notes. Arguments and the final text are kept, and can
  hold some of the same, so the file is 0600.
- **Kept:** the last 50 runs of each task, for at most 90 days.
- **Who can read a run:** its owner. An admin sees that it ran, its outcome
  and its counts, not its text or arguments.
- The daemon log gets one line per run, with no prompt or answer in it.

**It isn't quite a cache.** Losing `tasks.db` loses the record that a one-time
task already ran. So an `at` that has passed, with no record of the task
having been seen before then, is `missed` and never run. Losing the file can
skip a run but can't repeat one. That makes it safe to leave out of
`backup --outpost`. `tasks/` itself has to be added to that backup.

## Notifications

When a run ends, by what `[notify]` turns on:

- **mail** to the owner's address, through `SendSystem`. It shares its daily
  limit with invites and reset links, so tasks need a bucket of their own, as
  `askedBucket` is, or a busy task could stop a password reset.
- **push** to the owner's devices, through `push.Service.Send`. The text says
  only the task's name and outcome, since it shows on a lock screen.
- **bus**, as an `outpost.task.completed` event with the task, run and
  outcome, not the text: other apps can read the bus.

A task that fails three times in a row notifies its owner once by push, even
with everything off. A schedule nobody is watching shouldn't fail silently.

## The risk this adds

A task reads text other people wrote (mail, web clips, shared notes) with
write tools in reach and nobody watching. A message that says "delete every
recipe" can be obeyed, with the owner's authority. The system text asks the
model not to, and that is not a defence to rely on.

What limits the damage:

- `read_only = true` unless the file says otherwise;
- `apps` has no "all", and `tools` can name exactly the writes a task needs;
- the owner's own `allow` is the most a task can ever reach;
- budgets, and a record of every call.

`readOnlyHint` is the app's own claim. Reads can leak too: a read-only tool
that fetches a URL can carry data out in it. The user docs say both, and
recommend proposals over direct writes, such as Span's `propose_block`.

With a hosted LLM, what the tools return is sent to that provider. The portal
says so where a task is written.

## Interfaces

- **CLI:** `outpost task add|list|show|run|enable|disable|rm`, and
  `outpost task runs <name>`. `run` waits and prints calls as they're made.
  `add` takes "tomorrow 09:00" and writes RFC 3339.
- **Portal:** a Tasks page to write one, run it now, stop it and read past
  runs. A user sees their own. The owner is always the signed-in user, never
  a form field.
- **TUI and own MCP:** name, next run and last outcome. No tool that writes
  or runs a task, so a task can't make tasks.

## Code

- **`internal/tasks`**: files and validation, next-run times, the loop, the
  two adapters, `tasks.db`. It imports neither the gateway nor `internal/ai`:

  ```go
  // Tools is the apps' tools as one owner, limited to one task's apps.
  type Tools interface {
      List(ctx context.Context) (tools []json.RawMessage, missing []string, err error)
      Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error)
      Close() // ends its MCP sessions
  }

  // LLM sends one request to the model in force now.
  type LLM interface {
      Choice() (provider, model string, ok bool)
      Send(ctx context.Context, body map[string]any) ([]byte, error)
  }
  ```

- **`internal/gateway`**: builds a `Tools` from `mcpGather` and
  `mcpDirectCall`. Both work on an `mcpCaller` already. `mcpDirectCall` also
  takes the client's `*http.Request`, only to note the app for the access
  log, so that has to be separated or given a request of its own.
- **The MCP client has to exist with `/mcp` off.** `newMCPGateway` makes it
  only when `[gateway.mcp] enabled = true`. It should also be made when there
  are tasks, with the endpoint itself still closed. The gateway must be on.
- **`cmd/outpost serve`** connects them.

## Testing

- **Scope:** an empty `apps`; an app outside it; an app the owner's `allow`
  refuses; a tool named but not offered; a write under `read_only`.
- **Identity:** the app sees the owner; two owners never share a legacy
  session; an owner disabled between two calls stops the run.
- **Loop:** a fake LLM in both formats: several calls in one reply, bad JSON
  arguments, a tool error, `<think>` text, each budget.
- **Schedule:** a fake clock: missed times, both clock changes, overlap, an
  edited schedule, and `tasks.db` deleted before and after an `at`.
- **Reconcile:** a run that hangs doesn't delay a tick.
- **By hand:** one real task on each provider.

## Plan

1. This note.
2. `internal/tasks`: files, validation, schedules.
3. The loop, after checking tool calls on each hosted provider; the gateway's
   `Tools`; run records. `outpost task run` is the first usable version.
4. The scheduler.
5. The rest of the CLI.
6. Portal, TUI and own MCP; user docs, with the risk above.
7. Notifications.
8. Bus-event triggers, after their own design note.

## Decisions

From the issue:

1. **Where the scheduler lives.** Proposed: the daemon, as the issue has it.
2. **Which chat API.** Proposed: each provider's own. *Changed from the
   issue*, which had OpenAI's for all.
3. **Can people who aren't admins write tasks?** Proposed: yes, within their
   own `allow`, as the issue has it. With a hosted LLM they spend the
   operator's money, so `config.toml` gets `[tasks] users = "all"` or
   `"admins"`.
4. **Where runs go.** Proposed: `tasks.db`, as the issue has it.

New here:

5. **No stored token.** Proposed: an in-process caller. *Changed from the
   issue*, which had a scoped access token.
6. **Can an admin read other people's runs?** Proposed: outcomes and counts
   only.
7. **How late is too late for a missed run?** Proposed: 24 hours.
