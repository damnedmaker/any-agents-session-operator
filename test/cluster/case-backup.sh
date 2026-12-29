# shellcheck shell=bash
# shellcheck disable=SC2154,SC2034 # variables shared with run.sh and with the commands of the guide
# The commands of docs/backup.md, as they stand there, around the loss of the database, the bucket
# and every object of NAMESPACE. Sourced by run.sh; in the pod case-resume.sh answers.
if [[ -z ${transcript:-} ]]; then
  guide() { # heading: runs the commands of that part of the guide
    local commands
    commands=$(awk -v h="## $1" '/^## / {on = $0 == h} /^```$/ {code = 0} on && code; on && /^```sh$/ {code = 1}' "$here/../../docs/backup.md")
    check "docs/backup.md has no commands under $1" test -n "$commands"
    echo "--- docs/backup.md: $1"
    eval "$commands"
  }
  # The clients of the database are in its pod.
  psql() { op exec -i deploy/postgres -- psql "$@"; }
  pg_dump() { op exec deploy/postgres -- pg_dump "$@"; }
  in_transcript() { api_call "/sessions/$NAMESPACE/$session/transcript" | grep -q "$1"; }
  no_token() { [[ -z $(k get secret "$pool-token" --ignore-not-found -o name) ]]; }

  case_backup() {
    local old port read='.run == 2 and .type == "turn.completed" and (.text | startswith("read="))'
    local DATABASE_URL='postgresql:///postgres?user=postgres' BUCKET=s3://sessions BACKUP=s3://sessions-backup/1
    # Not local: the trap runs after the function. forward is that of ha_forward.
    s3_forward='' forward=''
    trap 'for f in $s3_forward $forward; do kill "$f" 2>/dev/null || true; done' EXIT
    check 'the aws CLI is not there' command -v aws
    kubectl -n "$OPERATOR_NAMESPACE" port-forward svc/s3 :7070 >"$tmp/s3" 2>&1 &
    s3_forward=$!
    wait_for 30 'port-forward to S3' grep -q '^Forwarding from 127' "$tmp/s3"
    port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) .*/\1/p' "$tmp/s3")
    export AWS_ENDPOINT_URL=http://127.0.0.1:$port AWS_REGION=us-east-1 AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
    AWS_ACCESS_KEY_ID=$(op get secret stores -o jsonpath='{.data.access}' | base64 --decode)
    AWS_SECRET_ACCESS_KEY=$(op get secret stores -o jsonpath='{.data.s3}' | base64 --decode)
    aws s3 mb "${BACKUP%/*}"
    mkdir "$tmp/guide"
    cd "$tmp/guide" || fail 'no folder for the backup'

    own_agent backup aaso-test <<<'idleTimeout: 30m'
    start "resume write $run"
    turn 1
    check 'the file was not written' says 1 'wrote on *'
    wait_for 60 'saved transcript' in_transcript 'wrote on'
    old=$(k get session "$session" -o jsonpath='{.metadata.uid}')
    guide 'Stop the operator'
    guide 'Back up'
    guide 'Start the operator'

    # The loss. The operator runs, so it erases what it holds of the Sessions too.
    # shellcheck disable=SC2046 # a list of names
    end_pools $(k get sessionpool -o jsonpath='{.items[*].metadata.name}')
    k delete session,agent,agentauth,agenthttpegress,agentmcpserver,agentmcpservertooloverride,agentschat,schedule,webhook --all --timeout=90s
    wait_for 90 'end of the Secret of the lost pool' no_token
    guide 'Stop the operator'
    op delete pod -l app=postgres --timeout=60s
    op rollout status deployment/postgres --timeout=120s --request-timeout=0
    aws s3 rm --recursive --only-show-errors "$BUCKET"
    check 'control: the database still has the tables' test "$(psql "$DATABASE_URL" -Atc "SELECT to_regnamespace('aaso') IS NULL")" = t
    check 'control: the bucket still has objects' test -z "$(aws s3 ls --recursive "$BUCKET")"
    check 'control: there are objects left' test -z "$(k get any-agents -o name)"

    guide Restore
    guide 'Start the operator'
    ha_forward
    check 'the Session has the UID of before' test "$(k get session "$session" -o jsonpath='{.metadata.uid}')" != "$old"
    k wait --for=condition=TokenReady "sessionpool/$pool" --timeout=90s
    wait_for 180 'second run' session_is '.run == 2'
    send 'resume read'
    wait_for 150 'answer of the second run' has "$read"
    # The conversation is back, the file of the lost pod is not.
    check 'the conversation is gone, or the file is there' has "$read and (.text | startswith(\"read= earlier=1 \"))"
    check 'the events of the first run are gone' says 1 'wrote on *'
  }
fi
