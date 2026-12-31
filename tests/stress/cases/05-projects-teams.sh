#!/usr/bin/env bash
# Area E: Projects, Teams, Templates (teams of workers only)

# Project CR CRUD: create, read, update and delete
case_projects_01_project_crud() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io stress-proj-cr "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-cr
  namespace: ${STRESS_NS}
spec:
  displayName: Stress CR Project
EOF
  local name disp
  name="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o name 2>/dev/null || true)"
  assert_ne "" "$name" "the created Project exists" || return 1
  disp="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o jsonpath='{.spec.displayName}')"
  assert_eq "Stress CR Project" "$disp" "the Project carries its display name" || return 1
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-cr --type merge \
    -p '{"spec":{"displayName":"Stress CR Project v2"}}' >/dev/null
  disp="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o jsonpath='{.spec.displayName}')"
  assert_eq "Stress CR Project v2" "$disp" "the update is visible" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" delete projects.kubeadp.io stress-proj-cr --wait=true >/dev/null
    _proj_gone() {
      ! kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr >/dev/null 2>&1
    }
    poll_until 30 2 "the deleted Project is gone" _proj_gone || return 1
  fi
}

# Project REST API CRUD (/namespaces/{ns}/projects)
case_projects_05_project_rest_api() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io stress-proj-api "$STRESS_NS"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/projects" \
    '{"name":"stress-proj-api","spec":{"displayName":"Stress API Project","default":false}}'
  assert_http_in "200 201" "POST project" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/projects/stress-proj-api"
  assert_http_status "200" "GET project" || return 1
}

_check_agent_secret() {
  kctl -n "$STRESS_NS" get secret stress-orch-kubeadp >/dev/null 2>&1 \
    || kctl -n "$STRESS_NS" get secret stress-worker-kubeadp >/dev/null 2>&1
}

# Verify the per-Agent token Secret exists (each Agent has its own) and team listing
case_projects_02_team_peergroup_secret() {
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    ensure_team "stress-team"
    poll_until 30 2 "agent secret" _check_agent_secret || return 1
  fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
}

# The API token of one Agent is refused by another Agent of the same Team:
# every worker certifies only its own api-token, there is no shared team token.
case_projects_05_agent_token_not_shared_between_members() {
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    ensure_team "stress-team"
    poll_until 30 2 "agent secret" _check_agent_secret || return 1

    # Each Agent has its own distinct api-token; there is no shared team Secret.
    local worker_token orch_token
    worker_token=`kctl -n "$STRESS_NS" get secret stress-worker-kubeadp -o jsonpath='{.data.api-token}' 2>/dev/null | base64 -d 2>/dev/null || true`
    orch_token=`kctl -n "$STRESS_NS" get secret stress-orch-kubeadp -o jsonpath='{.data.api-token}' 2>/dev/null | base64 -d 2>/dev/null || true`
    [[ -n "$worker_token" && -n "$orch_token" ]] || { fail_case "per-Agent api-token present" "empty" "get secret <agent>-kubeadp"; return 1; }
    if [[ "$worker_token" == "$orch_token" ]]; then
      fail_case "per-Agent api-tokens distinct" "identical" "the two Agents share one token"
      return 1
    fi
    if kctl -n "$STRESS_NS" get secret kubeadp-group-stress-team >/dev/null 2>&1; then
      fail_case "no shared team Secret exists" "kubeadp-group-stress-team present" "get secret kubeadp-group-stress-team"
      return 1
    fi

    # Present the worker's token to a real Agent worker (the orchestrator) and
    # call its worker API directly: the orchestrator certifies only its own
    # token, so the worker's token must be refused.
    local orch_pod
    orch_pod=`kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-orch" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true`
    [[ -n "$orch_pod" ]] || { fail_case "stress-orch pod found" "empty" "get pod"; return 1; }
    local wrong_code port
    port="$(pod_port "$orch_pod")"
    wrong_code="$(kctl -n "$STRESS_NS" exec "$orch_pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:${port}/api/v1/info" -H "Authorization: Bearer ${worker_token}" 2>/dev/null || echo "000")"
    if [[ "$wrong_code" != "401" && "$wrong_code" != "403" ]]; then
      fail_case "another Agent's token refused on this Agent's worker" "got ${wrong_code}" "exec curl with foreign token"
      return 1
    fi
  fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
}

