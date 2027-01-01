# Operations: memory, metrics, start

## Memory

| Part | Memory | Default limit | Set with |
|---|---|---|---|
| controller | 128 MiB + 16 MiB per running session: 10 sessions `288Mi`, 25 `528Mi`, 50 `928Mi`, 100 `1728Mi` | `512Mi`, 24 sessions | `controller.resources.limits.memory` |
| API, each copy | does not grow with running sessions: 20 MiB idle. Grows with Session objects (30 MiB with 2000), refused requests in a flood (60 MiB), open event streams (at most 32), request bodies, and the chat calls, at most 64 at a time with bodies of 16 MiB together, each until its answer, a page of 256 KiB of text or one message, is written | `1Gi` | `api.resources.limits.memory` and `api.goMemLimit` |
| MCP gateway, each copy | does not grow with running sessions: 25 MiB idle, 30 MiB with 2000 Session objects. Grows with the messages it works on, up to 352 MiB | `1Gi` | `mcpGateway.resources.limits.memory` |
| webhook, each copy | grows with the events it works on: parsed, dense JSON such as `[{},{}]` or `[0,0]` takes about 45 times its size. Floods of large events, one after the other into one copy, took up to 2.6 GiB. With `1Gi` one request of 25 MB ran it out of memory | `3Gi` | `webhook.resources.limits.memory` |
| session pod, agent container | what Claude Code and its tools need | `4Gi` (request `1Gi`) | `spec.harness.resources` of the `Agent` |
| session pod, proxy container | the sidecar with the tokens | `256Mi` (request `96Mi`) | `spec.proxy.resources` of the `Agent` |

- The figure of the controller is for the time when object storage fails: every session then
  holds its unarchived events. While it works, 50 sessions took under 100 MiB. It was measured
  with up to 50 sessions; 100 is the same sum, not a measurement.
- A webhook copy takes in up to 128 MiB of bodies at once and parses and stores 32 MiB of them at
  a time. A body waits up to 5 s for room in each, then it is answered 503 and the sender has to
  send it again: GitHub does not repeat a delivery by itself. A sender without a login that keeps
  really sending more than a copy takes in can make real events fail with 503. With a limit below
  `3Gi` a flood of large events can get a copy killed.
- `GOMEMLIMIT` of the controller, the gateway and the webhook follows their limit by itself. That of the API
  does not: raise `api.goMemLimit` with its limit.
- The controller spools transcripts in `controller.tmpSizeLimit`: it has to fit the running
  sessions times the size of their transcripts.
- `resources` of an `Agent` replaces the default requests and limits as a whole.

## Metrics

The controller serves the business metrics on port 8081 at `/metrics`. Only the leader answers
with them, and it asks the database at most every 10 seconds. The counters are kept in PostgreSQL,
so a restart loses and doubles nothing. With the chart, `metrics.serviceMonitor.enabled` has
Prometheus scrape them.

