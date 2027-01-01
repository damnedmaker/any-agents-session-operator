# Usage of a login and limits of a pool

Builds on: [warm sessions](warm.md).
New here: a pool that stops starting Sessions at a usage limit, or ahead of it by a pace, and
can end the running ones.

## The step

Monitor the login of [step 1](install.md), a subscription, and limit its pool:

```yaml
kind: AgentAuth
metadata: {name: claude}
spec:
  monitorUsage: true
---
kind: SessionPool
metadata: {name: quickstart}
spec:
  maxUsageThreshold:
    enabled: true
    5h: 80
    weekly: 90
```

Next: [step 9, gVisor](gvisor.md) and the [hardening checklist](hardening.md).

## Overview

The operator can show what a login has used. A pool can stop starting new Sessions at a limit and,
with a pace, end the running ones.

- [Switch it on](#switch-it-on)
- [While a limit is reached](#while-a-limit-is-reached)
- [Pace a limit over its window](#pace-a-limit-over-its-window)
- [The condition of the pool](#the-condition-of-the-pool)
- [What is refused](#what-is-refused)
- [Switch it off](#switch-it-off)
- [Metrics](#metrics)
- [What the figures leave out](#what-the-figures-leave-out)

## Switch it on

```yaml
kind: AgentAuth
spec:
  monitorUsage: true          # default false; not with endpoint
  subscription: {secretKeyRef: {name: claude-login, key: token}}
---
kind: SessionPool
spec:
  maxUsageThreshold:
    enabled: true             # default false: nothing is checked
    5h: 80                    # percent, 1 to 100; with a subscription
    weekly: 90                # percent, 1 to 100; with a subscription
    cost: 25.5                # dollars per calendar month, above 0; with an API key
```

A subscription takes `5h` and `weekly`. An API key takes `cost`.
[examples/usage.yaml](../examples/usage.yaml) has the whole set of objects.

The figures come from the status line that Claude Code runs in each session. No request is added.
The wrapper image of the Agent has to be 0.12.0 or newer. An older one reports nothing, so its
pools never hold. A Session reports from its next run on.

The API answers `GET /v1/usage` and `GET /v1/usage/tokens` ([API](api.md)). The same is in the
[MCP server](mcp.md). A [nudge](agents.md#nudges) of an Agent can tell its running sessions of a limit.

## While a limit is reached

A limit is reached when the figure is equal to it or above it. One reached limit is enough.

| What | What happens |
|---|---|
| A message, a `Webhook` or `session_start` that needs a new Session | Accepted as before. It waits without a time limit |
| A `Session` made with `kubectl` in this pool | Waits as `Queued` |
| A message to a living Session, running Sessions | Go on, unless `close` of the pace is set |
| A crashed Session | Is continued |
| [Warm Sessions](warm.md) of the pool | Stay. None is handed out and none is made |
| A `Schedule` | As with a full pool: with `queueMissed` it waits. Else runs are `no_slot` once what waits fills `maxSessions` |
| The window resets, the month begins, the limit is raised or switched off | The next pass starts what waits, up to `maxSessions` |

## Pace a limit over its window

A limit alone lets the whole window be used in its first hour. `pace` holds it against the part of
the window that has passed:

line = limit of the window x passed share of the window x `percent` / 100

With `weekly: 50` and `percent: 110`, half a week after a reset the line is 27.5. A setting applies
while the used figure is above its line. The limit itself works as before.

```yaml
kind: SessionPool
spec:
  maxUsageThreshold:
    enabled: true
    weekly: 90
    pace:                 # each of soft, hard and close is optional; close needs hard
      soft:
        percent: 100      # 1 to 200, default 100
        every: 24h        # default 24h
        message: "..."    # at most 4096 bytes, no slash or shell command
      hard:
        percent: 110      # 1 to 200, default 110
      close:
        percent: 140      # 1 to 200, default 140, not below hard.percent
        wait: 15m         # default 15m
        latest: 1h        # default none, not below wait
        notBelow: 50      # 0 to 100, default 50
        message: "..."    # as for soft
```

`soft: {}`, `hard: {}` or `close: {}` takes all defaults. The windows are `5h` and `weekly`, which end at their
reset and last 5 hours and 7 days, and for `cost` the calendar month (UTC). The settings are for
all of them. A window without a figure holds, tells and closes
nothing. The line starts at 0, so just after
a reset any use is above it.

| Setting | While used is above its line |
|---|---|
| `hard` | As [at a limit](#while-a-limit-is-reached): no new Session. Running ones and messages to them go on |
| `soft` | New Sessions start as before. Each running Session of the pool is sent `message` |
| `close` | Also at the limit. Each running Session of the pool is [asked to hand over, then ended](#close) |

The notice of `soft` is typed into the running pod past the queue, so it neither continues nor
revives a Session. A run gets it once per window in each period of `every`. The periods are fixed,
counted from 1970-01-01 UTC, so two notices can be closer together than `every`. In `message`,
`{window}`, `{used}`, `{line}` and `{until}` (when used is no longer above the line) are filled in.
The default:

```
Usage notice: the {window} usage of your login is {used}, above the {line} allowed by now. It is back under at {until}. Lower your use as your rules say.
```

A notice restarts the idle time of its Session, so set `every` well above the `idleTimeout` of the
Agent.

### Close

`close` acts on a running Session while used is above its line and at least `notBelow` percent of
the limit, and while the limit is reached. The Session is sent `message` once per run, past the
queue like the notice of `soft`, which it gets no more. `{wait}` is filled in too, and `{line}` is
never above the limit. The default:

```
Usage limit: the {window} usage of your login is {used}, above {line}. Stop now: finish or park your work and write a short handover. This session is closed in {wait}.
```

From then on the Session is ended, even if the line has moved above used again, for as long as the
pool has `close`. Removing it (or `pace`, or `enabled`) takes the asking back, and setting it again
asks anew. `wait` and `latest` count from when the Session was asked, not from when Claude took the
message.

| When | How |
|---|---|
| `wait` has passed, and no turn, background task or waiting message is left | As [at the idle end](triggers.md#alive-or-ended), which also still applies during `wait` |
| `latest` has passed, also while busy | The pod is stopped as with `spec.stop`: `stopMessage` and stop hooks of the Agent run. Waiting messages are dropped, as with `spec.stop` |

The run ends with the reason `usage_limit` and the Session is over: nothing continues it, and the
next event makes a new one, which `hard` holds back. The condition `CloseAsked` of the Session says
since when it was asked and with what words. A run that ends otherwise drops it, and the next run is
asked anew.

## The condition of the pool

A pool with an enabled limit that can work has the condition `WithinUsageLimit`.

| Status | Reason | Message, for example |
|---|---|---|
| `True` | `BelowLimit` | |
| `False` | `LimitReached` | `weekly 83%, limit 80%, resets 2026-12-26T11:00:00Z` |
| `False` | `LimitReached` | `cost $26.10 this month, limit $25.50, starts again 2027-01-01T00:00:00Z` |
| `False` | `AbovePace` | `weekly 44%, above its pace, back under 2026-12-26T11:00:00Z` |
| `Unknown` | `NoFigure` | `no figure yet: 5h` |

`Unknown` starts Sessions. A figure is unknown before the first answer and after its reset time.
A `5h` limit for an account without that window never holds.

## What is refused

| What | Answer |
|---|---|
| `monitorUsage` with `endpoint` | Refused by the API server: `monitorUsage works with subscription and apiKey only` |
| A `statusLine` in `claudeSettings` of an Agent with a monitored login | The Agent is `Accepted: False` |
| A limit with no number, with `monitorUsage` off, or for the other kind of login | The pool is `Accepted: False` and starts nothing, crashed Sessions included |
| Switching `monitorUsage` off, or changing the kind of the login, while an enabled limit relies on it | The update of the `AgentAuth` is refused and names the pools ([what is locked](references.md#what-is-locked)) |

A `statusLine` in the settings file of a cloned project loses against the one of the wrapper.
Deleting the `AgentAuth` or leading the Agent to another one stays allowed. The pool then says what
is wrong.

## Switch it off

Switch off in this order:

1. Set `maxUsageThreshold.enabled: false` in each pool that uses the login.
2. Set `monitorUsage: false` in the `AgentAuth`.

Helm applies the `AgentAuth` before the pool. So do it in two upgrades.

## Metrics

`auth` and `agent` are `namespace/name`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `aaso_usage_percent` | gauge | `auth`, `window` (`5h`, `weekly`) | Used part of a window of a subscription |
| `aaso_usage_reset_timestamp_seconds` | gauge | `auth`, `window` | When that window resets |
| `aaso_cost_usd_total` | counter | `auth`, `agent` | Dollars of an API key |

A window without a figure is absent, not 0.

Tokens per day and model:

```
sum by (model) (increase(aaso_tokens_total[1d]))
```

## What the figures leave out

Percentages:

- They are of the whole account, but as old as the last answer of a session of this operator.
- A window the account does not have is absent.
- The separate weekly limit of single models is not shown.

Dollars:

- They are an estimate by Claude Code at list price for the sessions of this operator.
- Not in them: other users of the key, other AgentAuths of it, discounts and contract rates, prices
  newer than the Claude Code version, taxes, and the last answer of a pod that was killed.
- For a hard limit use the spend limit in the Claude Console.
- The month is UTC and cannot be set.
- In the first month only what came after switching on counts.
- After an outage late events count when they are read.

Tokens:

- They come from the transcript. Requests that shorten a conversation are missing there.

Limits:

- Without `close` only new Sessions wait, so running ones can pass the limit.
- After a reset up to `maxSessions` start at once.

Whose figure it is:

- Percentages belong to the Secret and key of the login. Two AgentAuths of one Secret show the
  same percentages.
- Dollars belong to the AgentAuth. A replaced key does not reset the budget.
- The same token in two Secrets counts as two logins.

What can go wrong:

- An agent can forge the figures of its own login, as it can forge its tokens.
- A false percentage lasts 8 days at most. False dollars hold the pool until the month ends or the
  limit is raised.

Before it ends Claude, the wrapper waits until 1 s has passed since the last event, so that the
last report gets out.