# Verify that the Agent templates are listed
case_projects_03_templates() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agenttemplates"
  assert_http_status "200" "GET agenttemplates" || return 1
}

# A team without an orchestrator is complete; a suspended member is reported as suspended, not as a fault
case_projects_04_teams_no_orchestrator() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s teams.kubeadp.io stress-no-orch-team "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-team-worker-only "$STRESS_NS"
  ensure_team "stress-no-orch-team"
  ensure_project "stress-team-worker-only"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-team-worker-only
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-team-worker-only
  workspaceDir: /workspace
  suspend: true
  teamRef:
    name: stress-no-orch-team
EOF
  _team_says_suspended() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
    [[ "$REST_STATUS" == "200" && "$REST_BODY" == *"All team members are suspended"* ]]
  }
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 60 2 "the team of one suspended worker says so" _team_says_suspended || return 1
    assert_not_contains "$REST_BODY" "NoOrchestrator" "A missing orchestrator is not a fault" || return 1
  fi
}

# Contexts of a Project are readable in the console: the project response carries
# each context's source (no secret values) and the content endpoint returns text,
# ConfigMap content and the redacted URL/Git source.
case_projects_06_project_contexts_readable() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io "stress-proj-ctx" "$STRESS_NS"
  cleanup_k8s configmaps "stress-ctx-cm" "$STRESS_NS"
  cleanup_k8s secrets "stress-ctx-secret" "$STRESS_NS"
  kctl -n "$STRESS_NS" create configmap stress-ctx-cm \
    --from-literal=a.md="# Stress Context" --from-literal=b.txt="plain body" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" create secret generic stress-ctx-secret \
    --from-literal=username=u --from-literal=password=p \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-ctx
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Context Project
  repos:
  - name: ctx-repo
    git:
      repository: "https://example.com/repo.git"
      secretRef:
        name: stress-ctx-secret
  contexts:
  - name: ctx-text
    type: Text
    text: "Stress context body"
  - name: ctx-cm
    type: ConfigMap
    configMap:
      name: stress-ctx-cm
  - name: ctx-url
    type: URL
    url:
      source: "https://example.com/doc.md?api_key=pass-in-query"
  - name: ctx-git
    type: Git
    mountPath: ctx-repo
    git:
      repository: "https://example.com/repo.git"
      secretRef:
        name: stress-ctx-secret
  skills:
  - name: ctx-skill
    git:
      repository: "https://example.com/org/skills.git"
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    # The Git context is resolved: a repository under spec.repos reads its host with its Secret.
    _proj_ctx_valid() {
      [[ "$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-ctx -o jsonpath='{.status.conditions[?(@.type=="Valid")].status}' 2>/dev/null)" == "True" ]]
    }
    poll_until 30 2 "the Project with the Git context is valid" _proj_ctx_valid || return 1
    local base="/api/v1/namespaces/${STRESS_NS}/projects/stress-proj-ctx"
    rest_call admin GET "${base}/contexts/ctx-text"
    assert_http_in "200" "text context content" || return 1
    assert_contains "$REST_BODY" "Stress context body" "text context body returned" || return 1
    rest_call admin GET "${base}/contexts/ctx-cm"
    assert_http_in "200" "configmap context content" || return 1
    assert_contains "$REST_BODY" "a.md" "configmap file list" || return 1
    rest_call admin GET "${base}/contexts/ctx-url"
    assert_http_in "200" "url context source" || return 1
    assert_not_contains "$REST_BODY" "pass-in-query" "query values redacted" || return 1
    assert_contains "$REST_BODY" "example.com/doc.md" "url source host kept" || return 1
    rest_call admin GET "${base}/contexts/ctx-git"
    assert_http_in "200" "git context source" || return 1
    assert_contains "$REST_BODY" "https://example.com/repo.git" "git repository returned" || return 1
    rest_call admin GET "${base}/contexts/ctx-skill"
    assert_http_in "200" "skill context source" || return 1
    assert_contains "$REST_BODY" "https://example.com/org/skills.git" "skill repository returned" || return 1
    rest_call admin GET "${base}/contexts/nope"
    assert_http_in "404" "unknown context" || return 1
    # An address with user information is refused in every place that takes one.
    local patch
    for patch in \
      '{"contexts":[{"name":"x","type":"URL","url":{"source":"https://user:pass@example.com/doc.md"}}]}' \
      '{"contexts":[{"name":"x","type":"Git","mountPath":"x","git":{"repository":"https://user:pass@example.com/repo.git"}}]}' \
      '{"skills":[{"name":"x","git":{"repository":"https://user:pass@example.com/skills.git"}}]}'; do
      rest_call admin PATCH "/api/v1/namespaces/${STRESS_NS}/projects/stress-proj-ctx" "{\"spec\":${patch}}"
      assert_http_status "422" "credentials in an address: ${patch}" || return 1
    done
  fi
}

