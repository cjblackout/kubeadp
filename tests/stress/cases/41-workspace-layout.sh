#!/usr/bin/env bash
# Folders of a Project: contexts, jobs and sessions, each session with a
# repository of its own.

_layout_setup() {
  local ag="$1"
  ensure_team "layout-team" || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata: { name: ${ag} }
spec:
  repos:
  - name: hello
    git:
      repository: https://github.com/octocat/Hello-World.git
      ref: master
  - name: second
    git:
      repository: https://github.com/octocat/Hello-World.git
      ref: test
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: layout-team }
  projects: [{ name: ${ag} }]
  hosts: [jobs, sessions]
  engine: opencode
  workspaceDir: /workspace
  config: $(mock_config)
EOF
}

# _layout_session <name> <agent> <repository>
_layout_session() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: $1 }
spec:
  agentRef: { name: $2 }
  project: $2
  model: mock/mock-model
  repository: "$3"
EOF
}

_layout_field() { kctl -n "$STRESS_NS" get "$1" "$2" -o jsonpath="{$3}" 2>/dev/null || true; }

case_layout_01_sessions_and_jobs_of_one_repository() {
  local ag="stress-layout" pod a b job
  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "${ag}-job" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "${ag}-a" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "${ag}-b" "$STRESS_NS"
  _layout_setup "$ag" || return 1
  _layout_session "${ag}-a" "$ag" "hello" || return 1
  _layout_session "${ag}-b" "$ag" "" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  wait_agent_ready "$ag" 180 || return 1

  # Two repositories and none named: the session waits and says why.
  _layout_waits() {
    [[ "$(_layout_field agentsessions.kubeadp.io "${ag}-b" '.status.conditions[?(@.type=="ConfigValid")].reason')" == "RepositoryRequired" ]]
  }
  poll_until 90 2 "a session without a repository name waits" _layout_waits || return 1
  assert_eq "" "$(_layout_field agentsessions.kubeadp.io "${ag}-b" .status.workDir)" "a waiting session has no folder" || return 1
  kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io "${ag}-b" --type=merge \
    -p '{"spec":{"repository":"hello","baseBranch":"test"}}' >/dev/null || return 1

  _layout_running() {
    [[ "$(_layout_field agentsessions.kubeadp.io "${ag}-a" .status.phase)" == "Running" &&
      "$(_layout_field agentsessions.kubeadp.io "${ag}-b" .status.phase)" == "Running" ]]
  }
  poll_until 150 3 "both sessions run" _layout_running || return 1
  a="$(_layout_field agentsessions.kubeadp.io "${ag}-a" .status.id)"
  b="$(_layout_field agentsessions.kubeadp.io "${ag}-b" .status.id)"
  assert_eq "yes" "$([[ "$a" =~ ^[0-9a-f]{12}$ && "$b" =~ ^[0-9a-f]{12}$ && "$a" != "$b" ]] && echo yes)" "the sessions have ids of their own (${a}, ${b})" || return 1
  assert_eq "/workspace/${ag}/sessions/${a}" "$(_layout_field agentsessions.kubeadp.io "${ag}-a" .status.workDir)" "folder of the session" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-job }
spec:
  agentRef: { name: ${ag} }
  project: ${ag}
  repository: hello
  model: mock/mock-model
  description: "RUN: git branch --show-current; pwd"
