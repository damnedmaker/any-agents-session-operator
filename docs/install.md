# Install

The project is alpha: read [the limits](limits.md) first. Later releases: [upgrade](upgrade.md).

Needs: Kubernetes with Cilium, `git`, `helm`, `helmfile`, `kubectl`, `jq`,
`openssl`, a PostgreSQL (the example uses CloudNativePG) and an S3 bucket (the example uses an
ObjectBucketClaim). The account that installs needs the right on `validatingwebhookconfigurations`; more on that in
[docs/references.md](references.md#installing).

The images (`ghcr.io/szymonrychu/any-agents-session-operator`,
`ghcr.io/szymonrychu/any-agents-session-wrapper` and, for [gVisor](../README.md#gvisor),
`ghcr.io/szymonrychu/any-agents-session-gvisor`, `0.18.0`) and the chart
(`oci://ghcr.io/szymonrychu/charts/any-agents-session-operator`, same version) are published by
the release. To run your own build, make the images from `images/`.

```sh
git clone https://github.com/szymonrychu/any-agents-session-operator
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

The API group is `any-agents.io`; `kubectl get any-agents -n sessions` lists every object of it.

Then ask something, with the token the operator made for the pool `quickstart`:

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

Then see [pool tokens](../README.md#pool-tokens) and the other pages linked in the
[README](../README.md). The chart values are in
[values.yaml](../charts/any-agents-session-operator/values.yaml).
