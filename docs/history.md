# Watching, stopping and history

Builds on: [step 1](install.md).
New here: watching a Session, stopping it and reading what it did.

## Watch, stop and read

A `Session` is the object the operator makes from your prompt. With the `auth` function, `$api` and `$name` of [step 1](install.md#ask):

```sh
kubectl -n sessions get session            # phase, run, pool, age of the living ones
curl -sS -H @<(auth) -X POST $api/sessions/sessions/$name/stop
curl -sS "$api/history?namespace=sessions&pool=quickstart"   # once it has ended; no login
```

An entry has `uid` and `run`; `curl -sS $api/history/UID/RUN` gives the events of that run.

Next: [step 3, your own image and volumes](agents.md).

## History

A finished run stays readable at `/v1/history` of the API for the `historyHours` of its pool,
also when its Session is gone. The addresses, filters and fields are in
[api.md](api.md#history). The [MCP server for data](mcp.md#mcp-server-for-data) reads it too.
[examples/history.yaml](../examples/history.yaml) has an agent that reads it.

**Reading needs no login.** Whoever reaches the API port reads the prompts, answers and tool
outputs of all pools.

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

- `networkPolicy.enabled` is off by default: then every pod of the cluster can read. Turn it on
  and list the readers in `networkPolicy.apiIngressFrom`, or set `historyHours: 0` on the pools
  and `controller.defaultHistoryHours: 0`; runs that already ended keep their time. An ingress in
  front of the API must leave out `/v1/history`.
- Masking covers known secrets only.
- An agent that reads history reads text of others, which may hold instructions: give it few
  tools and little egress. [examples/history.yaml](../examples/history.yaml) shows the rule.
