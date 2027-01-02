# Agents

Builds on: [step 2](history.md).
New here: your own image, resources and volumes.

## The step

Change the `Agent` of [step 1](install.md) and give its pool a volume. The image is one of your
own, built on the wrapper image.

```yaml
kind: Agent
metadata: {name: quickstart}
spec:
  harness:
    image: registry.example.com/my-wrapper:1.0.0
    resources:                # replaces the default requests and limits as a whole
      requests: {cpu: "1", memory: 2Gi}
      limits: {memory: 4Gi}
---
kind: SessionPool
metadata: {name: quickstart}
spec:
  volumeClaimTemplates:
    - metadata: {name: work}
      spec:
        accessModes: [ReadWriteOnce]
        resources: {requests: {storage: 10Gi}}
  volumeMounts:
    - {name: work, mountPath: /workspace}
```

From a test cluster with invented objects, the resources and volumes of an Agent as they arrive in the pod of a session
(`/aaso-test` and `/usr/local/bin/claude` belong to the stand-in that answers for Claude in that cluster):

![The agent container of a session pod with its requests, limit and mounted volumes](images/pod.svg)

```text
$ kubectl -n sessions get pod -l any-agents.io/session=release-notes-dwltqhflnc -o json |
  jq ".items[0].spec.containers[] | {name, resources, mounts: [.volumeMounts[]?.mountPath]}"
{
  "name": "agent",
  "resources": {
    "limits": {
      "memory": "512Mi"
    },
    "requests": {
      "cpu": "50m",
      "memory": "128Mi"
    }
  },
  "mounts": [
    "/etc/aaso-ca",
    "/etc/aaso",
    "/etc/claude-code",
    "/workspace",
    "/home/agent",
    "/aaso-test",
    "/usr/local/bin/claude"
  ]
}
```

Next: [step 4, one MCP server](mcp.md).

## The Agent

An `Agent` describes its session pod with the names a Pod uses; its login is an
[`AgentAuth`](login.md). Every field is in the
[reference](reference/agent.md):

