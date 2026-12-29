# Hardening checklist

Builds on: [gVisor](gvisor.md).
New here: what to check before others use the installation.

For whoever installs and runs the operator. It does not make the project more than alpha, and it
does not remove the [limits](limits.md). Why most items matter: [secrets.md](secrets.md).

## Cluster and chart

- [ ] Cilium is installed and enforces `CiliumNetworkPolicy`.
- [ ] `networkPolicy.enabled: true` (default `false`). List who may call in
      `networkPolicy.apiIngressFrom`, `mcpIngressFrom`, `webhookIngressFrom` and `metricsFrom`;
      an empty list admits nobody through it, so keep your ingress controller and your senders
      in the lists they need.
- [ ] `adminToken` and `mcpGatewayKey` (both required, no default) are long random values. The
      second, at least 32 characters, also gives the password of each session pod's wrapper API.
- [ ] `namespaces` lists namespaces made for Sessions, with no Secrets of other things in them:
      the operator's parts can read, delete or mount them.
- [ ] `serviceNamespaces` lists as little as possible (default none): each one opens all its
      Services to MCP servers, egress rules and `AgentAuth` login endpoints.
- [ ] `mcpGateway.deniedCIDRs` holds the pod and Service ranges of the cluster (default empty).
      First address your in-cluster MCP servers and token endpoints as
      `<service>.<namespace>.svc`: other names that resolve into these ranges are refused.
- [ ] `mcpServer.enabled` and `chat.enabled` stay `false` unless you use them. With the MCP
      server: one login opens every pool, and `enableExclCommands: false` (default) stays.

## History and logins

- [ ] `networkPolicy.apiIngressFrom` (works only with `networkPolicy.enabled: true`) lists only
      clients that may read past runs. Through the API, reading always needs the admin token or the
      pool's token (from its Secret `<pool>-token`). The MCP server has its own logins, see below.
