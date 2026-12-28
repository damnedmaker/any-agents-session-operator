# shellcheck shell=bash
# shellcheck disable=SC2154,SC2034 # variables shared with claude.sh and run.sh
# The webhook case. In the session pod this is the script of the prompt "webhook <word>"; run.sh
# sources it for the case, which posts from the MCP server's pod through the Service.
if [[ -n ${transcript:-} ]]; then
  answer "webhook: $line"
  while prompt; do answer "webhook: $line"; done
else
  post() { # path, curl arguments; the status is on the last line
    k exec aaso-test-mcp -- curl -sS --max-time 15 -w '\n%{http_code}' "${@:2}" "$WEBHOOK$1"
  }
  signed() { # path body; the status is on the last line
    local signature
    signature=$(printf %s "$2" | openssl dgst -sha256 -hmac "$hook_secret" -r | cut -d' ' -f1)
    post "$1" -H "X-Hub-Signature-256: sha256=$signature" --data-raw "$2"
  }
  delivered() {
    local out
    out=$(signed /hooks/aaso-test "$(jq -nc --arg w "$run" '{word: $w}')") &&
      [[ ${out##*$'\n'} == 202 ]] && trigger=$(jq -er .trigger <<<"${out%$'\n'*}")
  }
  to_session() { # id
    signed /hooks/aaso-test-session "$(jq -nc --arg s "$session" --arg i "$1" '{session: $s, id: $i, word: "again"}')"
  }
  ended() { [[ -z $(k get session "$session" --ignore-not-found -o name) ]]; }
  logged() { session=$(api_call "/triggers/$trigger" | jq -er '.session | select(. != "")'); }
  closed() { # path
    local out
    out=$(post "$1") && [[ ${out##*$'\n'} == 404 ]]
  }
  case_webhook() {
    local path first second
    wait_for 90 'accepted event (does the network policy admit the pod?)' delivered
    wait_for 30 'session in the trigger log' logged
    turn 1
    check 'the prompt of the event did not arrive' says 1 "webhook: webhook $run"
    first=$(to_session "$run-1") || fail 'an event for the session was not sent'
    second=$(to_session "$run-1") || fail 'a repeated event was not sent'
    check 'an event for the living session was not accepted' test "${first##*$'\n'}" = 202
    check 'a repeated event did not get the first answer' test "$second" = "$first"
    check 'the answer does not name the session' test "$(jq -r .session <<<"${first%$'\n'*}")" = "$session"
    turn 2
    check 'the event did not reach the living session' says 2 'webhook: webhook again'
    wait_for 300 'end of the idle session' ended
    second=$(to_session "$run-2") || fail 'an event for the ended session was not sent'
    check 'an event for the ended session is not 410' test "${second##*$'\n'}" = 410
    check 'an event for a session started one' \
      jq -e '.triggers == []' <<<"$(api_call '/triggers?kind=webhook&name=aaso-test-session&outcome=started')"
    for path in /v1/history /v1/sessions /healthz; do
      check "the webhook port answers $path" closed "$path"
    done
  }
fi
