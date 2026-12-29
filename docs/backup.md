# Back up and restore

The state is in three places, and a Session resumes only when all three fit together:

| Place | What it holds |
|---|---|
| Custom resources | what you configured, and the Sessions with their status |
| PostgreSQL, schema `aaso` | the queue, messages, runs, trigger log, chat and the list of the history |
| S3 bucket | transcripts, events and the files of subagents |

Not covered by this guide:

- **Volumes.** A restored Session gets new, empty volumes from its `volumeClaimTemplates`, and
  the files in its containers are gone. Claude then remembers files that are not there.
- **Secrets** of the release, the logins and the tokens your objects name, and the ConfigMaps,
  images and values you use. Keep them where you keep them today.
- **Pool tokens.** The operator makes new ones: do not restore a Secret `<pool>-token`, and give
  the new token to whoever sends messages.

CI takes the commands below out of this page, runs them in a kind cluster (`mise run ci:kind`) and
checks that a Session that was idle in its pod goes on with its conversation. Its deviations:

- It has its own values for the variables. `psql` and `pg_dump` run in the pod of the database, and
  the S3 server is a small one inside the cluster.
- The backup is a second bucket on the same S3 server.
- Between backup and restore it deletes the custom resources, replaces the database with an empty
  one and empties the bucket. The cluster, the release and the other Secrets stay.
- A stand-in answers in place of Claude Code.

Other states (a Session that was starting, or in the middle of a turn), warm sessions, Schedules,
Webhooks and chat rooms are not in that test.

## Variables

You need `kubectl`, `jq`, `aws` (the AWS CLI, version 2) and `psql` and `pg_dump` no older than
your server. Run everything as a `bash` script with `set -euo pipefail`, in an empty folder that
only you can read: prompts and messages are in the files.

```sh
OPERATOR_NAMESPACE=any-agents-session-operator
RELEASE=aaso                          # of helm
NAMESPACE=sessions                    # of the Sessions
DATABASE_URL=postgres://user@host/db  # database.url of the release, without the password
export PGPASSFILE=$HOME/.pgpass       # holds the password, so that no command line does
BUCKET=s3://sessions                  # with s3.prefix: s3://sessions/<prefix>
BACKUP=s3://sessions-backup/2026-01-31   # an empty place in another bucket
export AWS_ENDPOINT_URL=https://s3.example.com   # other than AWS; the login as aws wants it
```

With several `namespaces`, run each command that names `$NAMESPACE` once for each, with files of
its own.

## Stop the operator

For a backup and for a restore, so that nothing changes meanwhile. Session pods go on, but what
they do from here on is not in the backup. Messages and webhook events are refused.

