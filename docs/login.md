# Login

Every `Agent` names an `AgentAuth` of its namespace in `authRef`, with exactly one of
`subscription`, `apiKey` and `endpoint` ([all fields](reference/agentauth.md)):

```yaml
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: claude}
spec:
  subscription:               # the token of `claude setup-token`
    secretKeyRef: {name: claude-login, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: api-key}
spec:
  apiKey:                     # an Anthropic API key
    secretKeyRef: {name: anthropic-key, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: own}
spec:
  endpoint:                   # your own server
    url: http://llm.ai.svc:4000
    header: Authorization     # default, sent as a bearer token; or x-api-key
    secretKeyRef: {name: llm, key: token}   # optional
    models:                   # optional
      default: team/large
      opus: team/large
      sonnet: team/medium
      haiku: team/small
      subagent: team/medium
```

The operator makes the egress rule of the login: `POST` to `/v1/messages` and `/v1/messages/*` of
`api.anthropic.com`, or of the endpoint under the path of its URL. No other path of the login host
can be reached through the sidecar, and so with the credential, and an own `AgentHttpEgress` rule
for its host and port is refused. The agent sees a placeholder, and the sidecar puts the value of
the Secret in. An agent can still spend the credential through the allowed host. `status.login` of
the `Agent` shows the rule. A missing Secret shows on the `Session` when it starts.

## Own endpoint

`endpoint` takes any server that speaks the Anthropic Messages API, such as a gateway you run:

- It must answer `POST` to `/v1/messages` and to the paths below it, after the path of your URL:
  with `url: https://llm.example.com/team`, that is `https://llm.example.com/team/v1/messages`.
  The sidecar refuses every other request to its host, a list of models (`GET /v1/models`) too.
- It takes the credential as `Authorization: Bearer <value>`, or in `x-api-key` with
  `header: x-api-key`. No other header can carry it.
- Anthropic does not support other models, and they can break features of Claude Code.
- Set all five models: Claude also uses the smaller ones, and an unset name asks your endpoint
  for a Claude model. There is no field for the alias `fable`. `subagent` is a default that an
  agent definition or Claude's own choice overrides. The suffix `[1m]` asks Claude Code for the
  long context and is not sent.
- Its host is a DNS name with a dot. A Service needs its namespace in `serviceNamespaces` or
  `namespaces`, and its network policy must admit the session pods.
- Over `http` the credential crosses the network unencrypted.
- A private CA goes in with `proxy.envs` and `proxy.volumeMounts` of the `Agent`.
- Without `secretKeyRef` nothing is put in, and the placeholder reaches the endpoint.

What is tested: CI runs a Session against a stand-in endpoint in a kind cluster, once with each
`header`, over `http`, with a path in the URL and all five models set (`endpoint-x-api-key` and
`endpoint-bearer` in `test/cluster/case-login.sh`). It checks that the request arrives at the right
path with the key in the right header only, that the agent container has the URL, the model names and
a placeholder, and that the key is nowhere in it.

What is not: a script stands in for Claude Code and sends one request, and the endpoint answers it
without a model. No real provider or gateway, no streamed answer, no `https` endpoint and no other
model is tested, so try yours with a prompt that uses tools before you rely on it.

## Usage

With `monitorUsage: true` the operator counts what a subscription or an API key has used. It does
not work with `endpoint`. See [usage.md](usage.md).

## What an Agent cannot set

The login comes only from the `AgentAuth`; a `.claude/settings.json` of a cloned project cannot
change it. So these are refused in `envs` and in `claudeSettings.env` of an [Agent](agents.md):

- `ANTHROPIC_*`, except `ANTHROPIC_BETAS` and names ending in `_SUPPORTED_CAPABILITIES`
- `CLAUDE_CODE_USE_*`, except `CLAUDE_CODE_USE_POWERSHELL_TOOL`
- `CLAUDE_CODE_OAUTH_*`, `CLAUDE_CODE_SUBAGENT_MODEL*`, `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`,
  `CLAUDE_CODE_EXTRA_BODY`

The variables that lead the agent through the sidecar are refused there too: the proxy, no-proxy
and CA variables of the operator. A cloned project can still change which model is asked, for
example with `CLAUDE_CODE_EXTRA_BODY` or `availableModels`, but not the login.

And these in `claudeSettings`: `apiKeyHelper`, `customHeadersHelper`, `policyHelper` and
`forceLogin*`. With `endpoint.models` also `modelOverrides`, `availableModels` and
`deniedModels`; with `models.default` also `model`. While the login is monitored also `statusLine`.
