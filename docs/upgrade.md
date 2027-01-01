# Upgrade

The project is alpha: the API is `any-agents.io/v1alpha1` and may change without a migration path.
A section below is named after the version you upgrade from. Before you upgrade, read the one of
your version and every one above it. A version without a section has no notes of its own.

`helmfile.yaml` installs the published chart, whose images have its version. In your clone, set the
version of the release there:

```yaml
    chart: oci://ghcr.io/damnedmaker/charts/any-agents-session-operator
    version: "X.Y.Z"    # the new release
```

An `image.tag` in `helmfile.values.yaml` would keep the old images: remove it. Then run
`helmfile apply` (with helm-diff) or `helmfile sync`. The CRDs are templates of the chart, so this
updates them too. The wrapper image is named by each `Agent` (`spec.harness.image`): set it there,
when the notes below say so or to get what a release adds to the wrapper.

## Secrets

`helmfile apply` needs `secrets.yaml` again ([install](install.md#secrets)). If you kept the
file, use it as it is. If you deleted it, either

- make it again (`make-secrets.sh` with the same flags), which gives a new admin token and MCP
  gateway key, or
- keep the Secrets and name them with `secretFrom`. A Secret the release made is removed when
  its value is, unless it is told to stay first:
  `kubectl annotate secret NAME helm.sh/resource-policy=keep`. Then drop `secrets.yaml` from
  `helmfile.yaml` and set, in `helmfile.values.yaml`:

  ```yaml
  adminToken:
    secretFrom: {name: aaso-any-agents-session-operator-admin, value: token}
  mcpGatewayKey:
    secretFrom: {name: aaso-any-agents-session-operator-mcp-key, value: key}
  # only if you had one: {name: aaso-any-agents-session-operator-pull, value: .dockerconfigjson}
  ```

## From 0.30.0

**Breaking:** `spec.nudges` of an `Agent` has no default list any more. An `Agent` without the field
gets no [nudges](agents.md#nudges).

- A stored `Agent` keeps the three default entries it was given, also through an apply that leaves
  the field out. To keep them, write them into your manifest, as
  [`examples/self-command.yaml`](../examples/self-command.yaml) does. To remove them, apply
  `nudges: []`.
- The list is now replaced as a whole. Server-side apply (also Helm 4) reports a conflict on
  `.spec.nudges` if another writer set the stored entries, for example one that created the `Agent`
  without server-side apply. Apply once with `--force-conflicts` then.
- A release that already sets `nudges: []` must be applied again after the CRD upgrade: a deploy
  that sees no diff may skip it, and the stored entries stay.

## From 0.29.0

**Breaking:** `pace.close`, with `wait`, `latest` and `resume`, is gone. The new CRD has no such
field, so a stored pool loses it: until you set [`pace.selfClose`](usage.md#close-themselves), which
needs `soft` and `hard`, no Session of it is asked or ended. No Session is resumed any more.

`pace.hard` now has `notBelow: 50`, so it holds new Sessions from half of the limit only. With
`selfClose` it also ends asked, idle Sessions. The trigger kind `handoff` is now the operator's: a
message to a pool may not name it, also when `spec.triggerKinds` lists it. Coming from 0.28.0, read
the next section too.

## From 0.28.0

A `SessionPool` with `pace.soft` now has `notBelow: 10`, so nothing is told under 10% of the limit,
and sends [the all-clear](usage.md#the-all-clear). A run already told of the soft line may be told
once more.

## From 0.26.0

`aaso_tokens_total` has the new label `subagent_type`, and the two `aaso_context_*tokens` gauges
have `model`: add them where a query or rule names the labels. The wrapper image stays. After a
rollback the tokens counted by the new release are not served until you upgrade again.

## From 0.25.0

**Breaking:** a message to a pool may name a trigger `kind` only if the pool lists it in
[`spec.triggerKinds`](api.md#keys). Every `SessionPool` that receives messages with a trigger needs
the field, for [any-agents-matrix-connector](https://github.com/damnedmaker/any-agents-matrix-connector):

```yaml
spec:
  triggerKinds: [matrix]
```

Until a pool has it, such a message is refused with 400, and the connector drops it. The chart
brings the CRD with the field, so upgrade it first. To lose no message of the connector:

1. Stop the connector.
2. Upgrade the chart.
3. Set `triggerKinds` on the pools.
4. Start the connector: it goes on from its saved place and reads each room back, at most 500
   events ([its runbook](https://github.com/damnedmaker/any-agents-matrix-connector/blob/main/docs/runbook.md#restarts-and-the-saved-place)).

Setting the field replaces the waiting [warm](warm.md) Sessions of the pool once; living ones are
untouched. After a rollback the old CRD drops the field: set it again on the next upgrade.

## From 0.24.0

The project moved to the GitHub organization `damnedmaker`: from 0.24.1 the images and the chart are
published to `ghcr.io/damnedmaker`, and nothing new appears under the old owner. Install the chart
from `oci://ghcr.io/damnedmaker/charts/any-agents-session-operator`, and change `image.repository`
in your values and `spec.harness.image` of every `Agent`.

## From 0.23.0

- **Nudges are a list,** [`spec.nudges`](agents.md#nudges) of the Agent, with the conditions
  `contextLimit`, `inactivityTime`, `toolWaitTime`, `sessionTokenUsage`, `authTokenUsage` and
  `authMonthlyCost`. The last two need `monitorUsage` in the `AgentAuth`.
  `selfCompaction.minTokens`, `maxTokens`, `idleAfter`, `urgentIdleAfter` and `repeatTokens` are
  gone: remove them from your Agents, and write them as a list if they were not the defaults (the
  defaults too [since 0.30.0](#from-0300)).
- `selfCompaction.enabled: false` no longer stops the nudges, and the default texts ask for
  `/compact`: set `nudges: []` too.
- An agent's own `/compact` is now refused below 150000 tokens of context
  ([`selfCompaction.minimumContextUse`](agents.md#self-compaction), `0` for no limit).
- A nudge is no longer repeated as the context grows, and its text has no numbers.
- The history event `session.nudged` has `name` instead of `reason`, and the metric
  `aaso_compaction_nudges_total{reason}` is now `aaso_nudges_total{nudge}`.
- The wrapper protocol is now `6`. Upgrade the operator and the wrapper image of every `Agent`
  (`spec.harness.image`) together: between the two steps new runs fail with the condition
  `StartFailed`, and the log of the `agent` container names the image to set.
- Sessions that started before the upgrade go on. This holds only for pods on wrapper protocol
  `5`: a pod still on protocol `4` is given up.
- A migration adds the column `models` to `history`, and the version before runs beside it. A run
  that was alive during the upgrade can miss tokens in its [`models`](api.md#history).
- While the old and the new copies both run, an old one that reaches a new pod can give its run up.
- After a rollback the old operator gives up the runs that speak protocol `6`. Set the wrapper
  images back together with it.
- New: [`rateLimit`](triggers.md#rate-limit) and [`find`](triggers.md#a-session-named-by-a-branch)
  of a `Webhook`. Set them only once all copies that take webhooks are new: an old copy ignores
  `rateLimit` and refuses a `Webhook` that uses `find`, with 503. A migration adds the table
  `webhook_hits`.
- Before you go back to 0.23.0 or older, remove both: the old CRD drops `rateLimit` without a word,
  and a `Webhook` with `find` stops taking events. The old CRD also drops an Agent's `spec.nudges`,
  `minimumContextUse` and `minimumContextUseRefusalNudge`, so after going back to 0.23.0 custom
  nudges are lost and the old `selfCompaction` defaults apply unless the old fields are restored.

## From 0.22.0

- New: [`tokenMax`](agents.md#token-limit) of the `Agent` limits the tokens of a Session. It is off by
  default and needs no newer wrapper image than 0.22.0. A run from before the upgrade counts from the
  upgrade. Before you go back to 0.22.0 or older, do as for `runMax` below.
- New: [`runMax`](agents.md#run-time-limit) of the `Agent` limits the run time of a Session. It is off
  by default and needs no newer wrapper image than 0.22.0. A run from before the upgrade counts from
  when the operator first sees a non-zero `runMax` for that run, not from the upgrade.
- Before you go back to 0.22.0 or older, set `runMax: 0s` and continue or stop the Sessions with the
  condition `RunMaxReached`: that version takes them for ended and deletes them with their volumes.

## From 0.21.0

**Breaking:** the wrapper API of a session pod now asks for a password ([wrapper](wrapper.md)) and
speaks protocol `5`. Upgrade the operator and the wrapper image of every `Agent`
(`spec.harness.image`) together: between the two steps new runs fail with the condition
`StartFailed`, and the log of the `agent` container names the image to set.

- Sessions that started before the upgrade go on. Their pods have no password until the run ends;
  the next run has one. [Warm](warm.md) sessions that wait are replaced by ones with a password.
- While the old and the new copies both run, an old one that reaches a new pod can give its run up.
- The API now reads `mcpGatewayKey` also without `chat.enabled`. The chart sets this.
- A changed `mcpGatewayKey` changes every password: the operator can then not reach the pods that
  run. Messages to them wait, and such a run does not end for being idle. Change the key when no
  run is under way, or stop the Sessions, which closes the messages that wait.
- After a rollback the old operator gives up the runs that speak protocol `5`. Set the wrapper
  images back together with it.

**Breaking:** reading the [history](history.md) needs a token: `GET /v1/history` and the reads of a
run answer 401 without one. The admin token reads every run, a pool token the runs of its pool
only; runs of a Session without a pool are for the admin. A client of the history must send
`Authorization: Bearer <token>`. For an agent that reads over HTTP, let its `AgentHttpEgress` rule
add the token ([examples/history.yaml](../examples/history.yaml)). The
[MCP server for data](mcp.md#mcp-server-for-data) has its own login and does not change.

**Breaking:** a `Webhook` without `auth` is refused. It takes no event, a sender gets 503 and its
condition `Accepted` is `False` with the reason `NoAuth`. Upgrade the chart first (the old CRD does
not know `none`), then give every such Webhook `auth.hmac` or `auth.token`, or
`auth: {none: {}}` to leave it open on purpose. List them with:

```sh
kubectl get webhooks -A -o json | jq -r '.items[] | select(.spec.auth == null) | .metadata.namespace + "/" + .metadata.name'
```

## From 0.19.0

New Sessions are named `<pool>-<10 random characters>` instead of `session-<uuid>`; a long pool
name is cut so that the whole fits 52 characters. Existing Sessions keep their names and there is
no migration.

- Update whatever matches `session-*`: scripts, dashboards, globs over volume folders.
- From an older version, upgrade to 0.19.0 first, which reads the stored names, and roll it out
  to all replicas before you go on.
- Do not roll back past 0.19.0.

## From 0.18.0

Running Sessions go on. There is no migration and the wrapper protocol does not change. The
PostgreSQL driver (pgx 5.14) changes two things for your database:

- With `sslmode=verify-ca` and no root certificate (`sslrootcert`, `PGSSLROOTCERT` or
  `~/.postgresql/root.crt`) in `database.url`, the certificate must now name the host, as with
  `verify-full`. Before, any certificate of a public authority was accepted. If the operator no
  longer connects, use a URL whose host is in the certificate. Other `sslmode` values and
  `verify-ca` with a root certificate behave as before.
- PostgreSQL 14 is no longer supported by the driver. Use 15 or newer.

## From 0.15.0

- **Sessions are nudged to compact,** on every Agent, also one that was there before:
  [`selfCompaction`](agents.md#self-compaction) is on by default. With it, an agent may send itself
  `/compact` with a text, also without `selfCommand`, and Claude compacts by itself only near the
  model's limit, not at its own default. `selfCompaction.enabled: false` turns all of that off.
- The wrapper's MCP server `session` is therefore in every such session. An Agent without
  `selfCommand` that links an MCP server named `session` keeps it and gets no nudges.
- Set the wrapper image of the new release: an older one ignores the setting.
- [`context`](api.md#context) is new on sessions and runs. Sessions of an older wrapper
  image have no `windowTokens` and no sizes of compactions. A migration adds a column to
  `history` and one to `runs`; the version before runs beside it, but what it counts or records
  during the upgrade has no context.
- `firstTokens` is the first context this version saw in a run. It is not the base load (system
  prompt, tools, memory, first prompt) of a resumed run, which holds the old conversation, or of
  a run alive during the upgrade.

## From 0.14.0

The chat starts no Session any more. `allowNewSessions` of `chatRefs` is gone, and Kubernetes drops
it from stored objects without a word; take it out of your manifests. `chat_send` has no `pool`, and
`chat_members` lists no pools and no waiting sessions. An agent that starts Sessions needs the tool
[`session_start`](chat.md#starting-a-session) of the [MCP server](mcp.md#mcp-server-for-data), through
an `AgentMcpServer` with `sessionHeaders: true`; see [examples/chat.yaml](../examples/chat.yaml).
`message_send` of the MCP server is for a Session only: to start one in a pool use `session_start`.
`POST /v1/messages` is unchanged.

`message_send` of the MCP server now refuses `/`, `!` and `@path` texts by default, and so does
`session_start` without `replyChat`. `mcpServer.enableSlashCommands`, `enableExclCommands` and
`enableAtCommands` turn each on ([commands](mcp.md#commands)).

If you alert on `aaso_mcp_gateway_requests_total`: the 503s of a busy gateway now count with the
result `busy` or `session_limit`, no longer `refused`.

## From 0.13.0

Nothing changes for a pool without [`warmSessions`](warm.md). Running Sessions go on, and
the Agents can keep their wrapper image. The migration adds two columns and changes one index.

## From 0.12.0

`mounts` of a `SessionPool` and a `Session` is gone. The old form no longer works, and Kubernetes
drops it from stored objects without a word. Running Sessions without `mounts` go on. See
[Volumes of a Session](agents.md#volumes-of-a-session) for the new fields.

1. Let living Sessions with `mounts` end, or stop them, and send nothing until the upgrade is
   done. A living Session keeps its own `mounts`: if it needs a new pod after step 2, the path is
   mounted twice, it fails and its volumes are deleted. A Session continued after the upgrade
   starts with an empty `/workspace`, and its old volume is deleted when it ends.
2. Move each `existingClaim` from the pool to `volumes` and `volumeMounts` of the `Agent`. Take it
   out of the pool in the same step. This works with 0.12.0 already.
3. Upgrade the chart, then apply the pools with the new fields at once. The old CRD does not know
   them, so they cannot go first. A pool that was not edited starts Sessions without a volume.

The volume of a template is now named `<name>` instead of `mount-<name>` in the pod. Change an
Agent whose sidecar mounts such a volume by the old name.

A text that starts with `!`, from any caller, now runs in the [shell](wrapper.md#shell-commands)
with the wrapper image of 0.13.0. An older image still types it as text. Look at your
[webhook templates](triggers.md#login-filter-and-prompts) first.

## From 0.11.0

Running Sessions go on. The migration only adds tables and the wrapper protocol stays `4`. Nothing
changes for a login without `monitorUsage`. An Agent whose login is monitored needs the wrapper
image of 0.12.0. An older one reports nothing, so its pools never hold. A Session reports from its
next run on.

A send to a whole room now needs `allowRoomMessages: true` in the sender's `chatRefs` ([chat](chat.md#sending)).

## From 0.10.0

Running Sessions go on. There is no migration, the wrapper protocol stays `4` and Agents can keep
their image. A pool whose room is missing turns `Accepted: False` and keeps its messages. For the
minute in which the API pods are replaced, `kubectl` and Helm may get `failed calling webhook`
when they create a Session or delete one of the [guarded kinds](references.md#what-is-locked);
the operator's own Sessions start as always. Whoever installs the chart now needs the right to make
a `ValidatingWebhookConfiguration`, and a diff with helm-diff needs `--dry-run=server` to show the
certificate as it stays.

## From 0.9.0

Upgrade the chart first, then set the wrapper image of every `Agent` to `0.10.0`, then turn on
`chat.enabled` and make rooms, if you want the [chat](chat.md). Running Sessions are not touched:
they have no room, the wrapper protocol stays `4`, and their key, network rule and pod stay as
they are. The `chatRefs` of a Session cannot be changed, so a running one cannot join a room;
new ones can. The database migration only adds a table and three indexes, so copies of 0.9.0 run
beside it. Extra headers of an `AgentMcpServer` may no longer start with `X-Aaso-`.

## From 0.8.0

Upgrade the chart first, then set the wrapper image of every `Agent` to `0.9.0`. Running
Sessions go on: the wrapper protocol stays `4`. An Agent with
[`selfCommand`](agents.md#self-command-and-self-close) and a wrapper image of 0.8.0 gets no tools and no
error.

## From 0.7.0

**Upgrade while nothing is sent, and stop what runs or let it end first.** The upgrade ends running
Sessions and deletes the finished ones, and there is no way back to 0.7.0 with this database. Then
upgrade the chart and set the wrapper image of every `Agent` to `0.8.0`.

| On 0.7.0 | After the start of 0.8.0 |
|---|---|
| Session with a running pod | **Ended.** Its wrapper speaks protocol 3, the operator 4. The turn is cut, the events saved so far stay in the history with the reason `aborted`, messages that wait are `failed` |
| Session that starts | A failed start, tried again up to 8 times with the image its Agent names |
| Waiting event of a pool | Kept, starts as usual |
| Cut run that waits to be continued | Continued |
| `Finished` or `Failed` Session kept for a later message | **Deleted** with its volumes, raw transcript and subagent files. Its finished runs stay in the history for the time they had |
| Message waiting for such a Session | Lost |
| Ids taken before | Still duplicates |
| `ttlAfterLastActivity` in a SessionPool | Dropped from the object; `kubectl apply` of a file with it is refused |
| `--default-ttl` in `controller.extraArgs` | The controller does not start |

What else changes:

- A message no longer brings back an ended Session: it gets 404 (see
  [docs/triggers.md](triggers.md#alive-or-ended)). Take out `ttlAfterLastActivity` and
  `controller.defaultTTL`.
- Old and new copies disagree about ended Sessions while both run.
- `Webhook` and `Schedule` are new. [Webhooks](triggers.md#webhook) are off until you turn
  them on.

## From 0.6.0

Nothing has to be done. [gVisor](gvisor.md) is off until an Agent turns it on. [From 0.7.0](#from-070) applies too.

## From 0.5.0

The filter `ns` of `GET /v1/sessions` is now `namespace`, and a request with `ns` is 400. A
query of that list that cannot be parsed is 400 too; it used to be ignored. The list is now
ordered by namespace and name (see [docs/api.md](api.md#sessions)). The
[MCP server for data](mcp.md#mcp-server-for-data) is off until you turn it on.

The limit on running Sessions overall is gone, with the chart value `controller.maxSessions` and
the flag `--max-sessions`. Take the flag out of `controller.extraArgs`: the controller does not
start with it. Each pool now runs up to its own `maxSessions`, and all pools together have no
limit, so check the [memory](operations.md#memory) of the controller.
