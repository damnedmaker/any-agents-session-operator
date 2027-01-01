# Usage of a login and limits of a pool

Builds on: [warm sessions](warm.md).
New here: a pool that stops starting Sessions at a usage limit, or ahead of it by a pace, and
can ask the running ones to close themselves.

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
with a pace, tell the running ones or ask them to close themselves.

- [Switch it on](#switch-it-on)
- [While a limit is reached](#while-a-limit-is-reached)
- [Pace a limit over its window](#pace-a-limit-over-its-window)
- [Two setups](#two-setups)
- [The all-clear](#the-all-clear)
- [Close themselves](#close-themselves)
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
| A message to a living Session, running Sessions | Go on, unless `selfClose` of the pace is set |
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
    pace:                 # each of soft, selfClose and hard is optional; selfClose needs the two
      soft:
        percent: 100      # 1 to 200, default 100
        every: 24h        # default 24h
        message: "..."    # at most 4096 bytes, no slash or shell command
        notBelow: 10      # 0 to 100, default 10
        back:             # the all-clear, on with every soft
          percent: 90     # 1 to 200, default nine tenths of soft.percent, not above it
          message: "..."  # as for soft
      selfClose:
        percent: 100      # 1 to 200, default 100, from soft.percent to hard.percent
        notBelow: 50      # 0 to 100, default 50
        message: "..."    # as for soft
      hard:
        percent: 110      # 1 to 200, default 110
        notBelow: 50      # 0 to 100, default 50
```

`soft: {}`, `hard: {}` or `selfClose: {}` takes all defaults. The windows are `5h` and `weekly`, which end at their
reset and last 5 hours and 7 days, and for `cost` the calendar month (UTC). The settings are for
all of them. A window without a figure holds, tells and ends
nothing. The line starts at 0, so just after a reset any use is above it; each setting has
`notBelow` for that. `selfClose` and `hard` apply while used is above the line and at least
`notBelow` percent of the limit, and while the limit is reached. Their line is never above the
limit.

| Setting | While used is above its line |
|---|---|
| `hard` | As [at a limit](#while-a-limit-is-reached): no new Session. Messages to running ones go on. With `selfClose`, a Session that was asked is [ended when idle](#close-themselves) |
| `soft` | New Sessions start as before. Each running Session of the pool is sent `message`, and [later the all-clear](#the-all-clear) |
| `selfClose` | Also at the limit. Each running Session of the pool is [asked to close itself](#close-themselves) |

The notice of `soft` is typed into the running pod past the queue, so it neither continues nor
revives a Session. Nothing is sent while used is under `notBelow` percent of the limit. A run gets
it once per window in each period of `every`, until [an all-clear](#the-all-clear): after one, a
new crossing is told at once. The periods are fixed, counted from 1970-01-01 UTC, so two notices
can be closer together than `every`. In `message`, `{window}`, `{used}`, `{line}` and `{until}`
(when used is no longer above the line) are filled in. The default:

```
Usage notice: the {window} usage of your login is {used}, above the {line} allowed by now. It is back under at {until}. Lower your use as your rules say.
```

A notice restarts the idle time of its Session, so set `every` well above the `idleTimeout` of the
Agent.

### Two setups

| Setup | Settings | What a pool does |
|---|---|---|
| Inform | `soft`, and `hard` to hold new Sessions | Tells the running Sessions and holds new ones. None is ever ended |
| Close | `soft`, `selfClose` and `hard` | Also asks the running Sessions to close themselves, and ends the asked, idle ones above `hard` |

### The all-clear

A Session that was sent the notice of `soft` is sent `back.message` once no limited window holds it
any more, also while it sits idle. A window holds it until used is at or below `back.percent` of the
pace, or under `notBelow` percent of the limit, or the window resets. A window without a figure
changes nothing before its reset. The condition `SlowAsked` of the Session names the windows and
their resets: a later run of the Session gets the all-clear too, and it survives a restart of the
operator. A Session that is told again gets the all-clear again. One that was asked to
[close itself](#close-themselves) gets it too and is no longer asked, unless it has called
`self_close` by then.

In `back.message`, `{window}`, `{used}` and `{line}` are filled in. After a reset without a new
figure, `{used}` is 0 and `{line}` is what `notBelow` allows. The default:

```
Usage notice: the {window} usage of your login is {used}, back under the {line} allowed by now. The earlier usage notice no longer holds: work at your normal pace again.
```

Removing `soft` (or `pace`, or `enabled`), or the limits of the windows, sends the Sessions that are
still held a fixed text: `Usage notice: the earlier usage notice no longer holds: work at your
normal pace again.`

An example, with a week from Monday 2027-01-04 00:00 UTC:

```yaml
kind: SessionPool
spec:
  maxUsageThreshold:
    enabled: true
    weekly: 80
    pace:
      soft:
        percent: 100
        notBelow: 10        # of 80: nothing under 8%
        message: "Slow down: {window} is at {used}, {line} is allowed by now, until {until}. Start no new work."
        back:
          percent: 90
          message: "Full speed again: {window} is at {used}, within {line}. Pick up what you parked."
```

| When | Used | Notice above | All-clear at or below | Typed |
|---|---|---|---|---|
| Tuesday 00:00 | 9% | 11.4% | 10.3% | nothing |
| Wednesday 00:00 | 30% | 22.9% | 20.6% | `Slow down: weekly is at 30%, 22.9% is allowed by now, until 2027-01-06T15:00:00Z. Start no new work.` |
| Wednesday 18:00 | 30% | 31.4% | 28.3% | nothing: under the line, not yet 10% under it |
| Wednesday 22:00 | 30% | 33.3% | 30% | `Full speed again: weekly is at 30%, within 30%. Pick up what you parked.` |
| Saturday 00:00 | 73% | 57.1% | 51.4% | `Slow down: weekly is at 73%, 57.1% is allowed by now, until 2027-01-10T09:18:00Z. Start no new work.` |
| Sunday 00:00 | 73% | 68.6% | 61.7% | the same again with 68.6%: a new period of `every` |
| Monday 00:00, the reset | no figure | 0% | 8% | `Full speed again: weekly is at 0%, within 8%. Pick up what you parked.` |
| Monday 06:00 | 5% | 2.9% | 8% | nothing: under `notBelow` |

### Close themselves

`selfClose` acts on a running Session while used is above its line and at least `notBelow` percent
of the limit, and while the limit is reached. The Session is sent `message` once, past the queue
like the notice of `soft`, which it gets no more. No turn or background task is cut, and there is
no timer. In `message`, `{hard}` is filled in too: what used has to be above for `hard` to act.
The Agent needs [`selfCommand`](agents.md#self-command-and-self-close) enabled with `self-close`
allowed, as by default, or its Sessions cannot call `self_close`.
The default:

```
Usage limit: the {window} usage of your login is {used}, above the {line} allowed by now. Close this session yourself as soon as it is safe: finish or park the step in hand, push what must survive, then call self_close with your handoff as its explanation, at most 4000 characters. A new session with an empty context starts from that handoff alone once usage is back under. Put in it: the task and who asked for it, what is done, what is left, and the branches, links and files it needs. If nothing is left, give an empty explanation: then no session follows. Start no new work. Above {hard} this session is ended when it is idle, without a handoff.
```

The condition `CloseAsked` of the Session says since when it was asked and with what words, with
the reason `AboveSelfClose` or, above `hard`, `AboveHard`. It holds until
[the all-clear](#the-all-clear) or the end of the run, and the next run is asked anew. Removing
`selfClose` takes the asking back.

A Session is ended only when all of these hold. The run ends with the reason `usage_limit`.

- It was asked, and Claude has taken the message.
- The login is above `hard` now.
- No turn, background task or waiting message is left, as [at the idle end](triggers.md#alive-or-ended).

So a busy Session goes on, also past the limit, and `hard` without `selfClose` ends nothing.

#### The Session that follows

When a Session that was asked calls `self_close` with an explanation, one new Session of the pool
starts from it. It has an empty context: a fixed introduction and the explanation are its first
prompt. It takes the labels, priority and key of the closed one, so later messages with that key
reach it, and its trigger has the kind `handoff`. If a Session with the key lives by then, it gets
the text as a message instead.

It waits like every new Session, for `hard` and `maxSessions`, and also until no limited window is
above the line of `soft`, so that it is not asked again at once. Other new Sessions of the pool do
not wait for that. Events with its key join the waiting handoff, so they wait too. A person can
remove it from the queue.

Nothing follows a Session that gave a blank explanation, was ended when idle, crashed, was stopped
or closed itself without being asked. The explanation is cut at 4096 characters.

An example, with a week from Monday 2027-01-04 00:00 UTC:

```yaml
kind: SessionPool
spec:
  maxUsageThreshold:
    enabled: true
    weekly: 80
    pace:
      soft:
        percent: 90
        message: "Slow down: {window} is at {used}, {line} is allowed by now."
      selfClose:
        percent: 100
        message: "Hand over: {window} is at {used}, above {line}. Push your work, then call self_close with what is left. Above {hard} you are ended when idle."
      hard: {percent: 110}
```

| When | Used | `soft` above | `selfClose` above | `hard` above | What happens |
|---|---|---|---|---|---|
| Wednesday 00:00 | 30% | 20.6% | 40% (`notBelow`) | 40% (`notBelow`) | Running Sessions are told to slow down |
| Friday 00:00 | 48% | 41.1% | 45.7% | 50.3% | They are asked to close themselves. New Sessions start |
| Friday 00:00 | 52% | 41.1% | 45.7% | 50.3% | No new Session. An asked one is ended once idle |
| Saturday 00:00 | 52% | 51.4% | 57.1% | 62.9% | New Sessions start again. The asking stays |
| Sunday 00:00 | 52% | 61.7% | 68.6% | 75.4% | The all-clear: used is nine tenths of the `soft` line or less |

A Session that closed itself on Friday with 52% used is followed from Saturday 01:20, when the
`soft` line reaches 52%.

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

- A running Session is not cut, so a busy one can pass the limit, also with `selfClose`.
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