# A URL context of a Project lands in the worktree of the jobs of its Agents,
# written as the first commit and therefore not part of the job diff.
case_projects_07_project_url_context_in_worktree() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-proj-url "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-agent-url "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io stress-proj-url "$STRESS_NS"
  ensure_team "stress-agents"
  ensure_mock_llm || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-url
  namespace: ${STRESS_NS}
spec:
  displayName: Stress URL Project
  contexts:
  - name: models
    type: URL
    url:
      source: http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1/models
    mountPath: models.json
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-url
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-proj-url
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: $(mock_config)
EOF
  wait_agent_ready "stress-agent-url" 180 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-proj-url
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-agent-url
  project: stress-proj-url
  model: mock/mock-model
  description: "read the project context"
EOF
  wait_job_phase "stress-job-proj-url" "Completed" 120 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-proj-url/cat?path=models.json"
    assert_http_status "200" "read models.json" || return 1
    assert_contains "$REST_BODY" "mock" "the downloaded file is in the worktree" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-proj-url/diff"
    assert_http_in "200 204" "GET diff" || return 1
    assert_not_contains "$REST_BODY" "mock" "the context is not a change of the job" || return 1
  fi
}

# The Valid condition of a Project: a Git context is valid only when a repository under
# spec.repos reads its host with its Secret, or when the context has no secretRef; a sync
# of a context is flagged with its own reason.
case_projects_09_project_git_context_validity() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io stress-proj-gitval "$STRESS_NS"
  cleanup_k8s secrets "stress-git-secret" "$STRESS_NS"
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  kctl -n "$STRESS_NS" create secret generic stress-git-secret \
    --from-literal=username=u --from-literal=password=p \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-gitval
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Git Project
  contexts:
  - name: ctx-git
    type: Git
    mountPath: docs
    git:
      repository: "https://example.com/team/docs.git"
      secretRef:
        name: stress-git-secret
