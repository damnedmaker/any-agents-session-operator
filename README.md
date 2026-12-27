# any-agents-session-operator

A Kubernetes operator that runs interactive [Claude Code](https://claude.com/claude-code)
sessions, one per pod. You send a prompt to an HTTP API, a pod works on it, and you follow the
events it produces. The tokens the session needs stay in a sidecar outside the agent: the agent
sees placeholders, and the sidecar adds the real values to the requests you allowed.

This project is not made, endorsed or supported by Anthropic.

**Status: alpha.** The API is `any-agents.io/v1alpha1` and may change without a migration path.

| Kind | What it says |
|---|---|
| `Agent` | what a session pod looks like: image, resources, environment, containers, hooks, Claude settings; its login, MCP servers and egress |
| `AgentMcpServer` | an MCP server, its login and extra headers |
| `AgentMcpServerToolOverride` | another name or description for one tool of a server |
| `AgentHttpEgress` | hosts, methods and paths a session may reach, and which token goes where |
| `AgentAuth` | how Claude logs in: a subscription, an API key or your own endpoint |
| `SessionPool` | an Agent, volumes and a limit of running sessions; the operator makes its access token |
| `Session` | one conversation; the operator makes it from a prompt and runs it until it ends |
| `Webhook` | an address for events of GitHub, GitLab, Grafana or another sender, which start Sessions or go to a living one |
| `Schedule` | a prompt that starts a Session at fixed times |
| `AgentsChat` | a room whose sessions send each other messages |

Every field of these kinds, with type, default and allowed values, is in the
[object reference](docs/reference/README.md).

How a prompt travels:

1. A client posts `{id, namespace, pool, text}` to `/v1/messages` of the API, or a `Webhook` or a
   `Schedule` makes the prompt. It is queued in PostgreSQL; the same `id` is taken once.
2. When the pool has a free slot, the operator creates a `Session` and for it a
   Job: the pod holds the wrapper with Claude Code, the proxy sidecar and its own network policy.
3. The wrapper types the prompt into Claude Code. The client follows the events through the API.
4. The transcript is saved to S3 while the session runs. A run that is cut, for example by a lost
   node, is continued by the operator.
5. A Session that is idle for `idleTimeout` (default 1h) or stopped, or that
   [closed itself](docs/agents.md#self-command-and-self-close), has ended. It takes no more messages, and its object and volumes are deleted. Its history stays.

**Do not keep a `Session` in GitOps.** Its object vanishes at the end, and a tool that keeps the
cluster equal to git makes it again and runs the work again, for ever. Use a `Schedule`, a
`Webhook` or `POST /v1/messages`; see
[docs/triggers.md](docs/triggers.md#what-you-have-to-know), which also has the rest you have to know
about the end of a Session, webhooks and schedules.

A `Session` is not made while something it needs is missing, and what a living Session uses cannot
be deleted: see [docs/references.md](docs/references.md).

## Limits

Alpha. It needs Cilium. The chart's network policies are off by default, reading
[History](#history) needs no login, and [gVisor](#gvisor) is off by default. An agent can reach
a listed host directly, where the `methods` and `paths` of an egress rule do not apply. Read
[docs/limits.md](docs/limits.md) before you install, then [how agents are
kept from secrets](docs/secrets.md) and the [hardening checklist](docs/hardening.md).

## Install

It needs Kubernetes with Cilium, a PostgreSQL and an S3 bucket. [docs/install.md](docs/install.md)
has the steps; [docs/upgrade.md](docs/upgrade.md) has the upgrade notes.

## Pool tokens

The operator makes the access token of each `SessionPool` and puts it into the Secret
`<pool>-token` (key `token`) of the pool's namespace. The pool's status holds only its hash, and
the API reads no Secret. The condition `TokenReady` says whether the pool is open.

To replace a token, `kubectl -n sessions delete secret <pool>-token`. The operator makes a new
one within a minute, and until then the old one may still work. Deleting the pool deletes the
Secret. A pool [cannot be deleted](docs/references.md#deleting-a-pool) while a Session of it
lives; messages that still wait for a slot are dropped with it.

Do not put a Secret of your own in its place: the operator cannot see that, and the old token
goes on working. A Secret of that name that was there before the pool keeps the pool closed
until you delete it.

## Volumes of a Session

A `SessionPool` and a `Session` describe volumes as a StatefulSet does: `volumeClaimTemplates`,
and `volumeMounts` of the agent container, joined by name. A pool copies both lists into each new
Session.

```yaml
kind: SessionPool                       # the same two fields on a Session
spec:
  agentRef: builder
  maxSessions: 2
  volumeClaimTemplates:
    - metadata:
        name: work                      # also labels and annotations
      spec:                             # the whole spec of a PersistentVolumeClaim
        accessModes: [ReadWriteOnce]
        storageClassName: fast
        resources: {requests: {storage: 10Gi}}
  volumeMounts:                         # of the agent container, all fields of a Pod's
    - {name: work, mountPath: /workspace}
---
kind: Agent                             # what the pod template is to a StatefulSet
spec:
  volumes:                              # a claim you made, shared by all Sessions
    - {name: cache, persistentVolumeClaim: {claimName: build-cache}}
  volumeMounts:
    - {name: cache, mountPath: /cache}
  sidecarContainers:                    # may mount a template of the pool by its name
    - {name: index, image: indexer, volumeMounts: [{name: work, mountPath: /src}]}
```

| Event | The volume of a Session |
|---|---|
| New pod after a crash or an upgrade | the same one |
| The Session ends | deleted; the reclaim policy of the storage class decides about the data |
| The pool's templates or mounts are changed | living Sessions keep theirs, new ones get the new |

Without a mount there, `/workspace` and `/home/agent` are `emptyDir`s. What is in them is lost with
the pod.

- Each Session gets its own claim, named `<session>.<template>`.
- `spec.accessModes` and `spec.resources.requests.storage` are required.
- A template cannot have the name of a volume of the Agent.
- It cannot have the name of a volume of the operator either, for example `workspace` or `home`.
- `volumeMounts` of a pool or a Session name only its own templates.
- No path is mounted twice, the Agent's mounts included.
- A pool that breaks a rule about names or mounts is `Accepted: False` and keeps its messages.
- Both lists cannot be changed on a Session.
- You can grow the claim of a living Session by hand, if its storage class allows it. The operator
  does not change a claim that exists.

The spec of the claim is passed on unchecked, `volumeName`, `selector` and `dataSource` included.
So whoever may create a `Session` or a `SessionPool` can use the operator's right to create claims.
They can copy any claim or snapshot of the namespace, or bind a free volume of the cluster.

## Warm sessions

A pool with `warmSessions` keeps empty Sessions ready, in the phase `Warm`: the pod runs, Claude
does not. The next event takes one. See [docs/warm.md](docs/warm.md).

## Usage limits

A pool with `maxUsageThreshold` starts no new Session once its login has used that much. The
`AgentAuth` needs `monitorUsage: true`. See [docs/usage.md](docs/usage.md).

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

## MCP servers

A session pod reaches no MCP server itself: it goes through the MCP gateway, which holds the
logins and applies the Agent's tool lists. The API can also serve sessions, history and messages
as MCP tools; that server is off by default, and a valid login to it opens every tool and every
pool, deleting included. See [docs/mcp.md](docs/mcp.md).

## Wrapper

Each session pod runs a wrapper that drives Claude Code and serves it to the operator over HTTP:
[docs/wrapper.md](docs/wrapper.md). The API for clients is in [docs/api.md](docs/api.md).

## Login

Every `Agent` names an `AgentAuth` in `authRef`: a subscription token, an API key or an endpoint of
your own. The agent sees a placeholder, and the sidecar puts the value of the Secret in. An agent
can still spend the credential through the allowed host. See [docs/login.md](docs/login.md).

## Agents

An `Agent` describes its session pod with the names a Pod uses: image, resources, environment,
containers and hooks. Its own init and sidecar containers are not checked and can read the pod's
tokens. See [docs/agents.md](docs/agents.md), also for how an agent
[runs commands in its own session or ends it](docs/agents.md#self-command-and-self-close) and for
[self-compaction](docs/agents.md#self-compaction), which is on by default.

## Chat

Sessions that name the same `AgentsChat` see each other and send each other messages: to one
session, or to the whole room if the sender may. A new Session is started with `session_start` of
the [MCP server](docs/mcp.md#mcp-server-for-data). Off by default: `chat.enabled` of the chart. [docs/chat.md](docs/chat.md) says how, and what you have
to know before you turn it on. [examples/chat.yaml](examples/chat.yaml) has a planner and a
pool of reviewers.

## gVisor

An Agent can run its agent container inside [gVisor](https://gvisor.dev). It is off by default
and needs looser seccomp and AppArmor profiles on that container. See
[docs/gvisor.md](docs/gvisor.md).

## History

Finished runs stay readable at `/v1/history` of the API, also when their Session is gone.
Reading needs no login. See [docs/history.md](docs/history.md).

## Metrics

The controller serves the business metrics on port 8081 at `/metrics`. Only the leader answers
with them, and it asks the database at most every 10 seconds. The counters are kept in PostgreSQL,
so a restart loses and doubles nothing. With the chart, `metrics.serviceMonitor.enabled` has
Prometheus scrape them.

`pool` and `agent` are `namespace/name`; a session without a pool has the pool `none`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `aaso_queue_items` | gauge | `pool`, `state` (`queued`, `claimed`) | Items in the queue |
| `aaso_queue_oldest_wait_seconds` | gauge | `pool` | How long the oldest item waits for its first start |
| `aaso_queue_wait_seconds` | histogram | `pool`, `kind` (`new`, `resume`) | Wait until the first start |
| `aaso_sessions` | gauge | `pool`, `phase` | Sessions that exist |
| `aaso_runs_total` | counter | `pool`, `agent`, `reason` | Ended runs: `idle`, `self_closed`, `stopped`, `claude_died`, `boot_failed`, `never_started`, `interrupted`, `aborted`, `lost` |
| `aaso_oldest_turn_seconds` | gauge | `pool`, `agent` | How long the oldest running turn takes; absent without one |
| `aaso_turns_total` | counter | `pool`, `agent`, `result` (`completed`, `failed`, `interrupted`) | Ended turns of the main agent |
| `aaso_turn_duration_seconds` | histogram | `agent` | Duration of those turns |
| `aaso_tokens_total` | counter | `agent`, `model`, `type` (`input`, `output`, `cache_read`, `cache_creation`) | Tokens, subagents included |
| `aaso_tool_calls_total` | counter | `agent`, `tool`, `result` (`ok`, `error`) | Finished tool calls, subagents included |
| `aaso_compaction_nudges_total` | counter | `pool`, `agent`, `reason` (`idle`, `urgent_idle`, `size`) | Nudges to compact |
| `aaso_compactions_total` | counter | `agent`, `kind` (`main`, `subagent`) | Compactions |
| `aaso_context_peak_tokens` | histogram | `agent`, `kind` | Highest [context](docs/api.md#context) of each agent of an ended run |
| `aaso_context_tokens` | gauge | `pool`, `agent`, `session`, `subagent`, `type` | Context of each agent of a running session, and of one that just ended, until its Session is removed (about 20 seconds); off by default |
| `aaso_context_window_tokens` | gauge | the same | Context window of its model, absent while unknown |
| `aaso_usage_percent` | gauge | `auth`, `window` (`5h`, `weekly`) | Used part of a window of a [monitored](docs/usage.md) subscription |
| `aaso_usage_reset_timestamp_seconds` | gauge | `auth`, `window` | When that window resets |
| `aaso_cost_usd_total` | counter | `auth`, `agent` | Dollars of a monitored API key, as Claude Code estimates them |

The two `aaso_context_*tokens` gauges need the chart value `metrics.contextGauges`: every
session and subagent is a series of its own. `session` is `namespace/name`; `subagent` is the
id of the subagent and `type` its agent type, both empty for the main agent.

The pod reports what is counted, so the labels are bounded: `model` has at most 16 names per
agent, Claude models and the own models of its `AgentAuth`, `tool` is a tool of Claude Code or `mcp:<server>` of a server the Agent links, and
anything else is `other`.

## Operator start

`operator controller` and `operator api` serve `/healthz` while PostgreSQL is not reachable and
stay not ready, retrying after 1s doubled up to 15s. Wrong credentials or a failing migration
are logged as an error and show in the answer of `/readyz`.

## Develop

`mise run install` sets up the commit hook. `mise run test` searches for secrets first.

From 0.8.0 on a database migration must not break the version before it: both run during an
upgrade.

The release candidate `vX.Y.Z-rc.N` and the final `vX.Y.Z` are tags on the same commit of `main`,
so the lines that name the version go into the pull request that brings the change. The release
candidate is what gets tested; the final version gets only `test/cluster/run.sh`.

The tests need Linux, Docker, `helm` and the envtest binaries:

    mise run test

The slow and the end-to-end tests are in `*_nightly_test.go` files (build tag `nightly`) and run
only with:

    mise run test:nightly

Without Linux, the parts that need neither Docker nor envtest run in a container:

    docker run --rm -v "$PWD":/src -w /src golang:1.27.5-bookworm go test ./internal/session/ ./internal/wrapper/

Image:

    mise run image

Cluster test against an installed operator, asks no model (parameters at the top of the script;
`serviceNamespaces` must list the namespace, a closed API must admit its `history-reader` pods):

    NAMESPACE=sessions test/cluster/run.sh

One webhook event per second for a time (default 600 s) with one open event stream, to run beside
an upgrade or a lost copy; it needs `webhook.enabled`:

    NAMESPACE=sessions test/cluster/steady.sh 600

The nightly makes a kind cluster of its own, upgrades the last release to the tree under traffic,
runs the cluster cases in phases and the Go tests with the tag `nightly`, and ends non-zero when a
check failed or was skipped. It needs Docker, `kind`, `kubectl`, `helm`, `jq` and `openssl`, and
takes close to two hours (phases and parameters at the top of `test/nightly/run.sh`):

    CLUSTER_KUBECONFIG=$PWD/nightly.kubeconfig mise run nightly:all

One phase alone: `nightly:functions`, `nightly:load`, `nightly:failures` or `nightly:gvisor`.

Checks started by hand only, never by CI: `demand:claude` uses the real Claude Code and costs
tokens; `demand:storage`, `demand:git` and `demand:load` use the stand-in. Each prints what it needs
(checks and parameters at the top of `test/demand/run.sh`):

    KUBECONFIG=cluster.yaml mise run demand:claude turn-subscription

## License

Apache-2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE).
