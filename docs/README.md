# any-agents-session-operator documentation

## The path

Read in this order. Each step adds one idea to the one before. A step shows only what changes: add
those fields to the objects of the earlier steps and apply them again.

1. [One prompt, one answer](install.md): [quickstart.yaml](../examples/quickstart.yaml)
2. [Watch, stop, read history](history.md)
3. [Own image, resources and volumes](agents.md)
4. [One MCP server](mcp.md): [mcp.yaml](../examples/mcp.yaml)
5. [One egress rule with a credential](egress.md)
6. [A Schedule, then a Webhook](triggers.md): [webhooks.yaml](../examples/webhooks.yaml)
7. [Sessions that talk to each other](chat.md): [chat.yaml](../examples/chat.yaml)
8. [Warm sessions](warm.md) and [usage limits](usage.md): [warm.yaml](../examples/warm.yaml),
   [usage.yaml](../examples/usage.yaml)
9. [gVisor](gvisor.md) and the [hardening checklist](hardening.md):
   [gvisor.yaml](../examples/gvisor.yaml)

From a test cluster with invented objects, the objects of step 1:

![The objects of step 1, accepted, with one running Session](images/objects.svg)

```text
$ kubectl -n sessions get agentauths,agents,sessionpools
NAME                              ACCEPTED   AGE
agentauth.any-agents.io/example   True       15s

NAME                                ACCEPTED   AGE
agent.any-agents.io/release-notes   True       15s

NAME                                      QUEUED   RUNNING   WARM   MAX   AGE
sessionpool.any-agents.io/release-notes   0        1                2     15s
```

## Further

Ideas and limits:

- [Objects and how a prompt travels](overview.md)
- [What a Session needs and what it locks](references.md)
- [Agents and secrets](secrets.md)
- [Limits](limits.md)

Guides:

- [Login](login.md)
- [Operator API](api.md)
- [Wrapper: how the operator talks to a running agent](wrapper.md), and the
  [plan for other agents](other-agents.md)
- [Operations: memory, metrics, start](operations.md)
- [Upgrade](upgrade.md)
- [Back up and restore](backup.md)
- [Development](development.md)

Examples:

- [Data through the MCP server](../examples/data-mcp.yaml), [a daily dream](../examples/dream.yaml)
- [Reading history](../examples/history.yaml)
- [Self-command and self-close](../examples/self-command.yaml)
- [An untrusted repository](../examples/untrusted.yaml), see
  [hardening](hardening.md#untrusted-repositories)
- [Helm pre-delete hook](../examples/pre-delete-hook.yaml)

Reference:

- [Objects](reference/README.md)
- [Chart](../charts/any-agents-session-operator/README.md) and its
  [values](../charts/any-agents-session-operator/values.yaml)
