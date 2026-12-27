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
forward=
finish() {
  local status=$?
  # What the cluster says, before the mise task removes it. It holds invented objects only.
  ((status == 0)) || {
    k get sessions,pods -o wide
    k describe pods
    k logs -l any-agents.io/session --all-containers --prefix --tail=50
    kubectl -n "$operator" logs -l app.kubernetes.io/component=controller --tail=30
    [[ -z ${session:-} ]] || call "$api/events?namespace=$ns&session=$session&follow=false"
    echo "DEBUG session=${session:-} api=${api:-}"
    k get session -o yaml
    call "$api/sessions/$ns/$session"; echo
    call "$api/sessions/$ns/$session/messages"; echo
    curl -sS -i --max-time 15 -H @<(printf 'Authorization: Bearer %s\n' "$token") "$api/events?namespace=$ns&session=$session&follow=false" | head -40
    pod=$(k get pod -l any-agents.io/session -o name | head -1)
    k exec "$pod" -c agent -- sh -c 'curl -s --noproxy "*" localhost:8080/v1/state; echo; find /home/agent /tmp -name "*.jsonl" | xargs cat; ls -l /aaso-test /usr/local/bin/claude; cat /proc/[0-9]*/cmdline | tr "\0" " "'
    kubectl -n "$operator" logs -l app.kubernetes.io/component=controller --tail=-1 | grep -v '"msg":"Starting'
    kubectl -n "$operator" logs -l app.kubernetes.io/component=api --tail=40
  } >&2 || true
  [[ -z $forward ]] || kill "$forward" 2>/dev/null || true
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
# case-notes.sh is what the stand-in does with a prompt that starts with "notes".
k create configmap stand-in --from-file=test/cluster/claude.sh \
  --from-literal=case-notes.sh='answer "The notes for 1.4.0 are in notes.md: two features and one fix."' \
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
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: release-notes}
spec:
  authRef: example
  harness:
    image: ${image/session-operator:/session-wrapper:}
    resources: {requests: {cpu: 50m, memory: 128Mi}, limits: {memory: 512Mi}}
  idleTimeout: 15m
  volumes: [{name: stand-in, configMap: {name: stand-in, defaultMode: 0555}}]
  volumeMounts:
    - {name: stand-in, mountPath: /aaso-test, readOnly: true}
    - {name: stand-in, mountPath: /usr/local/bin/claude, subPath: claude.sh, readOnly: true}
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
forward=$!
wait_for 'port-forward' grep -q '^Forwarding from 127' "$work/forward"
api=http://127.0.0.1:$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) .*/\1/p' "$work/forward")/v1
token=$(k get secret release-notes-token -o jsonpath='{.data.token}' | base64 --decode)
call() { curl -fsS --max-time 15 -H @<(printf 'Authorization: Bearer %s\n' "$token") "$@"; }

session=
send() {
  session=$(call "$api/messages" -d '{"id":"example-1","namespace":"sessions","pool":"release-notes","text":"notes Write the release notes for 1.4.0."}' |
    jq -er .session)
}
answered() { call "$api/events?namespace=$ns&session=$session&follow=false" | grep '"turn.completed"' >/dev/null; }
wait_for 'Session' send
wait_for 'answer of the Session' answered

shot objects 'kubectl -n sessions get agentauths,agents,sessionpools'
shot sessions 'kubectl -n sessions get sessions'
shot session "kubectl -n sessions describe session $session"
# shellcheck disable=SC2016 # $api and $token are shown as typed and expanded by eval
shot status 'curl -fsS -H "Authorization: Bearer $token" \
  "$api/sessions/sessions/'"$session"'" | jq .'

call -X POST "$api/sessions/$ns/$session/stop" -o /dev/null
ended() { curl -fsS --max-time 15 "$api/history?namespace=$ns" | jq -e '.runs | length > 0'; }
wait_for 'finished run in the history' ended
# shellcheck disable=SC2016
shot history 'curl -fsS "$api/history?namespace=sessions" | jq .'

# Publish only when every picture was made.
rm -rf dist/pictures
mkdir -p dist/pictures
cp "$work"/*.svg "$work"/*.txt dist/pictures/
echo "pictures: written to dist/pictures" >&2
