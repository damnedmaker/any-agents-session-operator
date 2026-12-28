#!/usr/bin/env bash
# Writes the terminal pictures of the docs and their text (dist/pictures/*.svg and *.txt) from
# invented objects in a fresh kind cluster of test/cluster/up.sh; `mise run docs:pictures` makes
# one and removes it. The stand-in of the cluster tests answers for claude: no model is asked.
# ANY_DOCS_DENYLIST may name a file of words that must not be pictured.
set -euo pipefail
shopt -s inherit_errexit
KC=${CLUSTER_KUBECONFIG:?the kubeconfig of the kind cluster}
context=kind-${CLUSTER_NAME:-aaso}
deny=${ANY_DOCS_DENYLIST:-}
if [[ -z $deny ]]; then
  echo "pictures: ANY_DOCS_DENYLIST not set, word search skipped" >&2
elif [[ ! -s $deny || ! -r $deny ]]; then
  echo "pictures: ANY_DOCS_DENYLIST is empty, missing or unreadable" >&2
  exit 1
else
  deny=$(realpath "$deny") # before the cd below
fi

cd "$(dirname "$0")/.."
ns=sessions operator=any-agents-session-operator
service=aaso-$operator-api
work=$(mktemp -d)
forwards=()
finish() {
  local status=$?
  # What the cluster says, before the mise task removes it. It holds invented objects only.
  ((status == 0)) || {
    k get sessions,pods -o wide
    k describe pods
    k logs -l any-agents.io/session --all-containers --prefix --tail=50
    kubectl -n "$operator" logs -l app.kubernetes.io/component=controller --tail=30
    [[ -z ${session:-} ]] || call "$api/events?namespace=$ns&session=$session&follow=false"
  } >&2 || true
  ((${#forwards[@]} == 0)) || kill "${forwards[@]}" 2>/dev/null || true
  rm -rf "$work"
}
trap finish EXIT
# Every kubectl of this script, also a pictured one, reaches the kind cluster only.
kubectl() { command kubectl --kubeconfig "$KC" --context "$context" "$@"; }
k() { kubectl --request-timeout=30s -n "$ns" "$@"; }
wait_for() { # what, command...
  local end=$((SECONDS + 180))
  until "${@:2}" >/dev/null 2>&1; do
    ((SECONDS < end)) || { echo "pictures: no $1" >&2; exit 1; }
    sleep 2
  done
}

# shot <name> <command>: run the command and draw it with its output.
shot() {
  local out text line cols=0 rows y=28 w h found=1
  out=$(eval "$2" | expand)
  [[ -n $out ]] || { echo "pictures: $1 printed nothing" >&2; exit 1; }
  text="\$ $2"$'\n'"$out"
  if [[ -n $deny ]]; then
    found=0
    grep -qiF -f "$deny" <<<"$text" || found=$?
  fi
  # 1 is the only status of grep that says no word matched.
  ((found == 1)) || { echo "pictures: a denied word is in $1, or the search failed" >&2; exit 1; }
  printf '%s\n' "$text" >"$work/$1.txt"
  while IFS= read -r line; do ((${#line} <= cols)) || cols=${#line}; done <<<"$text"
  rows=$(wc -l <<<"$text")
  w=$((cols * 9 + 32)) h=$((rows * 20 + 24))
  {
    printf '<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">\n' "$w" "$h" "$w" "$h"
    printf '<rect width="100%%" height="100%%" rx="6" fill="#0a0f10"/>\n'
    printf '<g font-family="ui-monospace,Menlo,Consolas,monospace" font-size="14" fill="#dde7e9">\n'
    while IFS= read -r line; do
      # textLength keeps the columns whatever monospace font the reader has.
      printf '<text x="16" y="%d" textLength="%d" xml:space="preserve">%s</text>\n' "$y" $((${#line} * 9)) \
        "$(sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g' <<<"$line")"
      y=$((y + 20))
    done <<<"$text"
    printf '</g>\n</svg>\n'
  } >"$work/$1.svg"
  (($(wc -c <"$work/$1.svg") <= 300000)) || { echo "pictures: $1 is over 300 kB" >&2; exit 1; }
}

image=$(kubectl -n "$operator" get deploy \
  -l app.kubernetes.io/component=controller -o jsonpath='{.items[0].spec.template.spec.containers[0].image}')
# agent <name> [spec lines]: an Agent of the stand-in with the resources and the volume of every
# picture.
agent() {
  cat <<YAML
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: $1}
spec:
  authRef: example
  harness:
    image: ${image/session-operator:/session-wrapper:}
    resources: {requests: {cpu: 50m, memory: 128Mi}, limits: {memory: 512Mi}}
  idleTimeout: 15m
  ${2:-}
  volumes: [{name: stand-in, configMap: {name: stand-in, defaultMode: 0555}}]
  volumeMounts:
    - {name: stand-in, mountPath: /aaso-test, readOnly: true}
    - {name: stand-in, mountPath: /usr/local/bin/claude, subPath: claude.sh, readOnly: true}
YAML
}

# case-<word>.sh is what the stand-in does with a prompt that starts with <word>. talk sends the
# rest of the prompt to the chat room through the session's own tool.
# shellcheck disable=SC2016 # expanded in the session pod
talk='read -r _ said <<<"$line"
jq -nc --arg t "$said" "{jsonrpc:\"2.0\",id:1,method:\"tools/call\",params:{name:\"chat_send\",arguments:{chat:\"feature-x\",room:true,text:\$t}}}" |
  curl -sS --noproxy "*" --max-time 30 -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" -d @- "$(jq -r .mcpServers.session.url "$mcp")" >/dev/null
answer "sent to the room"'
# shellcheck disable=SC2016
k create configmap stand-in --from-file=test/cluster/claude.sh \
  --from-literal=case-notes.sh='answer "The notes for 1.4.0 are in notes.md: two features and one fix."' \
  --from-literal=case-talk.sh="$talk" \
  --from-literal=case-kernel.sh='answer "uname -r inside the session: $(uname -r)"' \
  --dry-run=client -o yaml | k apply -f -
k apply -f - <<YAML
apiVersion: v1
kind: Secret
metadata: {name: model-key}
stringData: {token: made-up-no-model-is-asked}
---
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: example}
spec: {apiKey: {secretKeyRef: {name: model-key, key: token}}}
---
$(agent release-notes)
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: release-notes}
spec: {agentRef: release-notes, maxSessions: 2}
YAML
k wait --for=condition=Accepted agent/release-notes --timeout=90s
k wait --for=condition=TokenReady sessionpool/release-notes --timeout=90s

# Not the function above: in the background it is a subshell, and the trap would kill only that.
command kubectl --kubeconfig "$KC" --context "$context" -n "$operator" port-forward "service/$service" :8080 >"$work/forward" 2>&1 &
forwards+=($!)
wait_for 'port-forward' grep -q '^Forwarding from 127' "$work/forward"
api=http://127.0.0.1:$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) .*/\1/p' "$work/forward")/v1
token=$(k get secret release-notes-token -o jsonpath='{.data.token}' | base64 --decode)
call() { curl -fsS --max-time 15 -H @<(printf 'Authorization: Bearer %s\n' "$token") "$@"; }

session=
posted() { # pool, id, text; token is the pool's from here on
  token=$(k get secret "$1-token" -o jsonpath='{.data.token}' | base64 --decode)
  session=$(call "$api/messages" \
    -d "$(jq -nc --arg p "$1" --arg i "$2" --arg t "$3" '{id:$i, namespace:"sessions", pool:$p, text:$t}')" |
    jq -r '.session // empty') && [[ -n $session ]] # empty until the pool has claimed it
}
send() { posted release-notes example-1 'notes Write the release notes for 1.4.0.'; }
answered() { call "$api/events?namespace=$ns&session=$session&follow=false" | grep '"turn.completed"' >/dev/null; }
wait_for 'Session' send
wait_for 'answer of the Session' answered

shot objects 'kubectl -n sessions get agentauths,agents,sessionpools'
shot sessions 'kubectl -n sessions get sessions'
shot session "kubectl -n sessions describe session $session"
# shellcheck disable=SC2016 # $api and $token are shown as typed and expanded by eval
shot status 'curl -fsS -H "Authorization: Bearer $token" \
  "$api/sessions/sessions/'"$session"'" | jq .'

# shellcheck disable=SC2016
shot pod 'kubectl -n sessions get pod -l any-agents.io/session='"$session"' -o json |
  jq ".items[0].spec.containers[] | {name, resources, mounts: [.volumeMounts[]?.mountPath]}"'

call -X POST "$api/sessions/$ns/$session/stop" -o /dev/null
admin=$(kubectl -n "$operator" get secret stores -o jsonpath='{.data.admin}' | base64 --decode)
ended() { curl -fsS --max-time 15 -H @<(printf 'Authorization: Bearer %s\n' "$admin") "$api/history?namespace=$ns" | jq -e '.runs | length > 0'; }
wait_for 'finished run in the history' ended
# shellcheck disable=SC2016
shot history 'curl -fsS -H "Authorization: Bearer $admin" "$api/history?namespace=sessions" | jq .'

# Step 4: one MCP server. The server is the operator's own for data, with its token.
mcp_service=$(kubectl -n "$operator" get svc -o json | jq -r '.items[].metadata.name | select(endswith("-mcp-server"))')
kubectl -n "$operator" get secret stores -o jsonpath='{.data.mcp}' | base64 --decode |
  k create secret generic sessions-mcp --from-file=token=/dev/stdin
k apply -f - <<YAML
apiVersion: any-agents.io/v1alpha1
kind: AgentMcpServer
metadata: {name: sessions-data}
spec:
  url: http://$mcp_service.$operator.svc.cluster.local:8090/mcp
  auth: {token: {secretRef: {name: sessions-mcp, key: token}}}
YAML
listed() { k get agentmcpserver sessions-data -o json | jq -e '.status.tools | length > 0'; }
wait_for 'tools of the MCP server' listed
shot mcp 'kubectl -n sessions get agentmcpserver sessions-data -o json | jq -c ".status.tools[]"'

# Step 5: one egress rule with a credential.
k create secret generic github-read --from-literal=token=made-up-not-a-token
k apply -f - <<YAML
apiVersion: any-agents.io/v1alpha1
kind: AgentHttpEgress
metadata: {name: github-read}
spec:
  rules:
    - host: api.github.com
      methods: [GET]
      paths: ["/repos/example/shop", "/repos/example/shop/*"]
      inject: {name: Authorization, prefix: "Bearer ", secretKeyRef: {name: github-read, key: token}}
---
$(agent reader 'egressRefs: [github-read]')
YAML
k wait --for=condition=Accepted agent/reader agenthttpegress/github-read --timeout=90s
shot egress 'kubectl -n sessions get agenthttpegresses,agents'

# Step 6: a Schedule, then a Webhook.
hook=$(openssl rand -hex 32)
printf %s "$hook" | k create secret generic build-webhook --from-file=token=/dev/stdin
k apply -f - <<YAML
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: builds}
spec: {agentRef: release-notes, maxSessions: 1}
---
apiVersion: any-agents.io/v1alpha1
kind: Schedule
metadata: {name: morning}
spec: {poolRef: release-notes, schedule: "0 7 * * *", startPrompt: notes Say good morning}
---
apiVersion: any-agents.io/v1alpha1
kind: Webhook
metadata: {name: builds}
spec:
  poolRef: builds
  path: builds
  auth: {token: {secretKeyRef: {name: build-webhook, key: token}}}
  startPrompt: "notes A build failed: {{ .body.job }}"
YAML
k wait --for=condition=Accepted webhook/builds schedule/morning --timeout=90s
hooks=$(kubectl -n "$operator" get svc -o json | jq -r '.items[] | select(.metadata.name | endswith("-webhook")) | "\(.metadata.name) \(.spec.ports[0].port)"')
read -r hooks_service hooks_port <<<"$hooks"
command kubectl --kubeconfig "$KC" --context "$context" -n "$operator" port-forward "service/$hooks_service" ":$hooks_port" >"$work/hooks" 2>&1 &
forwards+=($!)
wait_for 'port-forward of the webhooks' grep -q '^Forwarding from 127' "$work/hooks"
# shellcheck disable=SC2034 # used by the pictured command
webhooks=http://127.0.0.1:$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) .*/\1/p' "$work/hooks")
# shellcheck disable=SC2016 # $webhooks and $hook are shown as typed
shot webhook 'kubectl -n sessions get schedules,webhooks
curl -sS -w "\nHTTP %{http_code}\n" -H "Authorization: Bearer $hook" -d "{\"job\":\"unit-tests\"}" "$webhooks/hooks/builds"'

# Step 7: two sessions in one room; one sends, the other gets it.
k apply -f - <<YAML
apiVersion: any-agents.io/v1alpha1
kind: AgentsChat
metadata: {name: feature-x}
spec: {followupPrompt: "notes {{ .text }}"}
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: reviewers}
spec: {agentRef: release-notes, maxSessions: 1, chatRefs: [{name: feature-x}]}
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: planners}
spec: {agentRef: release-notes, maxSessions: 1, chatRefs: [{name: feature-x, allowRoomMessages: true}]}
YAML
k wait --for=condition=TokenReady sessionpool/reviewers sessionpool/planners --timeout=90s
wait_for 'reviewer' posted reviewers review-1 'notes Wait for a branch.'
wait_for 'answer of the reviewer' answered
wait_for 'planner' posted planners plan-1 'talk Please review the branch of release 1.4.0.'
said() { curl -fsS --max-time 15 -H @<(printf 'Authorization: Bearer %s\n' "$admin") "$api/chats/$ns/feature-x/messages" | jq -e '.messages | length > 0'; }
wait_for 'message in the room' said
# shellcheck disable=SC2016
shot chat 'curl -fsS -H "Authorization: Bearer $admin" "$api/chats/sessions/feature-x/messages" |
  jq ".messages[] | {from: .from.pool, to: [.to[].pool], text}"'

# Step 8: a warm session waits for its event.
k apply -f - <<YAML
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: triage}
spec: {agentRef: release-notes, maxSessions: 2, warmSessions: 1}
YAML
is_warm() { k get sessions -o json | jq -e '.items[] | select(.spec.poolRef == "triage" and .status.phase == "Warm")'; }
wait_for 'warm Session' is_warm
counted() { k get sessionpool triage -o json | jq -e '.status.warm == 1'; }
wait_for 'count of the warm Session' counted
shot warm 'kubectl -n sessions get sessionpools,sessions'

# Step 9: the agent container in gVisor.
k apply -f - <<YAML
$(agent kernel 'gVisor: {enabled: true}')
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: kernel}
spec: {agentRef: kernel, maxSessions: 1}
YAML
k wait --for=condition=TokenReady sessionpool/kernel --timeout=90s
wait_for 'Session in gVisor' posted kernel kernel-1 'kernel Which kernel is this?'
wait_for 'answer from gVisor' answered
# shellcheck disable=SC2016
shot gvisor 'curl -fsS -H "Authorization: Bearer $token" "$api/events?namespace=sessions&follow=false&session='"$session"'" |
  grep "\"turn.completed\"" | sed "s/^data: //" | jq -r .text'

# Publish only when every picture was made.
rm -rf dist/pictures
mkdir -p dist/pictures
cp "$work"/*.svg "$work"/*.txt dist/pictures/
echo "pictures: written to dist/pictures" >&2
