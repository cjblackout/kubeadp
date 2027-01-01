#!/usr/bin/env bash
# Area: session repository change -- a changed spec.repo.url of a session
# restarts the agent, and the previous clone is not lost: the session-clone
# init container moves the workdir aside (named with the time, never deleted)
# and clones the new repository. The RepositoryInSync condition (reason
# MovedAside) and one event name the kept folder.

# Changed repository address: the session keeps running, the new clone is in
# the workdir, the old clone is kept next to it, and the conditions name it.
# Red if the init container re-cloned over the old clone or lost the record.
case_repochange_01_changed_url_keeps_the_old_clone() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local orch="stress-repo-orch" sess="stress-repo-sess" team="stress-repo-team"
  local gitpod="stress-git-http" gitsecret="stress-git-repos"
  local base="http://${gitpod}.${STRESS_NS}.svc:8000"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s teams.kubeadp.io "$team" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s pods "$gitpod" "$STRESS_NS"
  cleanup_k8s services "$gitpod" "$STRESS_NS"
  cleanup_k8s secrets "$gitsecret" "$STRESS_NS"

  ensure_mock_llm || return 1
  ensure_team "$team"
  ensure_orchestrator "$orch" "$team" || return 1

  # Two bare repositories (one file each, different content), served dumb-HTTP
  # by a pod that unpacks them: git falls back to the dumb protocol when the
  # smart endpoints are absent.
  local tmp img
  tmp="$(mktemp -d)"
  for r in a b; do
    git init -q --bare "$tmp/repo-$r.git"
    git -C "$tmp/repo-$r.git" symbolic-ref HEAD refs/heads/main
    git init -q -b main "$tmp/r$r"
    git -C "$tmp/r$r" config user.email stress@example.com
    git -C "$tmp/r$r" config user.name stress
    printf '%s\n' "$r" > "$tmp/r$r/f.txt"
    git -C "$tmp/r$r" add .
    git -C "$tmp/r$r" commit -qm one
    git -C "$tmp/r$r" push -q "$tmp/repo-$r.git" main
    git -C "$tmp/repo-$r.git" update-server-info
  done
  tar -czf "$tmp/repos.tgz" -C "$tmp" repo-a.git repo-b.git
  img="$(kctl -n "$STRESS_NS" get deploy mock-llm -o jsonpath='{.spec.template.spec.containers[0].image}')"
  if [[ -z "$img" ]]; then
    fail_case "the mock-llm image is the git-http pod image" "no image" "get deploy mock-llm"
    rm -rf "$tmp"
    return 1
  fi
  kctl -n "$STRESS_NS" create secret generic "$gitsecret" --from-file="repos.tgz=$tmp/repos.tgz" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Service
metadata: { name: ${gitpod}, namespace: ${STRESS_NS} }
spec:
  selector: { app: ${gitpod} }
  ports: [{ port: 8000, targetPort: 8000 }]
---
apiVersion: v1
kind: Pod
metadata: { name: ${gitpod}, namespace: ${STRESS_NS}, labels: { app: ${gitpod} } }
spec:
  automountServiceAccountToken: false
  containers:
  - name: http
    image: ${img}
    command: ["sh", "-c", "mkdir -p /tmp/repos && tar -xzf /srv/repos.tgz -C /tmp/repos && exec python3 -m http.server 8000 --bind 0.0.0.0 --directory /tmp/repos"]
    readinessProbe: { tcpSocket: { port: 8000 }, periodSeconds: 2 }
    resources:
      requests: { cpu: 10m, memory: 32Mi }
      limits: { cpu: 100m, memory: 128Mi }
    volumeMounts: [{ name: repos, mountPath: /srv }]
  volumes: [{ name: repos, secret: { secretName: ${gitsecret} } }]
EOF
  rm -rf "$tmp"
  wait_pod_ready "app=${gitpod}" 120 || return 1
  kctl -n "$STRESS_NS" exec "pod/${gitpod}" -- python3 -c 'import urllib.request; urllib.request.urlopen("http://127.0.0.1:8000/repo-a.git/info/refs").read()' >/dev/null \
    || { fail_case "the git-http pod serves repo-a.git" "info/refs not readable" "exec pod/$gitpod"; return 1; }

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${sess}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: ${orch} }
  project: ${orch}
  model: mock/mock-model
  repo:
    url: ${base}/repo-a.git
EOF

  _sess_running() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 240 2 "session ${sess} runs on repo-a" _sess_running || return 1
  kctl -n "$STRESS_NS" exec "deploy/${orch}-server" -c kubeadp-agent -- test -f "/workspace/sessions/${sess}/f.txt" \
    || { fail_case "repo-a is cloned into the session workdir" "f.txt missing" "exec agent pod"; return 1; }

  # Change the repository address: the roll of the orchestrator pod runs the
  # session-clone init container with the new url, which keeps the old clone
  # and clones the new one.
  kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io "$sess" --type=merge \
    -p "{\"spec\":{\"repo\":{\"url\":\"${base}/repo-b.git\"}}}" >/dev/null
  _moved() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o json | jq -r '.status.conditions[]? | select(.type=="RepositoryInSync") | .reason')" == "MovedAside" ]]
  }
  poll_until 300 2 "session ${sess} reports the changed repository" _moved || return 1
  poll_until 300 2 "session ${sess} runs again on repo-b" _sess_running || return 1

  local reason msg
  reason="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" \
    -o 'jsonpath={.status.conditions[?(@.type=="RepositoryInSync")].reason}' 2>/dev/null || true)"
  msg="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" \
    -o 'jsonpath={.status.conditions[?(@.type=="RepositoryInSync")].message}' 2>/dev/null || true)"
  assert_eq "MovedAside" "$reason" "RepositoryInSync reason after the url change" || return 1
  assert_contains "$msg" ".kept." "RepositoryInSync message names the kept folder" || return 1

  local kept
  kept="$(kctl -n "$STRESS_NS" exec "deploy/${orch}-server" -c kubeadp-agent -- sh -c \
    "ls -d /workspace/sessions/${sess}.kept.* 2>/dev/null | head -1" 2>/dev/null || true)"
  if [[ -z "$kept" ]]; then
    fail_case "the old clone is kept next to the workdir" "no .kept. sibling" "exec agent pod"
    return 1
  fi
  kctl -n "$STRESS_NS" exec "deploy/${orch}-server" -c kubeadp-agent -- test -f "${kept}/f.txt" \
    || { fail_case "the kept clone still has its content" "f.txt missing in ${kept}" "exec agent pod"; return 1; }
  assert_contains "$msg" "$kept" "RepositoryInSync message names the kept folder (path)" || return 1
  local newfile
  newfile="$(kctl -n "$STRESS_NS" exec "deploy/${orch}-server" -c kubeadp-agent -- cat "/workspace/sessions/${sess}/f.txt" 2>/dev/null || true)"
  assert_eq "b" "$newfile" "the new clone is in the workdir" || return 1

  # One event names the kept folder.
  local events
  events="$(kctl -n "$STRESS_NS" get events --field-selector "involvedObject.name=${sess}" \
    --no-headers 2>/dev/null || true)"
  assert_contains "$events" "RepoMovedAside" "the moved-aside event" || return 1
  assert_contains "$events" "$kept" "the moved-aside event names the kept folder" || return 1

  # The session is deleted and the agent confirms the removal.
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --wait=false >/dev/null
  _sess_gone() { ! kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" >/dev/null 2>&1; }
  poll_until 120 2 "session ${sess} is removed" _sess_gone || return 1
  return 0
}