EOF
  wait_job_phase "${ag}-job" "Completed" 240 || return 1
  job="$(_layout_field jobs.kubeadp.io "${ag}-job" .status.jobId)"

  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"
  local answer
  answer="$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- sh -c '
    P="/workspace/$1"; A="$P/sessions/$2"; B="$P/sessions/$3"; J="$P/jobs/$4"; C="$P/contexts/hello"
    POL="/tmp/session-policy-$5.json"
    is() { [ "$2" = "$3" ] || echo "WRONG:$1: $2, expected $3"; }
    [ -s "$POL" ] || echo "MISSING:$POL"
    # inside the sandbox of session A; its notices on stderr come before the output
    in_a() { /usr/local/bin/kubeadp-agent sandbox-exec --policy "$POL" -- sh -c "cd $A && $1" 2>&1; }
    is "branch of session A" "$(git -C "$A" branch --show-current)" "session/$2"
    is "branch of session B" "$(git -C "$B" branch --show-current)" "session/$3"
    is "branch of the job" "$(git -C "$J" branch --show-current)" "job/$4"
    is "start of session A" "$(git -C "$A" rev-parse HEAD)" "$(git -C "$C" rev-parse HEAD)"
    is "start of session B" "$(git -C "$B" rev-parse HEAD)" "$(git -C "$A" rev-parse origin/test)"
    is "old path" "$(git -C /workspace/projects/hello rev-parse HEAD)" "$(git -C "$C" rev-parse HEAD)"
    is "git in the sandbox" "$(in_a "git config user.name t && git config user.email t@localhost && git checkout -q master && echo own > own.txt && git add own.txt && git commit -qm own && git branch -m mine && git worktree add -q sub origin/test && git status --porcelain --untracked-files=no && echo done" | tail -n 1)" done
    git -C "$B" checkout -q master || echo "WRONG:session B cannot have master too"
    [ -e "$B/own.txt" ] && echo "LEAK:a commit of session A is in session B"
    own="$(git -C "$A" rev-parse mine)"
    git -C "$C" cat-file -e "$own" 2>/dev/null && echo "LEAK:a commit of session A is in the source"
    in_a "ls $B" | grep -q README && echo "LEAK:session A lists session B"
    in_a "ls $J" | grep -q README && echo "LEAK:session A lists the job"
    in_a "touch $C/x && echo written" | grep -q written && echo "LEAK:session A writes in contexts"
    echo CHECKED
  ' -- "$ag" "$a" "$b" "$job" "$(_layout_field agentsessions.kubeadp.io "${ag}-a" .status.sessionId)" 2>&1 || true)"
  assert_eq "CHECKED" "$answer" "folders, branches and isolation" || return 1

  # The Files page of the session: its own files, nothing outside of them.
  local files="/api/v1/namespaces/${STRESS_NS}/agentsessions/${ag}-a"
  rest_call admin GET "${files}/files"
  assert_http_status "200" "files of a session" || return 1
  assert_jq "$REST_BODY" 'map(.name) | index("own.txt") != null and index(".git") == null' "the files of the session are listed" || return 1
  rest_call admin GET "${files}/cat?path=own.txt"
  assert_http_status "200" "a file of a session" || return 1
  assert_contains "$REST_BODY" "own" "content of the file" || return 1
  local refused
  for refused in "../${b}/README" "/etc/passwd" ".git/config"; do
    rest_call admin GET "${files}/cat?path=${refused}"
    assert_http_status "400" "a session does not show ${refused}" || return 1
  done
  rest_call no-perm GET "${files}/files"
  assert_http_status "403" "files of a session without the right" || return 1

  # The folder goes with the session, and only that one.
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "${ag}-a" --wait=true --timeout=90s >/dev/null || return 1
  answer="$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- ls "/workspace/${ag}/sessions" 2>&1 || true)"
  assert_eq "$b" "$answer" "only the folder of the deleted session is gone" || return 1
}

# A session of 2026.12.1 has its folder in the status and keeps it.
case_layout_02_session_of_the_previous_release() {
  local ag="stress-layout-old" sess="stress-layout-old-s" pod
  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  _layout_setup "$ag" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  wait_agent_ready "$ag" 180 || return 1
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"
  kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- sh -c \
    'mkdir -p "/workspace/sessions/$1" && echo draft > "/workspace/sessions/$1/draft.txt"' -- "$sess" || return 1
  _layout_session "$sess" "$ag" "" || return 1
  kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io "$sess" --subresource=status --type=merge \
    -p "{\"status\":{\"workDir\":\"/workspace/sessions/${sess}\",\"id\":\"0123456789ab\",\"repository\":null,\"branch\":null}}" >/dev/null || return 1
  _layout_old_running() { [[ "$(_layout_field agentsessions.kubeadp.io "$sess" .status.phase)" == "Running" ]]; }
  poll_until 120 3 "the session runs" _layout_old_running || return 1
  assert_eq "/workspace/sessions/${sess}" "$(_layout_field agentsessions.kubeadp.io "$sess" .status.workDir)" "the folder stays" || return 1
  assert_eq "draft" "$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- cat "/workspace/sessions/${sess}/draft.txt")" "the files stay" || return 1
}
