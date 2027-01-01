# shellcheck shell=bash
# shellcheck disable=SC2154,SC2034,SC2016 # variables shared with claude.sh and run.sh; jq programs
# The usage case: a pool at its limit starts no new Session until the window resets. With
# selfClose it asks the running ones to close themselves, follows the one that does, and ends the
# other once its turn is over. In the session pod this is the script of the prompts "usage ...";
# run.sh sources it for the case and for what it needs. The figures are made up.
if [[ -n ${transcript:-} ]]; then
  report_85() { # seconds to the reset
    status "$(jq -nc --arg s "$sid" --argjson in "$1" \
      '{session_id: $s, rate_limits: {seven_day: {used_percentage: 85, resets_at: (now + $in | floor)}}}')"
  }
  answer "usage: $line"
  case $line in
    'usage report '*) report_85 60 ;;
    'usage stay '*)
      prompt         # the asking
      report "$line" # holds the turn until a message
      ;;
    'usage close '*)
      said="usage handoff ${line##* }"
      report_85 180
      prompt # the asking
      answer "closing: $(jq -nc --arg e "$said" \
        '{jsonrpc:"2.0",id:1,method:"tools/call",params:{name:"self_close",arguments:{explanation:$e}}}' |
        curl -sS --noproxy '*' --max-time 30 -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
          -d @- "$(jq -r .mcpServers.session.url "$mcp")" | jq -r '.result.content[0].text')"
      ;;
  esac
else
  cleanup_usage() {
    local failed=0
    # The limit first: monitoring that a limit relies on stays on.
    if [[ -n $(k get sessionpool aaso-test-usage --ignore-not-found -o name) ]]; then
      k patch sessionpool aaso-test-usage --type=merge -p '{"spec":{"maxUsageThreshold":{"enabled":false}}}' || failed=1
    fi
    end_pools aaso-test-usage || failed=1
    k delete agent/aaso-test-usage agentauth/aaso-test-usage --ignore-not-found --timeout=90s || failed=1
    return "$failed"
  }

  # Reads the locals of setup.
  setup_usage() {
    apply <<YAML || return
apiVersion: any-agents.io/v1alpha1
kind: AgentAuth
metadata: {name: aaso-test-usage, labels: {aaso-test: "true"}}
spec:
  monitorUsage: true
  subscription:
    secretKeyRef: {name: aaso-test-key, key: token}
---
apiVersion: any-agents.io/v1alpha1
kind: Agent
metadata: {name: aaso-test-usage, labels: {aaso-test: "true"}}
spec:
  authRef: aaso-test-usage
  $gvisor
  selfCommand: {enabled: true}
  harness:
    image: $WRAPPER_IMAGE
    resources: {requests: {cpu: 50m, memory: 128Mi}, limits: {memory: 512Mi}}
  idleTimeout: 10m
  terminationGracePeriodSeconds: 30
  volumes: [{name: aaso-test, configMap: {name: aaso-test-scripts, defaultMode: 0555}}]
  volumeMounts:
    - {name: aaso-test, mountPath: /aaso-test, readOnly: true}
    - {name: aaso-test, mountPath: /usr/local/bin/claude, subPath: claude.sh, readOnly: true}
---
apiVersion: any-agents.io/v1alpha1
kind: SessionPool
metadata: {name: aaso-test-usage, labels: {aaso-test: "true"}}
spec:
  agentRef: aaso-test-usage
  maxSessions: 2
  maxUsageThreshold: {enabled: true, weekly: 80}
YAML
    k wait --for=condition=Accepted agent/aaso-test-usage --timeout=60s >&2 || return
    k wait --for=condition=TokenReady sessionpool/aaso-test-usage --timeout=90s >&2 || return
  }

  usage_held() {
    k get sessionpool aaso-test-usage -o json | jq -e 'any(.status.conditions[];
      .type == "WithinUsageLimit" and .status == "False" and (.message | startswith("weekly 85%, limit 80%, resets ")))' >/dev/null
  }
  other_sessions() { # of the pool, without these
    k get session -o json | jq -r '.items[] | select(.spec.poolRef == "aaso-test-usage" and
      (.metadata.name | IN($ARGS.positional[]) | not)) | .metadata.name' --args "$@"
  }
  second_session() { other=$(other_sessions "$session") && [[ -n $other ]]; }
  followed() { others=$(other_sessions "$stay" "$closer") && [[ -n $others ]]; }
  running() { k get session "$session" -o json | jq -e '.status.phase == "Running"' >/dev/null; }

  case_usage() {
    local waiting others other first stay closer said pool=aaso-test-usage
    case_pool=$pool token_secret=aaso-test-usage-token
    start "usage report $run"
    turn 1
    check 'the prompt was not answered' says 1 "usage: usage report $run"
    wait_for 40 'pool held at 85%' usage_held

    waiting=$(message 3 pool "$case_pool" "usage later $run")
    check "the second message was not queued: $waiting" jq -e '.state == "queued" and (.session // "") == ""' <<<"$waiting"
    check 'the message to the living Session was refused' send "more $run"
    turn 2 60
    check 'the living Session did not answer' says 2 'done'
    others=$(other_sessions "$session") || fail 'the Sessions cannot be read'
    check "the held pool made a Session: $others" test -z "$others"
    check 'switching monitorUsage off was not refused with the pool' refused 'SessionPool "aaso-test-usage"' \
      k patch agentauth aaso-test-usage --type=merge -p '{"spec":{"monitorUsage":false}}' --dry-run=server

    # Only read from here on: the waiting message starts by itself.
    wait_for 180 'Session for the waiting message after the reset' second_session
    first=$session session=$other
    turn 1
    check 'the waiting message was not answered' says 1 "usage: usage later $run"

    end_sessions "session/$first" "session/$other" >&2 || fail 'the Sessions did not end'
    k patch sessionpool "$pool" --type=merge \
      -p '{"spec":{"maxUsageThreshold":{"pace":{"soft":{},"selfClose":{},"hard":{}}}}}' >&2 || fail 'the pace was not set'
    start "usage stay $run" 4
    turn 1
    stay=$session
    start "usage close $run" 5
    closer=$session
    turn 1
    wait_for 90 'self-closed run in the history' entry self_closed
    check 'the pool does not hold' usage_held
    others=$(other_sessions "$stay" "$closer") || fail 'the Sessions cannot be read'
    check "a Session followed while the pool held: $others" test -z "$others"

    session=$stay
    said=$(reported) || fail 'the other Session was not asked'
    check "the asking is another: $said" [ "${said#Usage limit: the weekly usage of your login is 85%}" != "$said" ]
    sleep 5
    check 'the asked Session was ended during its turn' running
    send "go on $run" 6
    wait_for 90 'end of the asked, idle Session' entry usage_limit

    wait_for 260 'Session from the handoff after the reset' followed
    check "more than one Session followed: $others" [ "$(wc -w <<<"$others")" -eq 1 ]
    session=$others
    turn 1
    check 'the new Session did not start from the handoff' has ".type == \"user.message\" and
      (.text | startswith(\"Session $closer closed itself\") and endswith(\"usage handoff $run\"))"
  }
fi
