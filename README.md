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

How a prompt travels:

1. A client posts `{id, namespace, pool, text}` to `/v1/messages` of the API, or a `Webhook` or a
   `Schedule` makes the prompt. It is queued in PostgreSQL; the same `id` is taken once.
2. When the pool has a free slot, the operator creates a `Session` and for it a
   Job: the pod holds the wrapper with Claude Code, the proxy sidecar and its own network policy.
3. The wrapper types the prompt into Claude Code. The client follows the events through the API.
4. The transcript is saved to S3 while the session runs. A run that is cut, for example by a lost
   node, is continued by the operator.
5. A Session that is idle for `idleTimeout` (default 1h) or stopped, or that
   [closed itself](#self-command-and-self-close), has ended. It takes no more messages, and its object and volumes are deleted. Its history stays.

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
[docs/limits.md](docs/limits.md) before you install.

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

A session pod reaches no MCP server itself. Claude gets one address of the MCP gateway per
server its Agent links, the sidecar adds a key that names the session and its run, and the
gateway applies the Agent's tool lists and overrides, adds the server's login and forwards the
call. The URL, the login and the extra headers of a server never reach the pod.

```yaml
apiVersion: any-agents.io/v1alpha1
kind: AgentMcpServer
metadata: {name: tickets}
spec:
  url: http://tickets.tools.svc.cluster.local:8080/mcp
  auth:                       # absent: no login; else exactly one of token, userPassword, oidc
    oidc:
      grant: ClientCredentials          # or RefreshToken
      tokenURL: https://auth.example.com/token
      clientID: my-client
      clientSecretRef: {name: tickets, key: clientSecret}
      # refreshTokenRef: {name: tickets, key: refresh}   # RefreshToken only
      scopes: [openid]
  headers:                    # extra headers, value or secretRef
    - {name: X-Client, value: sessions}
  sessionHeaders: false       # true: the server is told which Session calls (X-Aaso- headers)
---
apiVersion: any-agents.io/v1alpha1
kind: AgentMcpServerToolOverride
metadata: {name: careful-close}
spec:
  mcpServerRef: tickets
  tool: close_ticket          # the server's name
  name: close_after_review    # optional
  description: "Closes a ticket. Ask the owner first."   # optional
---
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: support}
spec:
  harness: {image: "ghcr.io/szymonrychu/any-agents-session-wrapper:0.18.1"}
  mcpServerRefs:
    - name: tickets
      allowedTools: [list_tickets, close_ticket]
  authRef: claude
  mcpToolOverrideRefs: [careful-close]
```

- **Tool lists.** Without `allowedTools` every tool is allowed, with an empty one none, and
  `deniedTools` always wins. Names are full names, the server's own, as in
  `status.tools` of the `AgentMcpServer`, so a rename never changes what is allowed. A changed
  list applies at once, also to running sessions. A newly linked server appears at a session's
  next run.
- **Overrides** are per Agent. The agent sees and calls the new name, and the old one stops
  working for it. Only name and description can be replaced.
- **Discovery.** The gateway reads the tools of each server when it is created or changed and
  every 10 minutes, and writes them to its status. If a server does not answer, the last good
  list stays and a condition says why.
- **Logins.** `token` is sent as `Authorization: Bearer`, `userPassword` as HTTP Basic. With
  `oidc` the gateway gets access tokens and renews them before they expire. For the grant
  `RefreshToken`, put the first refresh token into the Secret by hand; there is no login page.
  The gateway keeps the newest one in a Secret `<server>-mcp-oauth` of its own, and a new value
  in your Secret replaces it. Without a token a call is refused.
- A Service of the cluster must be in one of `namespaces` or `serviceNamespaces`.

A network policy of an MCP server has to admit the gateway's pods: those of the release
namespace with the labels `app.kubernetes.io/name: any-agents-session-operator`,
`app.kubernetes.io/instance: <release>` and `app.kubernetes.io/component: mcp-gateway`. Session
pods need no admission there.

## Wrapper

Each session pod runs a wrapper that drives Claude Code and serves it to the operator over HTTP:
[docs/wrapper.md](docs/wrapper.md). The API for clients is in [docs/api.md](docs/api.md).

## Login

Every `Agent` names an `AgentAuth` of its namespace in `authRef`, with exactly one of
`subscription`, `apiKey` and `endpoint`:

```yaml
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: claude}
spec:
  subscription:               # the token of `claude setup-token`
    secretKeyRef: {name: claude-login, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: api-key}
spec:
  apiKey:                     # an Anthropic API key
    secretKeyRef: {name: anthropic-key, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: own}
spec:
  endpoint:                   # your own server
    url: http://llm.ai.svc:4000
    header: Authorization     # default, sent as a bearer token; or x-api-key
    secretKeyRef: {name: llm, key: token}   # optional
    models:                   # optional
      default: team/large
      opus: team/large
      sonnet: team/medium
      haiku: team/small
      subagent: team/medium
```

The operator makes the egress rule of the login: `POST` to `/v1/messages` and `/v1/messages/*` of
`api.anthropic.com`, or of the endpoint under the path of its URL. No other path of the login host
can be reached through the sidecar, and so with the credential, and an own `AgentHttpEgress` rule
for its host and port is refused. The agent sees a placeholder, and the sidecar puts the value of
the Secret in. An agent can still spend the credential through the allowed host. `status.login` of
the `Agent` shows the rule. A missing Secret shows on the `Session` when it starts.

An own endpoint:

- It must speak the Anthropic Messages format. Anthropic does not support other models, and they
  can break features of Claude Code.
- Set all five models: Claude also uses the smaller ones, and an unset name asks your endpoint
  for a Claude model. There is no field for the alias `fable`. `subagent` is a default that an
  agent definition or Claude's own choice overrides. The suffix `[1m]` asks Claude Code for the
  long context and is not sent.
- Its host is a DNS name with a dot. A Service needs its namespace in `serviceNamespaces` or
  `namespaces`, and its network policy must admit the session pods.
- Over `http` the credential crosses the network unencrypted.
- A private CA goes in with `proxy.envs` and `proxy.volumeMounts` of the `Agent`.
- Without `secretKeyRef` nothing is put in, and the placeholder reaches the endpoint.

With `monitorUsage: true` the operator counts what a subscription or an API key has used. It does
not work with `endpoint`. See [docs/usage.md](docs/usage.md).

The login comes only from the `AgentAuth`; a `.claude/settings.json` of a cloned project cannot
change it. So these are refused in `envs` and in `claudeSettings.env`:

- `ANTHROPIC_*`, except `ANTHROPIC_BETAS` and names ending in `_SUPPORTED_CAPABILITIES`
- `CLAUDE_CODE_USE_*`, except `CLAUDE_CODE_USE_POWERSHELL_TOOL`
- `CLAUDE_CODE_OAUTH_*`, `CLAUDE_CODE_SUBAGENT_MODEL*`, `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`,
  `CLAUDE_CODE_EXTRA_BODY`

The variables that lead the agent through the sidecar are refused there too: the proxy, no-proxy
and CA variables of the operator. A cloned project can still change which model is asked, for
example with `CLAUDE_CODE_EXTRA_BODY` or `availableModels`, but not the login.

And these in `claudeSettings`: `apiKeyHelper`, `customHeadersHelper`, `policyHelper` and
`forceLogin*`. With `endpoint.models` also `modelOverrides`, `availableModels` and
`deniedModels`; with `models.default` also `model`. While the login is monitored also `statusLine`.

## Agents

An `Agent` describes its session pod with the names a Pod uses:

```yaml
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: builder}
spec:
  authRef: claude               # required, an AgentAuth; see Login
  harness:                      # the agent container; image is required
    image: ghcr.io/szymonrychu/any-agents-session-wrapper:0.18.1
    resources: {requests: {cpu: "1", memory: 2Gi}}
    # securityContext: {...}
  envs:
    - {name: GIT_AUTHOR_NAME, value: sessions}
  volumes: [{name: cache, emptyDir: {}}]
  volumeMounts: [{name: cache, mountPath: /cache}]
  proxy:                        # the sidecar: image, resources, securityContext, envs, volumeMounts
    resources: {limits: {memory: 512Mi}}
  initContainers:
    - {name: fetch, image: busybox, command: ["true"]}
  sidecarContainers:
    - {name: redis, image: redis, ports: [{containerPort: 6379}]}
  startHooks:
    - {name: clone, shell: "git clone https://example.com/project.git ."}
  resumeHooks:
    - name: update
      configMapRef: {name: my-hooks, key: update.sh}
  stopHooks:
    - {name: push, shell: "git push"}
  stopMessage: Commit your work and write a short handover.
  terminationGracePeriodSeconds: 300
```

Also read as in a Pod: `securityContext`, `nodeSelector`, `tolerations`, `affinity`,
`topologySpreadConstraints`, `imagePullSecrets`, `priorityClassName`, `serviceAccountName`,
`schedulerName`, `runtimeClassName`, `labels` and `annotations`. `gVisor` runs the agent
container inside [gVisor](#gvisor).

- **Proxy.** `proxy.image` wins over the operator's `--proxy-image`. Own `envs` and
  `volumeMounts` are added. Its user, group, capabilities and privilege escalation are the
  operator's, and a mount may not cover its configuration, CA or tokens.
- **Own containers.** `initContainers` and `sidecarContainers` are copied into the pod without
  any check, after the proxy and in that order; sidecars get `restartPolicy: Always`. They are
  as trusted as whoever writes the `Agent`: they can read the pod's tokens, use its network and
  reach the wrapper API. The operator sets nothing for them, so they must set `HTTPS_PROXY`
  (`http://127.0.0.1:3128`) and the CA (`ca.crt` of the volume `ca-cert`) themselves. They may mount
  a [volume claim template](#volumes-of-a-session) of the Session by its name. A Session without that
  template fails.
- **Hooks.** At most 16 per list and 512 KiB of `shell` per Agent; each has exactly one of
  `shell` and `configMapRef`, and runs in list order. A `shell` without a shebang runs with
  `/bin/sh`.
- **Idle end.** `idleTimeout` (default `1h`, `0` never) is how long Claude may be idle before the
  Session [ends](docs/triggers.md#alive-or-ended).
- **Stopping.** `stopMessage` (at most 16 KiB, no slash or shell command) is typed to Claude when the
  pod is told to stop, and `stopHooks` run within `terminationGracePeriodSeconds` (default
  180, at least 30). On a hard kill or the loss of the node, nothing runs.

Of how its agent container is isolated, an Agent can change only `runtimeClassName` and
[`gVisor`](#gvisor). Its `annotations` must start with
`prometheus.io/`, `checksum/`, `cluster-autoscaler.kubernetes.io/` or `karpenter.sh/`
(others select AppArmor and seccomp profiles, extra networks or injected sidecars), projected
service account tokens are refused, and so are environment variables that override the proxy
or the CA of the operator. An `AgentHttpEgress` rule injects a credential over `http` only
towards a Service of the cluster.

### Self-command and self-close

An agent can get two tools for its own session, from an MCP server `session` inside the
wrapper: to run an allowed `/command` in it and go on with its task, and to end it when nothing
is left to do. Off by default, apart from `/compact` with a text, which
[self-compaction](#self-compaction) allows. [examples/self-command.yaml](examples/self-command.yaml) has one
Agent.

```yaml
kind: Agent
spec:
  selfCommand:
    enabled: true           # default false
    allowedCommands:        # this is the default
      - compact *           # any text after it
      - reload-plugins      # exactly this
      - reload-skills
      - self-close          # not a Claude command: allows the tool self_close
```

- **The list.** `name` allows the bare command, `name *` also any text after it; names are
  written without `/` and compared exactly. Your list replaces the default. Without `self-close`
  in it, `self_close` is refused; with an empty list every call is refused. `/exit`, `/quit`,
  `/login` and `/logout` are refused even when listed.
- **`self_command`** takes `command`, for example `/compact keep the ticket number`, and
  optionally `next`. The command runs when the current reply is over, as a turn of its own.
  Then `next` is typed, or `The command ran. Go on with your task.`, also after a command that
  failed. `next` is a message: a command is refused there. Several commands run in order,
  followed by one message, the last `next` given.
- **Messages** from outside that arrive meanwhile wait, on both lanes, and come after that. One
  typed into the reply before the call runs before the command.
- **`self_close`** takes an `explanation`. The reply is finished, waiting messages are handled,
  and the Session ends at once, also with `idleTimeout: 0`. Background work is ended too. The
  `stopHooks` run with `AASO_STOP_REASON=self_close`; `stopMessage` is not typed. A new event
  starts a new Session. The history shows the reason `self_closed`, with the first 4096
  characters of the explanation as `message`.
- An interrupt drops waiting commands and the wish to close, but only while a turn runs. Otherwise
  it is refused with 409 `no_turn` and drops nothing.
- A changed list applies when the next pod of a session starts.
- While `enabled` is true, or the Session has a [room](#chat), `session` is refused as a name in
  `mcpServerRefs`.
- An Agent whose `claudeSettings` has `allowedMcpServers` must allow the server `session`, on
  `127.0.0.1`.

What you have to know:

- The list is a guide, not a wall: an agent with a shell can reach the wrapper's port in its own
  pod and type any command there.
- A command that opens a panel or asks a question can swallow messages. The wrapper closes these
  with ESC after 10 s, so that nothing is chosen: `/cost`, `/usage`, `/status`, `/help`,
  `/tasks`, `/skills`, `/mcp`, `/memory`, `/permissions`, `/hooks`, `/plugin`, `/add-dir`,
  `/effort`, `/model` (also with a name) and `/autocompact` without a value.
- `/config` must not be on the list: the ESC does not close it, the next message is lost as key
  presses, and in the test they switched auto-compact off.
- `/reload-plugins` changes no MCP tools without `--force`, which needs `reload-plugins *`.
- `compact *` in a loop keeps a session going for ever. There is no limit.
- `skill *`, for a skill of your own, also allows more skills in the text behind it.
- `effort`, `config` and `autocompact` change the settings of the session. With
  [self-compaction](#self-compaction) on, `autocompact` changes no window: the one of its settings
  wins.
- After `self_close` the conversation cannot be continued.

### Self-compaction

A session with a large context is slow and dear, and the agent knows best when to compact and what
to keep. So the wrapper asks it, by typing a short message into its session. On by default.

```yaml
kind: Agent
spec:
  selfCompaction:
    enabled: true             # default true
    minTokens: 200000         # no nudge up to here; at or below it the rules start anew
    idleAfter: 15m            # asked after this idle time
    urgentIdleAfter: 45m      # told after this idle time
    maxTokens: 400000         # above this it is asked also in a running turn
    repeatTokens: 50000       # the same nudge again only after this much more context
```

- **The context** is the input, cache read, cache creation and output tokens of the last answer of
  the main agent. Subagents are not counted. After a start, resume, `/clear` or compaction it is
  unknown until the next answer, and nothing is sent.
- **One check a minute,** one nudge at a time. None while a message is being typed or waits, a
  self-command waits, a question is open or the session is ending.
- **The agent decides.** It compacts with [`self_command`](#self-command-and-self-close)
  `/compact <what to keep>`, which is allowed here also without `selfCommand`; every other command
  still needs it. A nudge that is ignored forces nothing.
- **Nothing more is typed** after the compaction when the nudge alone started the turn and the
  agent gave no `next`. In a running task the agent goes on as usual.
- **The idle end does not move:** a nudge, its answer and its `/compact` do not count for
  `idleTimeout`. An `idleTimeout` below `idleAfter` or `urgentIdleAfter` ends the session before
  that nudge.
- "Cache expiring" after 45 minutes is true for a subscription. With an API key the cache lasts
  5 minutes unless the Claude setting `promptCacheTtl` is `1h`.
- **Auto-compaction** stays on as a safety net, with a window of 1M (capped at the model's own),
  and idle compaction is off. `autoCompactEnabled`, `autoCompactWindow` and `idleCompaction` in
  `claudeSettings` of the Agent win.
- Each nudge costs one turn on the full context. The history shows it as `session.nudged` and as a
  `user.message` of source `nudge`.
- While it is on and `selfCommand` is off, an MCP server named `session` in `mcpServerRefs` takes
  the place of the wrapper's: there are no nudges, and the Agent's `Accepted` condition says so.
- A change applies when the next pod of a session starts.

## Chat

Sessions that name the same `AgentsChat` see each other and send each other messages: to one
session, or to the whole room if the sender may. A new Session is started with `session_start` of
the [MCP server](#mcp-server-for-data). Off by default: `chat.enabled` of the chart. [docs/chat.md](docs/chat.md) says how, and what you have
to know before you turn it on. [examples/chat.yaml](examples/chat.yaml) has a planner and a
pool of reviewers.

## gVisor

One switch runs the agent container, so the wrapper, Claude and all their commands, inside
[gVisor](https://gvisor.dev): a second, small kernel between them and the kernel of the node.
Nothing is installed on the nodes. [examples/gvisor.yaml](examples/gvisor.yaml) has one Agent.

```yaml
kind: Agent
spec:
  gVisor:
    enabled: true        # default false
    # image: ...         # another gVisor version; default: the operator's
```

- The default image is the chart's `controller.gvisorImage`.
- A changed value applies when the next pod of a session starts.
- `gVisor.enabled` together with `runtimeClassName` or `securityContext.supplementalGroups` is
  refused.
- `gVisor.image` is trusted code: its launcher runs outside the sandbox, in the agent container
  without seccomp and AppArmor.
- Only the agent container runs in gVisor. The proxy and your own init containers and sidecars
  stay ordinary containers beside it. The files and processes of the proxy, with the
  credentials, are not visible from inside.
- The memory limit of each container counts as before.
- gVisor uses the pod's own network (host mode): loopback and the Cilium policy work as before.
  Network calls use the pod's Linux network code instead of gVisor's own, so the isolation is
  somewhat weaker there.
- The agent container starts `/usr/bin/tini -- /usr/local/bin/wrapper`. The entrypoint of an own
  harness image is not used. No volume may be mounted at or below `/aaso`.
- `/tmp` of the harness image has to be a real folder, not a link.

gVisor makes it much harder to break out of the pod. It does not stop an agent from spending the
credential through the allowed host, or from sending data out through allowed hosts.

### What it needs

Image volumes: Kubernetes 1.35 or newer, and containerd 2.1 or newer. And:

| Applies to | What | Why | What it means |
|---|---|---|---|
| the agent container | seccomp `Unconfined` | gVisor sets up its own namespaces and mounts; without it: exit code 128 | someone who breaks out of gVisor finds more of the kernel open than in a session without gVisor |
| the agent container | AppArmor `Unconfined`, on nodes that use AppArmor | the default profile forbids mounts | the same, for file rules |
| the agent container | group = the pod's `fsGroup` | only one group exists inside; otherwise volumes cannot be written | nothing new |
| the pod | no rights; one image volume and one small volume in memory | gVisor's files and state | nothing |
| the namespace | must not enforce the Pod Security levels `baseline` or `restricted` | they refuse `Unconfined` | such namespaces cannot run gVisor sessions; levels that only warn or audit are fine |
| the node | Linux 5.9 or newer, x86_64 or ARM64, user namespaces for ordinary users: `user.max_user_namespaces` above 0, `kernel.unprivileged_userns_clone` 1 where it exists, `kernel.apparmor_restrict_unprivileged_userns` 0 on Ubuntu | gVisor's own needs | checked by nobody in advance; a failure shows in the Session |

The operator sets the first three, also over `harness.securityContext`. What stays as it is:
non-root, no capabilities, no privilege escalation, not privileged, no device, nothing of the
node mounted.

A registry mirror that rewrites the images of containers leaves image volumes alone: name the
mirror in `controller.gvisorImage.repository`. The pod's pull secrets are used.

### When it cannot start

There is no check in advance and no silent fallback. The container ends with exit code 128, and
the Session's message shows gVisor's own line with a hint, for example that seccomp or user
namespaces are blocked. The usual rule for runs that fail to start applies. An image that cannot
be pulled shows in the message while the Session starts.

A volume whose root folder or single file the agent's user cannot open stops the start. Without
gVisor only the access fails. This is likely with NFS, where `fsGroup` is not applied.

### What differs inside

`kubectl exec` and exec probes land beside the sandbox, not in it. A command goes into it with:

```sh
kubectl exec POD -c agent -- /aaso/gvisor/runsc --root=/aaso/run exec agent COMMAND
```

Volumes: RBD, CephFS, NFS, local-path, `emptyDir`, `subPath`, and read-only ConfigMap and Secret
work, with git, sqlite and continuing in a new pod. `hostPath` works only through a
PersistentVolume, since `volumes` refuses it. Four things differ from an ordinary container:

- File locks do not reach out of the sandbox. Between processes of one session they work. Between
  two sessions, or a session and an ordinary pod, that share a CephFS or NFS volume, neither sees
  the lock of the other. No gVisor flag changes that. So no database and no cache that relies on
  file locks may be shared by several gVisor sessions. The same is expected, not measured,
  between Claude and an own sidecar on a shared volume.
- inotify does not report changes made from outside. Looking again does show them.
- Unix sockets and named pipes made inside do not appear on the volume, so an own sidecar cannot
  be reached that way. Use a loopback port.
- Only one group exists inside; files of other groups and users show as nobody.

It is slower. Measured on a cluster: starting many processes about 2 to 3 times, many small
files 2 to 4 times, a sync after thousands of new files on RBD about 10 times. In a local test
with volumes in RAM up to 13 times, `git add` up to 100. Plain computing is about the same. A
session takes about 30 MiB more memory.

The memory limit is not in `/sys/fs/cgroup` inside, so programs that read it there do not find it.

## History

Finished runs stay readable at `/v1/history` of the API, also when their Session is gone. The
addresses are in [docs/api.md](docs/api.md#history).

- `historyHours` of a `SessionPool` says for how long, counted from the end of a run: default
  72, at most 87600, 0 keeps none.
- `--default-history-hours` of the controller and the API (chart:
  `controller.defaultHistoryHours`) is the same for a Session without a pool, default 72.
- The `metadata.labels` of a pool are copied into each Session it makes from its queue, and can be
  filtered by. Those under `helm.sh/` and `app.kubernetes.io/` are left out. A label of the pool
  wins over one of the message. A Session holds at most 64 labels, those of the message first.
- The data of a run whose time is over is erased within the next hour if its Session is gone;
  while the Session exists only the entry in the history goes, and its events stay readable at
  `/v1/events` with a token.
- Before you take a namespace out of the served ones, delete its Sessions and let their history
  end: what is left of them afterwards is never erased.

Before you use it:

- Reading needs no login. Whoever reaches the API port reads the prompts, answers and tool
  outputs of all pools. `networkPolicy.enabled` is off by default: then that is every pod of the
  cluster. Turn it on and list the readers in `networkPolicy.apiIngressFrom`, or set
  `historyHours: 0`. An ingress in front of the API must leave out `/v1/history`.
- Masking covers known secrets only.
- An agent that reads history reads text of others, which may hold instructions: give it few
  tools and little egress. [examples/history.yaml](examples/history.yaml) shows the rule.
- If the database is lost, events stay in the bucket for ever: put a deletion rule on it, longer
  than the longest history time and the longest life of a Session.

## MCP server for data

The API can serve sessions, history, messages, the queue, the trigger log and the rooms of the
[chat](#chat) as MCP tools, so that agents and people can use them. It runs on a port and Service of its own and is off by default:

```yaml
mcpServer:
  enabled: true
  port: 8090
  # message_send and session_start refuse /command, @path and !shell texts unless switched on
  # here. enableExclCommands gives everyone with those tools a shell in the session pods.
  enableSlashCommands: false
  enableAtCommands: false
  enableExclCommands: false
  auth:                     # at least one of the two; both may be set
    # At least 32 characters, random: value, or secretFrom (a Secret of the release namespace).
    token: {value: "", secretFrom: {name: data-mcp, value: token}}
    # audience: a name of its own, not a client id.
    oidc: {issuer: "", audience: ""}
  # https://host, without a path. Needed for the ingress, the HTTPRoute and for people to log in.
  publicURL: ""
  ingress: {enabled: false, className: "", annotations: {}, tlsSecret: ""}
  # Attaches to a Gateway that is already there: [{name, namespace, sectionName}].
  httpRoute: {enabled: false, annotations: {}, parentRefs: []}
  # A Gateway of its own for the HTTPRoute, instead of parentRefs.
  gateway: {enabled: false, className: "", annotations: {}, tlsSecret: ""}
networkPolicy:
  enabled: true
  mcpIngressFrom: []        # your ingress controller or the proxies of your Gateway
```

A valid login opens every tool and every pool, deleting included. The tools, logins and risks
are in [docs/mcp.md](docs/mcp.md); [examples/data-mcp.yaml](examples/data-mcp.yaml) and
[examples/dream.yaml](examples/dream.yaml) show agents that use it.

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
