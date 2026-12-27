# Objects and how a prompt travels

| Kind | What it says |
|---|---|
| `Agent` | what a session pod looks like: image, resources, environment, containers, hooks, Claude settings; its login, MCP servers and egress |
| `AgentMcpServer` | an MCP server, its login and extra headers |
| `AgentMcpServerToolOverride` | another name or description for one tool of a server |
| `AgentHttpEgress` | hosts, methods and paths a session may reach, and which token goes where |
| `AgentAuth` | how Claude logs in: a subscription, an API key or your own endpoint |
| `SessionPool` | an Agent, volumes and a limit of running sessions; the operator makes its access token |
| `Session` | one conversation; the operator makes it from a prompt and runs it until it ends |
| `Webhook` | an address for events of GitHub, GitLab, Grafana or another sender, which start Sessions or go to a living one |
| `Schedule` | a prompt that starts a Session at fixed times |
| `AgentsChat` | a room whose sessions send each other messages |

Every field of these kinds, with type, default and allowed values, is in the
[object reference](reference/README.md).

## How a prompt travels

1. A client posts `{id, namespace, pool, text}` to `/v1/messages` of the API, or a `Webhook` or a
   `Schedule` makes the prompt. It is queued in PostgreSQL; the same `id` is taken once.
2. When the pool has a free slot, the operator creates a `Session` and for it a
   Job: the pod holds the wrapper with Claude Code, the proxy sidecar and its own network policy.
3. The wrapper types the prompt into Claude Code. The client follows the events through the API.
4. The transcript is saved to S3 while the session runs. A run that is cut, for example by a lost
   node, is continued by the operator.
5. A Session that is idle for `idleTimeout` (default 1h) or stopped, or that
   [closed itself](agents.md#self-command-and-self-close), has ended. It takes no more messages, and its object and volumes are deleted. Its history stays.

**Do not keep a `Session` in GitOps.** Its object vanishes at the end, and a tool that keeps the
cluster equal to git makes it again and runs the work again, for ever. Use a `Schedule`, a
`Webhook` or `POST /v1/messages`; see
[triggers.md](triggers.md#what-you-have-to-know), which also has the rest you have to know
about the end of a Session, webhooks and schedules.

A `Session` is not made while something it needs is missing, and what a living Session uses cannot
be deleted: see [references.md](references.md).