`replicas.txt` keeps how many copies ran, until [Start](#start-the-operator) removes it.

```sh
[ -s replicas.txt ] || kubectl -n "$OPERATOR_NAMESPACE" get deployment -l "app.kubernetes.io/instance=$RELEASE" \
  -o custom-columns=:metadata.name,:spec.replicas --no-headers >replicas.txt
kubectl -n "$OPERATOR_NAMESPACE" scale deployment -l "app.kubernetes.io/instance=$RELEASE" --replicas=0
kubectl -n "$OPERATOR_NAMESPACE" wait pod -l "app.kubernetes.io/instance=$RELEASE" --for=delete --timeout=5m
```

## Back up

```sh
kubectl -n "$NAMESPACE" get -o json \
  agentauths,agenthttpegresses,agentmcpservers,agentmcpservertooloverrides,agents,agentschats,sessionpools,schedules,webhooks \
  >objects.json
kubectl -n "$NAMESPACE" get sessions -o json >sessions.json
pg_dump "$DATABASE_URL" --schema=aaso --no-owner --no-privileges >database.sql
aws s3 sync "$BUCKET" "$BACKUP" --copy-props metadata-directive
```

Copy from bucket to bucket, as here: the id of the conversation is in the metadata of
`transcript.jsonl`, which `aws s3 sync` into a folder drops, and without it the Session starts a
new conversation.

The backup bucket holds the raw transcripts: keep it private.

Whoever accepts losing the transcripts may leave the bucket out. In our installation we accept the
loss of stored transcripts and make no copy of them. Then these are lost:

- the conversations: a restored Session starts a new, empty one;
- the events, so what the history shows of each run beyond its entry in the list.

The messages of the last run of a Session count as not received then, and the operator sends them
again into the new conversation: an agent may repeat work it has done.

## Start the operator

```sh
while read -r name count; do
  kubectl -n "$OPERATOR_NAMESPACE" scale deployment "$name" --replicas="$count"
done <replicas.txt
kubectl -n "$OPERATOR_NAMESPACE" rollout status deployment -l "app.kubernetes.io/instance=$RELEASE" --timeout=5m
rm replicas.txt
```

## Restore

1. Make the namespaces, the Secrets and the ConfigMaps, and [install](install.md) the same version
   of the release, with an empty database and an empty bucket. None of the custom resources may be
   there yet.
2. [Stop the operator](#stop-the-operator).
3. Run the commands below.
4. [Start the operator](#start-the-operator).

The commands put back the database and the bucket, then the objects. The API has to run while the
Sessions are made, as it checks each new one; the controller must not, or it would start them
from their first prompt. A Session gets a new UID from Kubernetes, and the database and the bucket
name it by the old one: the last part changes that.

**The first commands destroy the schema `aaso` that is in the database**, and load the backup in
its place, in one transaction. So the first of them looks for the line `pg_dump` writes at the end
of a complete dump, and a cut-off `database.sql` stops the script before anything is dropped.

```sh
grep -q 'PostgreSQL database dump complete' database.sql
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q --single-transaction \
  -c 'DROP SCHEMA IF EXISTS aaso CASCADE' -f - <database.sql
aws s3 sync "$BACKUP" "$BUCKET" --copy-props metadata-directive

clean='.items |= map(select(.metadata.deletionTimestamp == null)
  | .metadata |= with_entries(select(.key | IN("name", "namespace", "labels", "annotations"))))'
jq "$clean" objects.json | kubectl create -f -

kubectl -n "$OPERATOR_NAMESPACE" scale deployment --replicas=1 \
  -l "app.kubernetes.io/instance=$RELEASE,app.kubernetes.io/component=api"
kubectl -n "$OPERATOR_NAMESPACE" rollout status deployment --timeout=5m \
  -l "app.kubernetes.io/instance=$RELEASE,app.kubernetes.io/component=api"
sleep 10 # until its Service leads to the new pod

jq "$clean" sessions.json >new-sessions.json
kubectl create -f new-sessions.json
kubectl replace --subresource=status -f new-sessions.json

jq -r '.items[] | select(.metadata.deletionTimestamp == null) | .metadata | [.namespace, .name, .uid] | @tsv' sessions.json |
  while read -r namespace name old; do
    new=$(kubectl -n "$namespace" get session "$name" -o jsonpath='{.metadata.uid}')
    echo "UPDATE aaso.sessions SET uid = '$new' WHERE uid = '$old';"
    for table in runs history triggers chat_messages; do
      echo "UPDATE aaso.$table SET session_uid = '$new' WHERE session_uid = '$old';"
    done
    aws s3 mv --recursive --copy-props metadata-directive \
      "$BUCKET/$namespace/$name/$old" "$BUCKET/$namespace/$name/$new" >&2
  done >uids.sql
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q --single-transaction <uids.sql
```

With no Session in the backup, leave out everything from `jq "$clean" sessions.json` on:
`kubectl create` fails on an empty list.

If it fails halfway, the database and bucket commands can run again, but `kubectl create` fails on
each object that is already there. So first delete the custom resources that were made, the Sessions
and then the pools before the rest, with the controller still stopped and the `api` part running:
its webhook checks deletes with `failurePolicy: Fail`, so they are refused while it is down.

After the start, a Session that was running shows `interrupted` for about half a minute, then its
next run resumes the saved conversation. This counts as one restart towards `maxCrashRestarts` of
its `Agent`; with 0 there the Session ends instead.

What else changes:

- A `Webhook` without `spec.path` is served under its UID, so it gets a new URL.
- The tokens that the operator stored for an `AgentMcpServer` with an OAuth login are not used
  again. A login with `RefreshToken` whose server replaces the token at each use needs a fresh one
  in its Secret.
- A `Schedule` goes on with its next time from now. Those it missed are not made up for.