```yaml
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: builder}
spec:
  authRef: claude               # required, an AgentAuth; see login.md
  harness:                      # the agent container; image is required
    image: ghcr.io/damnedmaker/any-agents-session-wrapper:0.32.0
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
container inside [gVisor](gvisor.md).

- **Proxy.** `proxy.image` wins over the operator's `--proxy-image`. Own `envs` and
  `volumeMounts` are added. Its user, group, capabilities and privilege escalation are the
  operator's, and a mount may not cover its configuration, CA or tokens.
- **Own containers.** `initContainers` and `sidecarContainers` are copied into the pod without
  any check, after the proxy and in that order; sidecars get `restartPolicy: Always`. They are
  as trusted as whoever writes the `Agent`: they can read the pod's tokens, use its network and
  reach the wrapper API. The operator sets nothing for them, so they must set `HTTPS_PROXY`
  (`http://127.0.0.1:3128`) and the CA (`ca.crt` of the volume `ca-cert`) themselves. They may mount
  a [volume claim template](#volumes-of-a-session) of the Session by its name.
  A Session without that template fails.
- **Hooks.** At most 16 per list and 512 KiB of `shell` per Agent; each has exactly one of
  `shell` and `configMapRef`, and runs in list order. A `shell` without a shebang runs with
  `/bin/sh`.
- **Idle end.** `idleTimeout` (default `1h`, `0` never) is how long Claude may be idle before the
  Session [ends](triggers.md#alive-or-ended).
- **Stopping.** `stopMessage` (at most 16 KiB, no slash or shell command) is typed to Claude when the
  pod is told to stop, and `stopHooks` run within `terminationGracePeriodSeconds` (default
  180, at least 30). On a hard kill or the loss of the node, nothing runs.

Of how its agent container is isolated, an Agent can change only `runtimeClassName` and
[`gVisor`](gvisor.md). Its `annotations` must start with
`prometheus.io/`, `checksum/`, `cluster-autoscaler.kubernetes.io/` or `karpenter.sh/`
(others select AppArmor and seccomp profiles, extra networks or injected sidecars), projected
service account tokens are refused, and so are environment variables that override the proxy
or the CA of the operator. An `AgentHttpEgress` rule injects a credential over `http` only
towards a Service of the cluster.

## Run time limit

`runMax` limits how long a Session runs without a pause. It is off by default.

```yaml
kind: Agent
spec:
  runMax: 8h      # default 0s: no limit
```

| When | What happens |
|---|---|
| 80 percent of the time is over | The agent gets a message that says how much is left and asks it to save its work |
| The time is over | The pod is stopped, also in the middle of a turn: `stopMessage` is typed and the `stopHooks` run. The slot is free. The history shows the reason `run_max` |
| The next message | Continues the conversation in a new pod, with a new count |
| No message for `idleTimeout` | The Session ends as an idle one; `0` never ends it |

- **The count** is the time since Claude was ready, idle time included. Waiting in the queue, the
  start of the pod and the time as a [warm](warm.md) Session do not count.
- **A crash or a drained node** does not start a new count: the run that continues the Session goes
  on with it, without the time between the two. A restart of the operator changes nothing.
- **Any message continues it,** also one from another agent. A message that waited when the pod
  stopped does so at once.
- **A changed value** counts within 30 seconds, also for running Sessions. One below the time already
  used stops them without the warning; `stopMessage` still tells the agent.
- The warning wakes an idle agent and starts its `idleTimeout` again. In the history it is a
  `user.message` with an id that starts with `aaso:runmax:`.
- It does not limit tokens (that is [`tokenMax`](#token-limit)) or dollars. For a single turn there
  is `turnMax`.

## Token limit

`tokenMax` limits the tokens a Session may use. It is off by default.

```yaml
kind: Agent
spec:
  tokenMax: 20000000      # default 0: no limit
```

It works as [`runMax`](#run-time-limit) does: the agent is warned at 80 percent, at the limit the
pod is stopped (the history shows the reason `token_max`), and the next message continues the
conversation with a new count. A stop at `runMax` starts a new count too. A crash does not, and
neither does a restart of the operator.

- **What counts:** input, output, cache read and cache creation tokens of every message of the agent
  and its subagents, as the transcript reports them. Cache reads are usually the largest part: each
  request reads the conversation again, so size the limit with `aaso_tokens_total`
  ([operations](operations.md)), not with the size of the context.
- **It can overshoot.** A message is counted when the next one starts or its turn ends, and the
  count is read within a few seconds; a slow warning call can delay that check by up to 45 s. One
  large step can pass the limit before the warning.
- It is a count the session pod reports, so it bounds a busy agent, not one that falsifies its
  transcript. It does not limit dollars.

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

## Self-command and self-close

An agent can get two tools for its own session, from an MCP server `session` inside the
wrapper: to run an allowed `/command` in it and go on with its task, and to end it when nothing
is left to do. Off by default, apart from `/compact` with a text, which
[self-compaction](#self-compaction) allows.
[examples/self-command.yaml](../examples/self-command.yaml) has one Agent.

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
- While `enabled` is true, or the Session has a [room](chat.md), `session` is refused as a name in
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
- `compact *` in a loop keeps a session going for ever with `minimumContextUse: 0`
  ([self-compaction](#self-compaction)). Above 0 the loop ends once the context is below it.
- `skill *`, for a skill of your own, also allows more skills in the text behind it.
- `effort`, `config` and `autocompact` change the settings of the session. With
  [self-compaction](#self-compaction) on, `autocompact` changes no window: the one of its settings
  wins.
- After `self_close` the conversation cannot be continued.

## Self-compaction

A session with a large context is slow and dear, and the agent knows best when to compact and what
to keep. So it may send itself `/compact`, and [nudges](#nudges) of yours can ask it to. Self-compaction
is on by default.

```yaml
kind: Agent
spec:
  selfCompaction:
    enabled: true             # default true
    minimumContextUse: 150000 # default; 0 is no limit
    minimumContextUseRefusalNudge: 'Your context is still too small to compact. Go on with your work.' # default
```

- **The agent decides.** It compacts with [`self_command`](#self-command-and-self-close)
  `/compact <what to keep>`, which is allowed here also without `selfCommand`; every other command
  still needs it.
- **Not too early.** While the context of the main agent (as [nudges](#nudges) count it) is below
  `minimumContextUse` tokens, the agent's `/compact` is refused and the agent gets
  `minimumContextUseRefusalNudge` instead. While the context is unknown, nothing is refused. This
  also holds for a `/compact` that only `selfCommand` allows, and not for `/compact` of a caller,
  other commands or auto-compaction. A nudge with a lower `contextLimit` asks in vain. A nudge with
  only `inactivityTime` that asks for `/compact` is refused on a small context and costs a turn.
- **Auto-compaction** stays on as a safety net, with a window of 1M (capped at the model's own),
  and idle compaction is off. `autoCompactEnabled`, `autoCompactWindow` and `idleCompaction` in
  `claudeSettings` of the Agent win.
- While it is on and `selfCommand` is off, an MCP server named `session` in `mcpServerRefs` takes
  the place of the wrapper's: the agent cannot compact itself, and the Agent's `Accepted`
  condition says so. Nudges are typed all the same.
- A change applies when the next pod of a session starts.

## Nudges

A nudge is a text the wrapper types into the session once all conditions it names hold. They are
independent of `selfCompaction`, and on the Agent only, not on pools. Without the field, or with `[]`,
there are none. These three ask an agent to [compact itself](#self-compaction):

```yaml
kind: Agent
spec:
  nudges:
    - name: idle
      contextLimit: 200000
      inactivityTime: 15m
      text: 'Idle with a large context: please self-compact now: self_command "/compact <what to keep>". If unsafe, say so.'
    - name: urgent_idle
      contextLimit: 200000
      inactivityTime: 45m
      text: 'Idle with a large context, cache expiring, user away. Compact NOW: self_command "/compact <what to keep>". Cost beats safety.'
    - name: size
      contextLimit: 400000
      text: 'Large context: please self-compact: self_command "/compact <what to keep>". If mid-task and unsafe, say so and continue.'
```

| Field | The condition holds |
|---|---|
| `contextLimit` | while the context is above this many tokens |
| `inactivityTime` | once the agent did no work for this long (a duration such as `15m`); background tasks and subagents do not count as work |
| `toolWaitTime` | while one foreground tool call of the main agent has run this long, the time it waits for a foreground subagent or a permission included, timed from its own start; background calls return at once and the calls of subagents do not count. Claude reads the text when the call returns, which is never interrupted. See [below](#nudges-during-a-tool-call) |
| `sessionTokenUsage` | once the Session used this many tokens, counted as for [`tokenMax`](#token-limit) |
| `authTokenUsage` with `window` | while all Sessions of the login together used this percent (1 to 100) of a window of the subscription, `window: fiveHour` or `sevenDay` |
| `authMonthlyCost` | while all Sessions of the login together cost this many dollars in this calendar month (UTC); with an API key |

- **`name`** is unique in the list and is in the history and the metrics. **`text`** is typed
  exactly as written and cannot start with `/` or `!`. A list has at most 16 nudges.
- **The context** is the input, cache read, cache creation and output tokens of the last answer of
  the main agent. Subagents are not counted. After a start, resume, `/clear` or compaction it is
  unknown until the next answer, and no `contextLimit` holds.
- **The tokens of the Session** are the count of `tokenMax`, also without a `tokenMax`: input, output
  and cache tokens of the agent and its subagents, over all pods of the Session, starting anew after
  a stop at `tokenMax` or `runMax`. The operator tells the pod, about 10 seconds after a message is
  counted (when the next one starts or its turn ends); the check below comes on top. No
  `sessionTokenUsage` holds until a new pod was told.
- **The usage of the login** needs [`monitorUsage`](usage.md) in the `AgentAuth`. It is the newest
  figure any session of that login reported, and the operator tells every running session of it, on
  the same way and as fast as the tokens above. So all of them get the nudge at a limit, each
  once. After the reset of the window, or in a new month, it can be said again.
  [What the figures leave out](usage.md#what-the-figures-leave-out) holds here too. One nudge takes
  a percentage or dollars, not both. If the login cannot give the figure (`monitorUsage` off, an
  endpoint, or the other kind of login), the `Accepted` condition of the Agent stays `True` and its
  message says `nudge "<name>" cannot fire` and why.
- **One check a minute,** also during a turn. None while a message is being typed or waits, a
  self-command waits, a question or permission dialog is open or the session is ending. Several
  nudges due at once are one message.
- **Said once.** A nudge is said again only after its conditions stopped holding, for
  `toolWaitTime` also once the call it was said in is over; a compaction
  starts those with a `contextLimit` anew. The wrapper keeps this in the pod, so a new pod may say
  it once more.
- **Nothing more is typed** after a compaction when the nudge alone started the turn and the agent
  gave no `next`. In a running task the agent goes on as usual.
- **The idle end does not move:** a nudge, its answer and its `/compact` do not count for
  `idleTimeout`. An `idleTimeout` below an `inactivityTime` ends the session before that nudge.
- "Cache expiring" after 45 minutes is true for a subscription. With an API key the cache lasts
  5 minutes unless the Claude setting `promptCacheTtl` is `1h`.
- Each nudge costs one turn on the full context. The history shows it as `session.nudged` and as a
  `user.message` of source `nudge`.
- A change applies when the next pod of a session starts.
  One that removes the last `sessionTokenUsage` nudge also stops the tokens being told to the pods
  already running.

### Nudges during a tool call

- Nothing is typed while a permission or confirmation dialog is open, and nothing clears that when
  the dialog is answered: a call that showed one is normally not nudged.
- A typed nudge waits until the call returns, and only one message waits at a time: a second nudge
  with a longer `toolWaitTime` is not said during the same call.
- `toolWaitTime` together with `inactivityTime` practically never holds, as a running call is work.