EOF
  _gitval_reason() {
    kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-gitval \
      -o jsonpath='{.status.conditions[?(@.type=="Valid")].reason}' 2>/dev/null > ${TMPDIR:-/tmp}/gitval-reason
  }
  _gitval_message() {
    kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-gitval \
      -o jsonpath='{.status.conditions[?(@.type=="Valid")].message}' 2>/dev/null > ${TMPDIR:-/tmp}/gitval-message
  }
  _reason_is() { _gitval_reason; [[ "$(cat ${TMPDIR:-/tmp}/gitval-reason)" == "$1" ]]; }
  # No repositories: the Secret of the context is unresolved.
  poll_until 30 2 "the Project is invalid without repositories" _reason_is "GitSecretUnresolved" || return 1
  _gitval_message
  assert_contains "$(cat ${TMPDIR:-/tmp}/gitval-message)" "add the repository to spec.repos of the Project, or remove the secretRef" "the message names the remedy" || return 1
  assert_contains "$(cat ${TMPDIR:-/tmp}/gitval-message)" "ctx-git" "the message names the context" || return 1
  # A repository under spec.repos reads the host with the Secret: valid.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-gitval --type merge \
    -p '{"spec":{"repos":[{"name":"docs","git":{"repository":"https://example.com/team/docs.git","secretRef":{"name":"stress-git-secret"}}}]}}' >/dev/null
  poll_until 30 2 "the Project is valid with a matching repository" _reason_is "Valid" || return 1
  # The repository reads another host: the Secret is unresolved again.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-gitval --type merge \
    -p '{"spec":{"repos":[{"name":"docs","git":{"repository":"https://other.example.com/team/docs.git","secretRef":{"name":"stress-git-secret"}}}]}}' >/dev/null
  poll_until 30 2 "the Project is invalid for a repository of another host" _reason_is "GitSecretUnresolved" || return 1
  # The repository uses another Secret: the Secret is unresolved.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-gitval --type merge \
    -p '{"spec":{"repos":[{"name":"docs","git":{"repository":"https://example.com/team/docs.git","secretRef":{"name":"stress-other-secret"}}}]}}' >/dev/null
  poll_until 30 2 "the Project is invalid for another Secret" _reason_is "GitSecretUnresolved" || return 1
  # No secretRef: valid again.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-gitval --type merge \
    -p '{"spec":{"contexts":[{"name":"ctx-git","type":"Git","mountPath":"docs","git":{"repository":"https://example.com/team/docs.git"}}]}}' >/dev/null
  poll_until 30 2 "the Project is valid without a secretRef" _reason_is "Valid" || return 1
  # A sync of a context is not honoured: flagged with its own reason.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-gitval --type merge \
    -p '{"spec":{"contexts":[{"name":"ctx-git","type":"Git","mountPath":"docs","git":{"repository":"https://example.com/team/docs.git","sync":{"enabled":true}}}]}}' >/dev/null
  poll_until 30 2 "the sync of a context is flagged" _reason_is "GitSyncIgnored" || return 1
}

# A run of an Agent with a Project whose Git context has an unresolvable Secret
# fails, and the error names spec.repos of the Project as the remedy.
case_projects_10_project_git_context_run_error() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-proj-git "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-agent-git "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io stress-proj-gitrun "$STRESS_NS"
  cleanup_k8s secrets "stress-gitrun-secret" "$STRESS_NS"
  ensure_team "stress-agents"
  ensure_mock_llm || return 1
  kctl -n "$STRESS_NS" create secret generic stress-gitrun-secret \
    --from-literal=username=u --from-literal=password=p \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  mock_config > ${TMPDIR:-/tmp}/gitrun-config
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-gitrun
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Git Run Project
  contexts:
  - name: ctx-git
    type: Git
    mountPath: docs
    git:
      repository: "https://example.com/team/docs.git"
      secretRef:
        name: stress-gitrun-secret
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-git
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-proj-gitrun
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: $(cat ${TMPDIR:-/tmp}/gitrun-config)
EOF
  wait_agent_ready "stress-agent-git" 180 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-proj-git
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-agent-git
  project: stress-proj-gitrun
  model: mock/mock-model
  description: "read the project context"
EOF
  wait_job_phase "stress-job-proj-git" "Failed" 120 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local reason msg
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-proj-git -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')"
    assert_eq "ContextError" "$reason" "the job fails with a context error" || return 1
    msg="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-proj-git -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    assert_contains "$msg" "Secret \"stress-gitrun-secret\"" "the error names the Secret" || return 1
    assert_contains "$msg" "add the repository to spec.repos of the Project, or remove the secretRef" "the error names spec.repos of the Project" || return 1
  fi
}

# MCP servers of a Project: the CRD validation of the list is enforced
# (name pattern, required package, unique names).
case_projects_08_project_mcp_validation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  crd_expect_reject "Project mcpServers entry with an invalid name" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-bad-mcp
  namespace: ${STRESS_NS}
spec:
  displayName: Bad MCP
  mcpServers:
  - name: \"bad name!\"
    package: server-fs
 "
  crd_expect_reject "Project mcpServers entry without a package" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-bad-mcp2
  namespace: ${STRESS_NS}
spec:
  displayName: Bad MCP
  mcpServers:
  - name: fs
 "
  crd_expect_reject "Project mcpServers with a duplicated name" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-bad-mcp3
  namespace: ${STRESS_NS}
spec:
  displayName: Bad MCP
  mcpServers:
  - name: fs
    package: server-fs
  - name: fs
    package: other-fs
 "
}

