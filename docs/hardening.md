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
- [ ] History needs no login, and everyone in `apiIngressFrom` can read it: list only clients
      that may, or set `historyHours: 0` on every pool (default 72) and
      `controller.defaultHistoryHours: 0`.
- [ ] An ingress in front of the API leaves out `/v1/history`.
- [ ] `namespaces` lists namespaces made for Sessions, with no Secrets of other things in them:
      the operator's parts can read, delete or mount them.
- [ ] `serviceNamespaces` lists as little as possible (default none): each one opens all its
      Services to MCP servers, egress rules and `AgentAuth` login endpoints.
- [ ] `mcpGateway.deniedCIDRs` holds the pod and Service ranges of the cluster (default empty).
      First address your in-cluster MCP servers and token endpoints as
      `<service>.<namespace>.svc`: other names that resolve into these ranges are refused.
- [ ] `mcpServer.enabled` and `chat.enabled` stay `false` unless you use them. With the MCP
      server: one login opens every pool, and `enableExclCommands: false` (default) stays.
- [ ] `webhook.enabled` stays `false` unless you use it, and every `Webhook` has
      `auth.hmac` or `auth.token`: `auth: {none: {}}` also counts as `auth`.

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
- [ ] Each `mcpServerRefs` entry has `allowedTools` (without it every tool is allowed).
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

## Data

- [ ] The S3 bucket and the database are closed to others: they hold transcripts and prompts,
      and transcripts are stored [unmasked](secrets.md#masking-covers-known-secrets-only).
- [ ] The bucket has a deletion rule longer than the longest history time and the longest life
      of a Session, see [history.md](history.md#erasing).
- [ ] `secrets.yaml` stays out of git, and the Helm release Secret, which holds the values, is
      readable by few.
