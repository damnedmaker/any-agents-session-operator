# Install and ask one question

Builds on: nothing
New here: one prompt, one answer, from three objects: `AgentAuth`, `Agent`, `SessionPool`.

The project is alpha: read [the limits](limits.md) first. Later releases: [upgrade](upgrade.md).

## What you need

Kubernetes with Cilium, `git`, `helm`, `helmfile`, `kubectl`, `jq`,
`openssl`, a PostgreSQL (the example uses CloudNativePG) and an S3 bucket (the example uses an
ObjectBucketClaim). The account that installs needs the right on `validatingwebhookconfigurations`; more on that in
[docs/references.md](references.md#installing).

## Install

The commands of this page are not run in CI: they need a cluster with Cilium, a PostgreSQL, a
bucket and your Claude Code token.

The images (`ghcr.io/damnedmaker/any-agents-session-operator`,
`ghcr.io/damnedmaker/any-agents-session-wrapper` and, for [gVisor](gvisor.md),
`ghcr.io/damnedmaker/any-agents-session-gvisor`, `0.25.0`) and the chart
(`oci://ghcr.io/damnedmaker/charts/any-agents-session-operator`, same version) are published by
the release, and `helmfile.yaml` installs that chart. To run your own build, make the images from
`images/`, name them in `helmfile.values.yaml` (`image.repository`, `image.tag`) and set `chart` to
`./charts/any-agents-session-operator`. From `0.25.0` they are signed: see
[Check a release](../README.md#check-a-release).

```sh
git clone https://github.com/damnedmaker/any-agents-session-operator
cd any-agents-session-operator

# Your namespaces and storage classes.
$EDITOR helmfile.values.yaml

kubectl create namespace sessions
# Paste the output of `claude setup-token`, without a newline, then press Ctrl-D twice.
kubectl -n sessions create secret generic claude-login --from-file=token=/dev/stdin

./scripts/make-secrets.sh                                         # writes secrets.yaml
helmfile sync                                                     # or `apply`, with helm-diff
kubectl -n sessions apply -f examples/quickstart.yaml
```

The last command applies the three objects of [examples/quickstart.yaml](../examples/quickstart.yaml):

```yaml
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata:
  name: claude
spec:
  subscription:
    secretKeyRef: {name: claude-login, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata:
  name: quickstart
spec:
  authRef: claude
  harness:
    image: ghcr.io/damnedmaker/any-agents-session-wrapper:0.25.0
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata:
  name: quickstart
spec:
  agentRef: quickstart
  maxSessions: 1
```

The API group is `any-agents.io`; `kubectl get any-agents -n sessions` lists every object of it.

The three kinds, here from a test cluster with invented objects named `example` and `release-notes`, with one Session already running:

![Terminal: kubectl get lists the AgentAuth example and the Agent release-notes, both accepted, and the SessionPool release-notes with one running Session of at most 2](images/objects.svg)

```text
$ kubectl -n sessions get agentauths,agents,sessionpools
NAME                              ACCEPTED   AGE
agentauth.any-agents.io/example   True       15s

NAME                                ACCEPTED   AGE
agent.any-agents.io/release-notes   True       15s

NAME                                      QUEUED   RUNNING   WARM   MAX   AGE
sessionpool.any-agents.io/release-notes   0        1                2     15s
```

## Ask

Ask something, with the token the operator made for the pool `quickstart`:

```sh
kubectl -n any-agents-session-operator port-forward svc/aaso-any-agents-session-operator-api 8080 &
auth() { printf 'Authorization: Bearer %s\n' "$(kubectl -n sessions get secret quickstart-token -o jsonpath='{.data.token}' | base64 --decode)"; }
api=http://127.0.0.1:8080/v1

curl -sS -H @<(auth) -d '{"id":"hello-1","namespace":"sessions","pool":"quickstart","text":"Say hello"}' $api/messages
name=$(curl -sS -H @<(auth) $api/sessions | jq -r '.sessions[0].name')   # empty for a moment
curl -sN -H @<(auth) "$api/events?namespace=sessions&session=$name"       # the answer: turn.completed
```

## Secrets

`secrets.yaml` is gitignored; `secrets.yaml.example` shows its keys. `make-secrets.sh` can
copy a registry pull secret (`--pull-secret-from NAMESPACE/SECRET`). `helmfile sync`, `apply`
and `diff` need the file every time. Once installed you may delete it: Helm keeps the values
in the release Secret in the cluster. [Upgrading](upgrade.md#secrets)
needs it again, or Secrets of your own.

Do not keep the output of `helmfile template`: it holds the Secrets.

Next: [step 2, watch, stop and read history](history.md).

See also [pool tokens](api.md#pool-tokens). The chart values are in
[values.yaml](../charts/any-agents-session-operator/values.yaml).
