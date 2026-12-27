# Agents and secrets

What the operator does to keep credentials away from an agent, and where that ends. The project
is alpha. What you can set is in [hardening.md](hardening.md).

## Where a credential is

A session pod has the agent container, with the wrapper, Claude Code and all their commands, and
beside it the proxy sidecar. The sidecar sends the requests of the agent on and puts the real
token into those that a rule allows.

| Credential | Named in | The agent holds | The real value is in |
|---|---|---|---|
| Claude login | [`AgentAuth`](login.md) | a placeholder | the proxy sidecar, for `POST` to the messages paths of the login host |
| Token of an egress rule | `inject` of an `AgentHttpEgress` | nothing | the proxy sidecar, for the host, methods and paths of the rule |
| Login and extra headers of an MCP server | [`AgentMcpServer`](mcp.md#servers-of-a-session) | a placeholder | the MCP gateway, not the session pod |
| Key of the run, for the MCP gateway and chat | made by the operator | a placeholder | the proxy sidecar |
| Private key of the CA of the run | made by the operator | the certificate only | the proxy sidecar |

- The sidecar and the agent are separate containers with separate users and no shared process
  namespace. The operator mounts the token files into the sidecar only.
- The session pod gets no service account token, and an `Agent` cannot add a projected one.
- Each run has its own `CiliumNetworkPolicy`: the pod reaches DNS for the listed names, the
  listed hosts, and the MCP gateway or chat where the Session uses them. An
  `AgentHttpEgress` rule injects over `http` only towards a Service of the cluster. The
  `endpoint` of an `AgentAuth` may send its credential over plain `http` to any host.

## Secrets you can give to the agent

The separation holds for the credentials of the table. Whoever may write an `Agent` can also put
a Secret of the Session's namespace into the agent container, and the agent then has its value:

| Field of the `Agent` | What the agent gets |
|---|---|
| `envs[].valueFrom.secretKeyRef` | the value, in its environment |
| `volumes` with a `secret`, `projected` or `csi` source, and `volumeMounts` | the files |
| `initContainers`, `sidecarContainers` | whatever they mount or read. They are copied unchecked, can read the pod's tokens too, and can pass them on over the network or a shared volume |

- This holds for every Secret of the namespace, the one of an `AgentAuth` and the pool tokens
  included. The operator does not compare these fields with the Secrets of its rules.
- `harness.image`, `proxy.image`, `gVisor.image`, `proxy.envs` and `proxy.volumeMounts` are code
  and settings you trust. Those of the proxy act on the container that holds the tokens.
- The fields of a `Session` or a `SessionPool` for volumes take claim templates and their
  mounts only. A claim template can
  [copy any claim or snapshot of the namespace, or bind a free volume of the cluster](../README.md#volumes-of-a-session),
  with whatever was written into it.

So give write access to `Agent`s only to people who may read the Secrets of that namespace. The
same holds for `AgentAuth`, `AgentHttpEgress` and `AgentMcpServer`: their writer chooses both a
Secret and the host that gets it.

## Who can give an agent orders

A prompt makes the agent act with its credentials, Secrets, volumes and tools. So treat each of
these as having everything that the `Agent` they reach can read or use:

- whoever may write a `Session`: they choose the `Agent` and the prompt; or a `SessionPool`: they
  choose the `Agent`, volumes and rooms its Sessions get;
- whoever holds the token of a pool, for that pool, or the admin token or a login of the
  [MCP server for data](mcp.md#risks), for all pools;
- whoever may write a `Schedule` or a `Webhook`, and whoever can send that `Webhook` an event or
  write the text of one that [reaches the prompt](triggers.md#login-filter-and-prompts);
- an agent with the tool `session_start` or `message_send` of the MCP server for data;
- the sessions of a [chat](chat.md) room, for each other. With `enableExclCommands` of the
  `AgentsChat` they have a shell in the pods of the other members.

## Limits

- **The agent can use what it cannot read.** Through an allowed host it can spend the Claude
  login, call the API of an egress rule with its token and call the allowed MCP tools. What the
  token may do there, the agent may do, within the methods and paths of the rule.
- **A host that answers with the request headers** hands the agent the injected token. The
  sidecar does not filter answers.
- **Direct connections.** The network policy admits the listed hosts for the whole pod. An agent
  can connect to one without the proxy: it gets no injected token, but no `methods` or `paths`
  apply, and it can bring a credential of its own, for example to send data out. Cilium admits
  the addresses a name resolved to, so other sites on the same address are within reach too.
- **The agent container is the boundary** around what the agent runs, unless you turn on
  [gVisor](gvisor.md). gVisor is off by default and needs seccomp and AppArmor `Unconfined` on
  that container.
- **Cilium is required.** Without it there is no network boundary.

## Masking covers known secrets only

The wrapper replaces with `***`, in the events, and so in the history, and in the output of hooks
and error messages:

- values of at least 8 characters of its environment variables whose name holds `TOKEN`,
  `SECRET`, `PASSWORD`, `PASSWD`, `CREDENTIAL` or `AUTHORIZATION`, or has a part ending in
  `KEY`, `KEYS`, `AUTH` or `AUTHS` (names ending in `_SOCK` are left out);
- text shaped like an Anthropic, GitHub or GitLab token, a `Bearer` value or a password in a URL.

Everything else passes: a Secret read from a file, a variable with another name, and a value that
was encoded or split. The wrapper does not know the tokens of the sidecar: one that a host sends
back is masked only if it matches one of the shapes above.

Not masked at all:

- the saved transcript (S3 and `GET /v1/sessions/{ns}/{name}/transcript`);
- the volumes of the Session;
- [chat](chat.md) messages a session sends;
- the headers and body of a Webhook event in the [trigger log](api.md), apart from the header
  with the login. In the `prompt` of the history only token shapes are masked.

**Reading the history needs no login**, and the network policies of the chart are off by default.
See [history.md](history.md).

## Who else reads Secrets

The MCP gateway can read every Secret of the served namespaces, and with `webhook.enabled` the
webhook can too. The controller cannot read them by right, but it can delete any of them, which
returns the object, and mount any of them into a Job. The API has no right on the Secrets of the
served namespaces. The roles are in
[rbac.yaml](../charts/any-agents-session-operator/templates/rbac.yaml).
