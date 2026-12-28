# Limits

The project is alpha: the API is `any-agents.io/v1alpha1` and may change without a migration path.

## Requirements

It needs Cilium: the network boundary of a session is a `CiliumNetworkPolicy`.

## Who reaches what

- The network policies of the operator chart are off by default (`networkPolicy.enabled`).
- Reading [History](history.md) needs no login: whoever reaches the API port reads the
  prompts, answers and tool outputs of the finished runs of all pools. With the chart's policies
  off, that is every pod of the cluster. Turn them on and list the readers in
  `networkPolicy.apiIngressFrom`, or set `historyHours: 0` on the pools and
  `controller.defaultHistoryHours: 0`. An ingress in front of the API must leave out `/v1/history`.
- With those policies off, every pod of the cluster reaches the ports of the MCP
  gateway, its metrics included; a call still needs a session's key.

## Network rules

The `methods` and `paths` of an egress rule bind only traffic that goes through the proxy,
which also adds the token. An agent can connect directly to any listed host, without a token,
and there no method or path rule applies. List a host only if that is acceptable.

## Isolation

- gVisor is off by default. Without [`gVisor.enabled`](gvisor.md) the agent container is
  the only boundary around what the agent runs: there is no gVisor or virtual machine underneath.
- With it, the agent container runs with seccomp `Unconfined` and AppArmor `Unconfined`, so
  someone who breaks out of gVisor finds more of the kernel open than without gVisor
  ([what it needs](gvisor.md#what-it-needs)).

## Sessions, tokens and the MCP gateway

- What a living Session uses cannot be deleted, but Kubernetes has no lock over two objects: a
  creation and a deletion within the same milliseconds can [both pass](references.md#what-is-locked).
- One login of the [MCP server for data](mcp.md#mcp-server-for-data) reads and deletes the data of
  all pools: there are no logins per pool there.
- Tokens an egress rule or an `AgentAuth` injects are not renewed. A token that expires stays
  expired until someone updates its Secret. Only the logins of an `AgentMcpServer` with `oidc`
  are renewed.
- While the MCP gateway is down, sessions have no MCP tools.
- The MCP gateway can read every Secret of the operator's namespaces, because Kubernetes rights
  cannot be limited to names that are not known in advance. With `webhook.enabled` the webhook
  process can too. The controller has no right to read Secrets, but it can delete any of them,
  which returns the object, and mount any of them into a Job.
- A `Webhook` with `auth: {none: {}}` starts Sessions for anyone who knows its address.
- An MCP server without a login stays open to other pods of the cluster; that is for the
  server's own network policy.
- An egress rule for the host of an MCP server lets the agent go around the gateway, its tool
  lists included. It is not checked.
- Prompts and resources of MCP servers pass unfiltered, unless the Agent has
  [argument rules](mcp.md#argument-rules) for the server.
- The gateway connects to no loopback, link-local, unspecified or multicast address. Set
  `mcpGateway.deniedCIDRs` to the pod and Service ranges of the cluster: without it a DNS name
  that points inside the cluster goes around `serviceNamespaces`.
- Through the MCP gateway a request is at most 4 MiB, an answer or an event of a server 8 MiB,
  and each holds at most 300000 values. An answer, or an event that has begun, has 60 seconds to
  end.
- A session has at most 128 requests in flight at the gateway, open streams included, and 32 MiB
  of request bodies.
- A server that sends a large answer very slowly can make small answers of other sessions wait
  about twice the 60 seconds; nothing is lost.
- A large request holds its share of the gateway until the tool answers. While a few sessions
  fill it with calls to slow tools, others get 503 before their call is sent.
- A busy gateway refuses a request with 503 before it sends it on; once sent, it waits. An answer
  that is left out for its size or time is an error that says the tool may already have run.
- With the grant `ClientCredentials` each gateway copy holds its own token, so a login server
  that cancels older tokens needs `mcpGateway.replicas: 1`.
- If the gateway stops in the short moment between getting a new refresh token and storing it, a
  new one has to be put into the Secret by hand.
- Who may write an `Agent` may set pod labels, and other NetworkPolicies of the cluster may trust
  those labels.
- `serviceNamespaces` opens whole namespaces: MCP servers and egress rules may point at any
  Service in a listed namespace, or in one of `namespaces`.

## Argument rules

[Argument rules](mcp.md#argument-rules) that limit an agent to some repositories do not cover:

- Search tools in `optionalFor`: they return whatever the login of the server can see, private
  repositories included. Results are not filtered.
- Public repositories, which the agent may read in other ways, and any other token it holds.
- Text that acts elsewhere, such as closing keywords for an issue of another repository in the
  description of a pull request.
- What the workflows of a listed repository do with secrets of their own.
- Arguments with an unrelated name (`target`, or `project` beside a rule for `project_id`), nested
  ones, and what a call carries beside its arguments, such as answers to questions of the server.
- Whoever may change the Agent, for example by a merge to the repository it is deployed from, can
  change the rules.