- [ ] `spec.historyHours` of each `SessionPool` (default `72`) is as short as you can live with,
      `0` keeps none. `controller.defaultHistoryHours` (default `""`, which means 72) is the same
      for Sessions without a pool. [Runs that already ended keep their time](history.md#how-long).
- [ ] `spec.historyHours` of each `Webhook`, `Schedule` and `AgentsChat` (default `72`) too: the
      trigger log holds whole Webhook events, unmasked, and a room holds its messages.
- [ ] `mcpServer.auth.token` or `mcpServer.auth.oidc` logins are few: each one reads and deletes
      the history of every pool.
- [ ] An agent that only reads history through the MCP server has `history_list`, `history_get`
      and `event_get` alone in `mcpServerRefs[].allowedTools`. They change nothing, but show
      every pool.

## Webhooks

- [ ] `webhook.enabled` stays `false` (default) unless you use it.
- [ ] Each `Webhook` sets `spec.auth.hmac` or `spec.auth.token`. Without `spec.auth` it takes no
      event; `auth: {none: {}}` takes events from anyone who knows the address, and with
      `spec.key` or `spec.reuse: true` they can reach a living Session.
- [ ] `spec.filter` lets through only the events you mean to act on, and `spec.id` is set where a
      repeated delivery must not start work twice.

## Run limits

- [ ] `spec.maxSessions` of each `SessionPool` (required) is as low as the work allows.
- [ ] `spec.runMax` (default `0s`, no limit) of each `Agent` bounds
      [the time of a run](agents.md#run-time-limit) and `spec.tokenMax` (default `0`)
      [its tokens](agents.md#token-limit); the next message continues with a new count. The token
      count comes from the session pod. `spec.turnMax` (default `0s`) interrupts a single turn.
- [ ] `spec.maxUsageThreshold` of the pools has `enabled: true` (default `false`) and at least one
      of `5h`, `weekly` (subscription) or `cost` (API key), with `spec.monitorUsage: true` (default
      `false`) on the `AgentAuth`. It holds back [new Sessions](usage.md) only, and none while the
      figure is unknown. The figures come from the session pods.

## Rights

- [ ] Write access to `Agent`, `AgentAuth`, `AgentHttpEgress` and `AgentMcpServer` is given only
      to those who may read the Secrets of the namespace.
- [ ] Write access to `SessionPool`, `Session`, `Schedule` and `Webhook` is given only to those
      who may use every `Agent` of the namespace and what it holds
      ([who can give orders](secrets.md#who-can-give-an-agent-orders)).
- [ ] Write access to `SessionPool` and `Session` is given only to those who may also read every
      claim and snapshot of the namespace and use any free volume of the cluster.
- [ ] `get` or `list` on Secrets, `pods/exec`, `pods/attach`, `pods/portforward`, ephemeral
      containers, `update` or `patch` on pods, and creating pods or workloads in a session
      namespace are as restricted: each of them reaches the tokens or their use.
- [ ] The admin token and logins of the MCP server for data are handed out to few; clients get
      the token of their pool.
- [ ] `session_start` and `message_send` are in no Agent's `allowedTools` unless it needs them.
      Without `allowedTools` an Agent gets every tool.
- [ ] `enableSlashCommands`, `enableAtCommands` and `enableExclCommands` of every `AgentsChat`
      stay `false` (default).

## Egress and MCP

- [ ] An `AgentAuth` `endpoint` outside the cluster uses `https`.
- [ ] Each `AgentHttpEgress` lists only hosts that may get any request from the agent:
      `methods` and `paths` do not bind a direct connection.
- [ ] A rule with `inject` names `methods` and `paths`, and its token has no more rights than the
      work needs.
- [ ] No listed host answers with the request headers.
- [ ] No egress rule names the host of an MCP server: that goes around its tool lists.
- [ ] Each `mcpServerRefs` entry has `allowedTools` (without it every tool is allowed), and
      [`argumentRules`](mcp.md#argument-rules) where a tool could act on more than the work needs.
- [ ] MCP servers have a login. In-cluster ones have a network policy that admits the MCP
      gateway and no session pods.
- [ ] No other network policy of the cluster opens more for the session pods (label
      `any-agents.io/role: agent`, plus what `spec.labels` of an `Agent` adds).

## Agents

- [ ] No Secret goes into the agent container through `envs`, `volumes`, or your own init
      containers and sidecars, unless the agent is meant to have it.
- [ ] Your own `initContainers` and `sidecarContainers` are as trusted as the sidecar: they are
      copied unchecked.
- [ ] `harness.image`, `proxy.image` and `gVisor.image` come from a source you trust, pinned by
      digest.
- [ ] `proxy.envs` and `proxy.volumeMounts` are reviewed like code: they act on the container
      that holds the tokens.
- [ ] Consider [`gVisor.enabled`](gvisor.md) (default `false`), knowing that it sets seccomp and
      AppArmor to `Unconfined` on the agent container.
- [ ] Without gVisor, try Pod Security `restricted` on the session namespace, with `warn` first:
      it also checks your own containers. This pair is not tested by the project.

## Untrusted repositories

Text in a repository can steer the agent, and its builds and tests run its code.
[examples/untrusted.yaml](../examples/untrusted.yaml) is an Agent for that: gVisor, which it
requires ([what the node needs](gvisor.md#what-it-needs)), a fetch rule for one repository and no
token, no `mcpServerRefs`, and Claude Code's `WebFetch` and `WebSearch` tools denied. The one MCP
server left is the built-in `session`, for [self-compaction](agents.md#self-compaction): here it
has only `self_command`, which runs `/compact <text>` in the own session and can send that session
a next message. It writes nothing elsewhere.
Use a Session namespace of its own, without the Secrets of other Agents, and a login of its own,
with web tools switched off at the provider where the provider allows it.

A cluster test applies the example, with a git server of its own in place of GitHub, and checks
that the session clones, cannot push and cannot reach an unlisted server.

It does not stop misuse of what is still allowed ([limits](limits.md#network-rules)):

- Data can leave [through the model API](#what-no-setting-closes).
- The agent can connect to a listed host without the proxy, where no path rule applies, and push
  or send data there with a token that the repository's text hands it. The same holds for the
  login host. Other sites on the same addresses are within reach too
  ([direct connections](secrets.md#limits)).
- It can spend the Claude login, and whoever reads its answers, history or volumes reads what the
  repository made it write.

## Data

- [ ] The S3 bucket and the database are closed to others: they hold transcripts and prompts,
      and transcripts are stored [unmasked](secrets.md#masking-covers-known-secrets-only).
- [ ] The bucket has a deletion rule longer than the longest history time and the longest life
      of a Session, see [history.md](history.md#erasing).
- [ ] `secrets.yaml` stays out of git, and the Helm release Secret, which holds the values, is
      readable by few.

## What no setting closes

- **Data can leave through the model API.** Any process in a session pod can `POST` to
  `/v1/messages` through the proxy, which adds the real login and does not check the body. It can
  so ask for web search, web fetch or MCP connector calls that run at the provider, past the
  network policy of the pod. Denying Claude Code's `WebFetch` and `WebSearch` tools stops those
  tools only.
- **Stored transcripts are raw.** The transcript in the bucket, also read through
  `GET /v1/sessions/{ns}/{name}/transcript`, is not masked. History events are
  [masked for known secrets only](secrets.md#masking-covers-known-secrets-only).
- **The history is not an audit log,** also through the read-only tools. The session pod reports
  it, so an agent can falsify it; it expires, and deleting a Session erases it. The API and the
  MCP server do not log successful reads; only a session's calls through the MCP gateway leave the
  line below.
- The MCP gateway writes a `tool call` log line (namespace, Session, run, Agent, server, tool,
  result, no arguments) for MCP calls it passes on or refuses by a tool list or argument rule.
  Keep it in your log system. It does not cover Claude Code's own tools, such as `Bash`.
