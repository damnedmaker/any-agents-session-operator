# any-agents-session-operator

Claude Code sessions the Kubernetes way: one session is one object and one pod.

This project is not made, endorsed or supported by Anthropic.

**Status: alpha.** The API is `any-agents.io/v1alpha1` and may change without a migration path.

## Why

Running [Claude Code](https://claude.com/claude-code) for events and for other people means
giving each run a place to work, a way to reach it, and tokens it can use. This Kubernetes
operator gives each session its own pod: you send a prompt to an HTTP API and follow the events.
A sidecar outside the agent holds the tokens of your egress rules and login: the agent sees
placeholders at most, and the sidecar adds the real values to the requests you allowed.

```mermaid
flowchart LR
  S["Message, Webhook or Schedule"] --> Q["Queue in PostgreSQL"]
  Q --> O["Operator: a Session and its Job"]
  subgraph Pod["Session pod"]
    A["Wrapper and Claude Code"] --> P["Proxy sidecar with the tokens"]
  end
  O --> Pod
  P --> H["Allowed hosts"]
  A --> E["Events and history"]
```

## What you get

- [One Session, one pod](docs/overview.md), with its own network policy
- [Credentials kept outside the agent](docs/secrets.md)
- [Sessions started by webhooks and schedules](docs/triggers.md)
- [History](docs/history.md) that stays when the Session is gone
- [MCP servers through a gateway](docs/mcp.md) with tool lists per Agent
- [Sessions that message each other](docs/chat.md)

## Quick start

You need Kubernetes with Cilium, `git`, `helm`, `helmfile`, `kubectl`, `jq`, `openssl`, a
PostgreSQL (the example uses CloudNativePG), an S3 bucket (the example uses an ObjectBucketClaim)
and the right to manage `validatingwebhookconfigurations`.

This block is not run in CI: it needs a cluster with Cilium, a PostgreSQL, a bucket and your
Claude Code token.

```sh
git clone https://github.com/damnedmaker/any-agents-session-operator
cd any-agents-session-operator
$EDITOR helmfile.values.yaml                      # your namespaces and storage classes
kubectl create namespace sessions
# Paste the output of `claude setup-token`, without a newline, then press Ctrl-D twice.
kubectl -n sessions create secret generic claude-login --from-file=token=/dev/stdin
./scripts/make-secrets.sh                         # writes secrets.yaml
helmfile sync
kubectl -n sessions apply -f examples/quickstart.yaml

kubectl -n any-agents-session-operator port-forward svc/aaso-any-agents-session-operator-api 8080 &
auth() { printf 'Authorization: Bearer %s\n' "$(kubectl -n sessions get secret quickstart-token -o jsonpath='{.data.token}' | base64 --decode)"; }
api=http://127.0.0.1:8080/v1

curl -sS -H @<(auth) -d '{"id":"hello-1","namespace":"sessions","pool":"quickstart","text":"Say hello"}' $api/messages
name=$(curl -sS -H @<(auth) $api/sessions | jq -r '.sessions[0].name')   # empty for a moment
curl -sN -H @<(auth) "$api/events?namespace=sessions&session=$name"       # the answer: turn.completed
```

[Step 1](docs/install.md) explains it. Next: [step 2, watch, stop and read history](docs/history.md).

A Session while it runs, here from a test cluster with invented objects (pool `release-notes`):

![Terminal: kubectl get sessions lists one Session of the pool release-notes, phase Running, run 1](docs/images/sessions.svg)

```text
$ kubectl -n sessions get sessions
NAME                       PHASE     RUN   POOL            AGE
release-notes-f4sqa7epsi   Running   1     release-notes   10s
```

### Check a release

From v0.25.0 the images and the Helm chart are signed by this repository's release workflow. With cosign 3, set the version you use; each command fails unless the signature matches:

```sh
version=0.28.0
signer="--certificate-identity=https://github.com/damnedmaker/any-agents-session-operator/.github/workflows/release.yml@refs/tags/v$version"
issuer="--certificate-oidc-issuer=https://token.actions.githubusercontent.com"

for name in any-agents-session-operator any-agents-session-wrapper any-agents-session-gvisor charts/any-agents-session-operator; do
  cosign verify "$signer" "$issuer" "ghcr.io/damnedmaker/$name:$version"
done
```

Each image carries its software list as a BuildKit SBOM attestation: `docker buildx imagetools inspect IMAGE --format '{{ json .SBOM }}'`.

## When not to use it

- Your cluster has no Cilium.
- You need an API that will not change under you.
- An agent must not reach a listed host outside the `methods` and `paths` of its rule.

The full list is in [limits](docs/limits.md).

## Documentation

- [The path](docs/README.md): nine steps, from one prompt to gVisor and hardening
- [Objects and how a prompt travels](docs/overview.md), [limits](docs/limits.md)
- Reference: [objects](docs/reference/README.md), [API](docs/api.md),
  [chart](charts/any-agents-session-operator/README.md)
- [Examples](examples)

## Other any projects

- [any-rag](https://github.com/damnedmaker/any-rag): shared document search for agents
- [any-sdd](https://github.com/damnedmaker/any-sdd): specs, questions and approvals for agent work
- [any-skills](https://github.com/damnedmaker/any-skills): serves skills to agents over MCP
- [any-agents-matrix-connector](https://github.com/damnedmaker/any-agents-matrix-connector): talk to these sessions from a Matrix room
- [any-secrets](https://github.com/damnedmaker/any-secrets): agents put passwords into encrypted files without seeing them

## Development

    mise run install
    mise run test

[Development](docs/development.md) has the cluster, nightly and demand tests.

## License

Apache-2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE).
