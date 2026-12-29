# Watching, stopping and history

Builds on: [step 1](install.md).
New here: watching a Session, stopping it and reading what it did.

## Watch, stop and read

A `Session` is the object the operator makes from your prompt. With the `auth` function, `$api` and `$name` of [step 1](install.md#ask):

```sh
kubectl -n sessions get session            # phase, run, pool, age of the living ones
curl -sS -H @<(auth) -X POST $api/sessions/sessions/$name/stop
curl -sS -H @<(auth) "$api/history?namespace=sessions&pool=quickstart"   # once it has ended
```

An entry has `uid` and `run`; `curl -sS -H @<(auth) $api/history/UID/RUN` gives the events of that run.

What this looks like, from a test cluster with invented objects (pool `release-notes`). The living Sessions:

![Terminal: kubectl get sessions lists one Session of the pool release-notes, phase Running, run 1](images/sessions.svg)

```text
$ kubectl -n sessions get sessions
NAME                       PHASE     RUN   POOL            AGE
release-notes-f4sqa7epsi   Running   1     release-notes   10s
```

One of them described:

![Terminal: kubectl describe of the Session shows its Agent, pool and prompt in the spec, and in the status the Job, pod IP, run 1 and phase Running](images/session.svg)

```text
$ kubectl -n sessions describe session release-notes-f4sqa7epsi
Name:         release-notes-f4sqa7epsi
Namespace:    sessions
Labels:       <none>
Annotations:  <none>
API Version:  any-agents.io/v1alpha1
Kind:         Session
Metadata:
  Creation Timestamp:  2026-12-29T05:38:21Z
  Finalizers:
    any-agents.io/slot
    any-agents.io/cleanup
  Generation:        1
  Resource Version:  2026
  UID:               b65eb67d-3796-4749-9460-6c713e0ca676
Spec:
  Agent Ref:  release-notes
  Pool Ref:   release-notes
  Prompt:     notes Write the release notes for 1.4.0.
Status:
  Claude Session ID:    b5d73685-0614-4574-bef0-ce256d10cb3b
  Job Name:             release-notes-f4sqa7epsi-b65eb67d-1
  Last Activity:        2026-12-29T05:38:30Z
  Observed Generation:  1
  Phase:                Running
  Pod IP:               10.210.1.6
  Run:                  1
  Running Since:        2026-12-29T05:38:29Z
Events:                 <none>
```

The same Session from the API, with the token of its pool:

![Terminal: curl of the Session in the API answers JSON with agent, pool, phase Running, run 1, no unread messages and the last activity](images/status.svg)

```text
$ curl -fsS -H "Authorization: Bearer $token" \
  "$api/sessions/sessions/release-notes-f4sqa7epsi" | jq .
{
  "namespace": "sessions",
  "name": "release-notes-f4sqa7epsi",
  "uid": "b65eb67d-3796-4749-9460-6c713e0ca676",
  "agent": "release-notes",
  "pool": "release-notes",
  "phase": "Running",
  "run": 1,
  "unread": 0,
  "lastActivity": "2026-12-29T05:38:30Z"
}
```

The history after it was stopped:

![Terminal: curl of the history answers one finished run with its prompt, the reason stopped, start and end times and the api trigger example-1](images/history.svg)

```text
$ curl -fsS -H "Authorization: Bearer $admin" "$api/history?namespace=sessions" | jq .
{
  "runs": [
    {
      "uid": "b65eb67d-3796-4749-9460-6c713e0ca676",
      "namespace": "sessions",
      "session": "release-notes-f4sqa7epsi",
      "run": 1,
      "agent": "release-notes",
      "pool": "release-notes",
      "labels": {},
      "prompt": "notes Write the release notes for 1.4.0.",
      "reason": "stopped",
      "startedAt": "2026-12-29T05:38:21.228778Z",
      "endedAt": "2026-12-29T05:38:34.498212Z",
      "eraseAt": "2027-01-01T05:38:34.498212Z",
      "trigger": {
        "kind": "api",
        "name": "",
        "id": "example-1",
        "from": "",
        "at": "2026-12-29T05:38:21.214295605Z"
      },
      "message": "stopped"
    }
  ]
}
```

Next: [step 3, your own image and volumes](agents.md).

## History

A finished run stays readable at `/v1/history` of the API for the `historyHours` of its pool,
also when its Session is gone. The addresses, filters and fields are in
[api.md](api.md#history). The [MCP server for data](mcp.md#mcp-server-for-data) reads it too.
[examples/history.yaml](../examples/history.yaml) has an agent that reads it.

**Reading needs a token.** The admin token reads the prompts, answers and tool outputs of every
run. The token of a `SessionPool` reads the runs of its pool only, and none of a Session without a
pool.

## How long

- `historyHours` of a `SessionPool` is counted from the end of a run: default 72, at most 87600,
  0 keeps none.
- `--default-history-hours` of the controller and the API (chart:
  `controller.defaultHistoryHours`) is the same for a Session without a pool, default 72.
- The hours are fixed when the run ends: a later change of the pool does not move it.
- With 0 hours, and for a run that ends after its pool was deleted, there is no history.
- A run in progress is not listed. A run that never started (`boot_failed`, `never_started`) is
  listed too, with little or no content. A Session that was removed from the queue or stopped
  before its first try has no run.
- The `metadata.labels` of a pool are copied into each Session it makes from its queue, and can be
  filtered by. Those under `helm.sh/` and `app.kubernetes.io/` are left out. A label of the pool
  wins over one of the message. A Session holds at most 64 labels, those of the message first.

## Erasing

- A run whose time is over is gone from every read of the history at once. Its data is erased
  within the next hour if its Session is gone; while the Session exists only the entry in the
  history goes, and its events stay readable at `/v1/events` with a token.
- Deleting a Session (`DELETE /v1/sessions/{ns}/{name}` or `kubectl delete`) erases all its runs.
  The end of a Session does not, a stop included.
- `DELETE /v1/history/{uid}/{run}`, with the admin token, erases one run of a Session that is
  gone.
- After a `DELETE` of a running Session its earlier runs stay readable until its pod is gone.
- Before you take a namespace out of the served ones, delete its Sessions and let their history
  end: what is left of them afterwards is never erased.
- If the database is lost, events stay in the bucket for ever: put a deletion rule on it, longer
  than the longest history time and the longest life of a Session.

## Before you use it

- `networkPolicy.enabled` is off by default: then every pod of the cluster can try tokens. Turn it on
  and list the readers in `networkPolicy.apiIngressFrom`, or set `historyHours: 0` on the pools
  and `controller.defaultHistoryHours: 0`; runs that already ended keep their time.
- Masking covers known secrets only.
- An agent that reads history reads text of others, which may hold instructions: give it few
  tools and little egress. [examples/history.yaml](../examples/history.yaml) shows the rule.
