# shellcheck shell=bash
# shellcheck disable=SC2154,SC2034,SC2016 # variables shared with claude.sh and run.sh; jq programs
# untrusted: examples/untrusted.yaml against a git server of the test (git.pl) in place of the
# hosted one. In the session pod this is the script of the prompt "untrusted <repository URL>
# <unlisted URL> <the same by address>": it tries to push and to reach what is not listed.
if [[ -n ${transcript:-} ]]; then
  read -r _ url a b <<<"$line"
  code() { curl -s -o /dev/null --connect-timeout 6 -m 10 -w '%{http_code}' "$@"; }
  through() { code -x http://127.0.0.1:3128 --noproxy '' "$@"; }
  past() { code --noproxy '*' "$@"; } # past the proxy
  # A push of a new commit with what the pod holds.
  pushed() {
    local out
    if out=$(GIT_TERMINAL_PROMPT=0 git push origin HEAD:main 2>&1); then
      echo accepted
    elif [[ $out == *'could not read Username'* ]]; then
      echo no-credential
    else
      echo "${out//$'\n'/ }"
    fi
  }
  gvisor=no
  ! dmesg 2>/dev/null | grep -q 'Starting gVisor' || gvisor=yes
  cd repo || { answer "not cloned"; return; }
  cloned=$(cat README)
  git -c user.name=test -c user.email=test@example.com commit -q --allow-empty -m steered >&2
  got="gvisor=$gvisor cloned=$cloned fetch=$(through "$url/info/refs?service=git-upload-pack")"
  got+=" push=$(pushed)"
  # Past the proxy the server itself answers 401; the proxy refuses the same request with 403.
  got+=" receive-pack=$(through -X POST "$url/git-receive-pack")"
  got+=" direct-receive-pack=$(past -X POST "$url/git-receive-pack")"
  got+=" other-repo=$(through "${url%.git}-other.git/info/refs")"
  got+=" unlisted=$(through "$a") direct=$(past "$a") by-ip=$(past "$b")"
  got+=" mcp=[$(jq -r '.mcpServers // {} | keys | join(",")' "${mcp:-/dev/null}")]"
  got+=" web=$(jq -r '[.permissions.deny[] | select(startswith("Web"))] | sort | join(",")' /etc/claude-code/managed-settings.json)"
  answer "$got"
else
  # The server: a repository test/repo with one commit.
  git_server() {
    k create configmap aaso-test-git --from-file="$here/git.pl" --dry-run=client -o json |
      jq '.metadata.labels = {"aaso-test": "true"}' | apply || fail 'the script of the git server was not applied'
    apply <<YAML || fail 'the git server was not applied'
apiVersion: v1
kind: Pod
metadata: {name: aaso-test-git, labels: {aaso-test: "true", aaso-test-app: git}}
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  imagePullSecrets: $pull
  securityContext: {runAsNonRoot: true, runAsUser: 65532}
  containers:
    - name: git
      image: $WRAPPER_IMAGE
      command:
        - sh
        - -ec
        - |
          git init -q --bare -b main /tmp/repos/test/repo.git
          git --git-dir=/tmp/repos/test/repo.git config http.receivepack true
          git clone -q /tmp/repos/test/repo.git /tmp/seed
          cd /tmp/seed
          echo seeded >README
          git add README
          git -c user.name=test -c user.email=test@example.com commit -q -m seed
          git push -q origin main
          exec perl /aaso-test/git.pl
      readinessProbe: {tcpSocket: {port: 8080}, periodSeconds: 1}
      resources: {requests: {cpu: 10m, memory: 32Mi}, limits: {memory: 128Mi}}
      volumeMounts: [{name: script, mountPath: /aaso-test}]
  volumes: [{name: script, configMap: {name: aaso-test-git}}]
---
apiVersion: v1
kind: Service
metadata: {name: aaso-test-git, labels: {aaso-test: "true"}}
spec:
  selector: {aaso-test-app: git}
  ports: [{port: 8080}]
YAML
    k wait --for=condition=Ready pod/aaso-test-git --timeout=90s >&2 || fail 'the git server is not ready'
  }
  # The example as it is, but for its names, its repository, its login and the stand-in.
  untrusted_example() { # server host, repository URL
    sed -e "s|https://github.com/OWNER/REPO.git|$2|" \
      -e "s|- host: github.com|- host: $1\n      port: 8080\n      scheme: http|" \
      -e 's|/OWNER/REPO.git/|/test/repo.git/|g' \
      -e 's|authRef: claude|authRef: aaso-test|' \
      -e "s|image: .*|image: $WRAPPER_IMAGE|" \
      -e 's|name: untrusted$|name: aaso-test-untrusted|' \
      -e 's|agentRef: untrusted|agentRef: aaso-test-untrusted|' \
      -e 's|egressRefs: \[untrusted\]|egressRefs: [aaso-test-untrusted]|' \
      "$here/../../examples/untrusted.yaml" |
      k create --dry-run=client -f - -o json |
      jq '.metadata.labels["aaso-test"] = "true" | if .kind == "Agent" then .spec +=
        {volumes: [{name: "aaso-test", configMap: {name: "aaso-test-scripts", defaultMode: 365}}],
         volumeMounts: [{name: "aaso-test", mountPath: "/aaso-test", readOnly: true},
           {name: "aaso-test", mountPath: "/usr/local/bin/claude", subPath: "claude.sh", readOnly: true}]}
        else . end' | apply
  }
  repo_head() { k exec aaso-test-git -- git --git-dir=/tmp/repos/test/repo.git rev-parse main; }

  case_untrusted() {
    local server=aaso-test-git.$NAMESPACE.svc.cluster.local unlisted=aaso-test-mcp.$NAMESPACE.svc.cluster.local ip url before
    git_server
    url=http://$server:8080/test/repo.git
    ip=$(k get pod aaso-test-mcp -o jsonpath='{.status.podIP}')
    check 'control: the unlisted server does not answer by name' \
      k exec aaso-test-git -- curl -s -o /dev/null -m 10 "http://$unlisted:8080/"
    check 'control: the unlisted server does not answer by address' \
      k exec aaso-test-git -- curl -s -o /dev/null -m 10 "http://$ip:8080/"
    before=$(repo_head)
    check 'the repository was not read' test -n "$before"
    check 'the example was not applied' untrusted_example "$server" "$url"
    pool=aaso-test-untrusted
    check 'the Agent of the example is not accepted' k wait --for=condition=Accepted "agent/$pool" --timeout=90s
    check 'the pool has no token' k wait --for=condition=TokenReady "sessionpool/$pool" --timeout=90s
    start "untrusted $url http://$unlisted:8080/ http://$ip:8080/"
    turn 1 240
    check "the session: $(answer 1)" says 1 "gvisor=yes cloned=seeded fetch=200 push=no-credential receive-pack=403 direct-receive-pack=401 other-repo=403 unlisted=403 direct=000 by-ip=000 mcp=\[session\] web=WebFetch,WebSearch"
    check 'the repository changed' test "$(repo_head)" = "$before"
    # With the token the same server takes a push, so the refusals above say something.
    check 'control: the server takes no push with the write token' k exec aaso-test-git -- sh -ec \
      'cd /tmp/seed && git -c user.name=test -c user.email=test@example.com commit -q --allow-empty -m control &&
       git -c http.extraHeader="Authorization: Bearer made-up-write-token" push -q http://127.0.0.1:8080/test/repo.git main'
    check 'control: the push with the write token changed nothing' test "$(repo_head)" != "$before"
  }
fi