`pool` and `agent` are `namespace/name`; a session without a pool has the pool `none`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `aaso_queue_items` | gauge | `pool`, `state` (`queued`, `claimed`) | Items in the queue |
| `aaso_queue_oldest_wait_seconds` | gauge | `pool` | How long the oldest item waits for its first start, [handoffs](usage.md#the-session-that-follows) left out |
| `aaso_queue_wait_seconds` | histogram | `pool`, `kind` (`new`, `resume`) | Wait until the first start, [handoffs](usage.md#the-session-that-follows) left out |
| `aaso_sessions` | gauge | `pool`, `phase` | Sessions that exist |
| `aaso_sessions_above_hard` | gauge | `pool` | Running Sessions [asked to close](usage.md#close-themselves) whose login is above `hard`; absent without one. Idle ones are ended at once, so what stays is busy |
| `aaso_runs_total` | counter | `pool`, `agent`, `reason` | Ended runs: `idle`, `self_closed`, `usage_limit`, `run_max`, `token_max`, `stopped`, `claude_died`, `boot_failed`, `never_started`, `interrupted`, `aborted`, `lost` |
| `aaso_oldest_turn_seconds` | gauge | `pool`, `agent` | How long the oldest running turn takes; absent without one |
| `aaso_turns_total` | counter | `pool`, `agent`, `result` (`completed`, `failed`, `interrupted`) | Ended turns of the main agent |
| `aaso_turn_duration_seconds` | histogram | `agent` | Duration of those turns |
| `aaso_tokens_total` | counter | `agent`, `model`, `type` (`input`, `output`, `cache_read`, `cache_creation`), `subagent_type` | Tokens, subagents included |
| `aaso_tool_calls_total` | counter | `agent`, `tool`, `result` (`ok`, `error`) | Finished tool calls, subagents included |
| `aaso_nudges_total` | counter | `pool`, `agent`, `nudge` (a name of `spec.nudges` of the Agent, else `other`) | [Nudges](agents.md#nudges) |
| `aaso_compactions_total` | counter | `agent`, `kind` (`main`, `subagent`) | Compactions |
| `aaso_context_peak_tokens` | histogram | `agent`, `kind` | Highest [context](api.md#context) of each agent of an ended run |
| `aaso_context_tokens` | gauge | `pool`, `agent`, `session`, `subagent`, `type`, `model` | Context of each agent of a running session, and of one that just ended, until its Session is removed (about 20 seconds); off by default |
| `aaso_context_window_tokens` | gauge | the same | Context window of its model, absent while unknown |
| `aaso_agent_info` | gauge | `agent`, `project` (the label `any-agents.io/project` of the Agent) | 1 for every Agent |
| `aaso_usage_percent` | gauge | `auth`, `window` (`5h`, `weekly`) | Used part of a window of a [monitored](usage.md) subscription |
| `aaso_usage_reset_timestamp_seconds` | gauge | `auth`, `window` | When that window resets |
| `aaso_cost_usd_total` | counter | `auth`, `agent` | Dollars of a monitored API key, as Claude Code estimates them |

The two `aaso_context_*tokens` gauges need the chart value `metrics.contextGauges`: every
session and subagent is a series of its own. `session` is `namespace/name`; `subagent` is the
id of the subagent and `type` its agent type, both empty for the main agent.

`subagent_type` of the tokens is `main` for the main agent, else the agent type of the subagent,
`other` if unknown: a run remembers that of 200 subagents. Tokens counted before 0.27.0 have none,
as they were not split.

The pod reports what is counted, so the labels are bounded: `model` has at most 16 names per
agent, Claude models and the own models of its `AgentAuth`, `subagent_type` at most 32 names per
agent, `tool` is a tool of Claude Code or `mcp:<server>` of a server the Agent links, and
anything else is `other`.

## Undo a database migration

For a rollback that must also take back a schema change. An undo discards what the columns and
tables of its migration held. `operator migrate-down NNNN_name.sql` undoes that one migration; it
refuses unless it is the last applied one, and it refuses those up to `0012_context.sql`, which
have no undo step. It reads `DATABASE_URL`.

A release has the migrations in `internal/queue/migrations` at its tag
(`git ls-tree --name-only vX.Y.Z internal/queue/migrations/`), and the applied ones are listed by
`SELECT name FROM aaso.migrations ORDER BY name`. Undo those that the older release does not have,
newest first.

1. Roll the release back, and wait until no pod of the newer release is left: one that starts
   applies the migration again.
2. For each migration, run `operator migrate-down` in a pod of its own (`restartPolicy: Never`)
   with the image of the release you left (the older one does not have the undo step), and
   `DATABASE_URL` from the same Secret as the operator's pods.

## Operator start

`operator controller` and `operator api` serve `/healthz` while PostgreSQL is not reachable and
stay not ready, retrying after 1s doubled up to 15s. Wrong credentials or a failing migration
are logged as an error and show in the answer of `/readyz`.
