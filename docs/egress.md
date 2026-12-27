# Egress rules

Builds on: [step 4](mcp.md).
New here: one egress rule that adds a credential.

## The step

The agent may read one repository on GitHub, and never sees the token. Put a read-only token into
the Secret, without a newline (press Ctrl-D twice):

```sh
kubectl -n sessions create secret generic github-read --from-file=token=/dev/stdin
```

Replace `OWNER/REPO`, apply the rule, and name it in the `Agent`:

```yaml
apiVersion: any-agents.io/v1alpha1
kind: AgentHttpEgress
metadata: {name: github-read}
spec:
  rules:
    - host: api.github.com
      methods: [GET]
      paths: ["/repos/OWNER/REPO", "/repos/OWNER/REPO/*"]
      inject:
        name: Authorization
        prefix: "Bearer "
        secretKeyRef: {name: github-read, key: token}
---
kind: Agent
metadata: {name: quickstart}
spec:
  egressRefs: [github-read]
```

- A proxy sidecar beside the agent container adds the header to the requests the rule allows.
- A path is exact, or ends in `/*` to cover everything under it.
- `methods` and `paths` do not bind a direct connection to the host, which carries no token: see
  [limits](limits.md#network-rules).

All fields: [AgentHttpEgress](reference/agenthttpegress.md). Where each credential is:
[secrets.md](secrets.md).

From a test cluster with invented objects, the rule and an `Agent` that names it, both accepted:

![The egress rule and the Agent that names it, both accepted](images/egress.svg)

```text
$ kubectl -n sessions get agenthttpegresses,agents
NAME                                        ACCEPTED   AGE
agenthttpegress.any-agents.io/github-read   True       0s

NAME                                ACCEPTED   AGE
agent.any-agents.io/reader          True       0s
agent.any-agents.io/release-notes   True       19s
```

Next: [step 6, a Schedule and a Webhook](triggers.md).
