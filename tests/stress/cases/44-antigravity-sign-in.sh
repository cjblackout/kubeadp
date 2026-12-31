#!/usr/bin/env bash
# The sign-in of an Antigravity agent in the file format of the real program
# (tokens nested under "token"). A stand-in replaces the program, so no
# made-up token reaches the provider.

# The file counts only beside an empty marker.
_AGYS_REL=".gemini/antigravity-cli/antigravity-oauth-token-unified"

_agys_file() {
  local expiry
  expiry="$(date -u -d "+$2 minutes" +%Y-%m-%dT%H:%M:%S.000000000Z)"
  printf '{"token":{"access_token":"%s","token_type":"Bearer","refresh_token":"%s","expiry":"%s","expires_in":3599},"auth_method":"consumer","unified":true,"id_token_email":"stress@example.org"}' \
    "${1:+stress-access-$1}" "${1:+stress-refresh}" "$expiry"
}

_agys_exec() { kctl -n "$STRESS_NS" exec "deploy/${AGYS_AGENT}-server" -c kubeadp-agent -- sh -c "$1" 2>/dev/null; }

_agys_write() {
  local b64
  b64="$(printf '%s' "$2" | base64 -w0)"
  _agys_exec "mkdir -p \$(dirname $1) && umask 077 && printf %s $b64 | base64 -d > $1.new && : > $1-session && mv $1.new $1"
}

_agys_session_file() { printf '%s/session-data/%s/antigravity/%s' "$AGYS_STATE" "$1" "$_AGYS_REL"; }

_agys_has() { [[ "$(_agys_exec "test -e $1-session && cat $1")" == "$2" ]]; }

_agys_gone() { _agys_exec "test ! -e $1 -a ! -e $1-session"; }

# The stand-in never leaves its start screen, so the phase does not become Running.
_agys_started() { [[ -n "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$1" -o jsonpath='{.status.pid}' 2>/dev/null)" ]]; }

_agys_sessions() {
  local s
  for s in "$@"; do
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<YAML || return 1
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${s}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: ${AGYS_AGENT} }
  project: ${AGYS_AGENT}
  model: gemini-stress
YAML
  done
  for s in "$@"; do
    poll_until 90 2 "session $s has a process" _agys_started "$s" || return 1
  done
}

# Agent <name> with the stand-in program; sets AGYS_AGENT, AGYS_HOME and AGYS_STATE.
_agys_agent() {
  AGYS_AGENT="$1"
  drop_other_agents "$AGYS_AGENT"
  ensure_team stress-agents
  cleanup_k8s agents.kubeadp.io "$AGYS_AGENT" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$AGYS_AGENT" "$STRESS_NS"
  cleanup_k8s configmap "${AGYS_AGENT}-standin" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<YAML || return 1
apiVersion: v1
kind: ConfigMap
metadata: { name: ${AGYS_AGENT}-standin, namespace: ${STRESS_NS} }
data:
  agy: |
    #!/bin/sh
    case "\$*" in
      *models*)
        if [ -s "\$HOME/${_AGYS_REL}" ]; then echo gemini-stress; exit 0; fi
        echo "Error: Please sign in to view available models. Launch the CLI without arguments to sign in."
        exit 1 ;;
      *--version*) echo 1.0.0; exit 0 ;;
      *--help*) echo "  --prompt-interactive  --remote-control  --conversation"; exit 0 ;;
      plugin*) exit 0 ;;
      *--input-format*) sleep 120; exit 0 ;;
    esac
    if [ -s "\$HOME/${_AGYS_REL}" ]; then echo ready; else printf '%s\\n' "Welcome to the Antigravity CLI. You are currently not signed in." "Select login method:" "> 1. Continue with Google" "  2. Use enterprise SSO" "navigate, enter select"; fi
    while :; do sleep 5; done
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata: { name: ${AGYS_AGENT}, namespace: ${STRESS_NS} }
spec: { displayName: ${AGYS_AGENT} }
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${AGYS_AGENT}, namespace: ${STRESS_NS} }
spec:
  engine: antigravity
  hosts: [jobs, sessions]
  teamRef: { name: stress-agents }
  projects: [{ name: ${AGYS_AGENT} }]
  workspaceDir: /workspace
  persistence: { sessions: { size: 256Mi }, workspace: { size: 1Gi } }
  podSpec:
    extraVolumes:
    - name: standin
      configMap: { name: ${AGYS_AGENT}-standin, defaultMode: 0755 }
    extraVolumeMounts:
    - { name: standin, mountPath: /usr/local/libexec/agy, subPath: agy, readOnly: true }
YAML
  wait_agent_ready "$AGYS_AGENT" 120 || return 1
  AGYS_HOME="$(_agys_exec 'echo $HOME')"
  AGYS_STATE="$(_agys_exec 'echo $AGENT_RUN_STATE_ROOT')"
  assert_ne "" "$AGYS_HOME" "the agent home is known" || return 1
  assert_ne "" "$AGYS_STATE" "the agent state root is known"
}

# A session and a job start with the sign-in of the agent; signing out on the agent takes it from both.
case_agysignin_01_start_and_sign_out() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local ag="stress-agys-a" job="stress-agys-job" v1 jobid jobfile sessfile
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "${ag}-s1" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  _agys_agent "$ag" || return 1
  v1="$(_agys_file 1 60)"
  _agys_write "${AGYS_HOME}/${_AGYS_REL}" "$v1" || return 1
  _agys_sessions "${ag}-s1" || return 1
  sessfile="$(_agys_session_file "${ag}-s1")"
  poll_until 30 2 "the session starts with the sign-in" _agys_has "$sessfile" "$v1" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<YAML || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${job}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: ${ag} }
  project: ${ag}
  model: gemini-stress
  description: hold
YAML
  wait_job_phase "$job" Running 120 || return 1
  jobid="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}')"
  assert_ne "" "$jobid" "the worker job id is recorded" || return 1
  jobfile="${AGYS_STATE}/job-data/${jobid}/home/${_AGYS_REL}"
  poll_until 30 2 "the job starts with the sign-in" _agys_has "$jobfile" "$v1" || return 1

  _agys_exec "rm ${AGYS_HOME}/${_AGYS_REL}" || return 1
  poll_until 30 2 "the session lost its copy" _agys_gone "$sessfile" || return 1
  poll_until 30 2 "the job lost its copy" _agys_gone "$jobfile"
}

# A sign-in on the agent reaches running sessions, a renewal in one reaches the agent and the others, an empty copy is refilled.
case_agysignin_02_running_sessions_follow() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local ag="stress-agys-b" v1 v2 one two
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "${ag}-s1" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "${ag}-s2" "$STRESS_NS"
  _agys_agent "$ag" || return 1
  _agys_sessions "${ag}-s1" "${ag}-s2" || return 1
  one="$(_agys_session_file "${ag}-s1")"
  two="$(_agys_session_file "${ag}-s2")"
  v1="$(_agys_file 1 60)"
  v2="$(_agys_file 2 90)"

  _agys_write "${AGYS_HOME}/${_AGYS_REL}" "$v1" || return 1
  poll_until 30 2 "the first running session gets the sign-in" _agys_has "$one" "$v1" || return 1
  poll_until 30 2 "the second running session gets the sign-in" _agys_has "$two" "$v1" || return 1

  _agys_write "$one" "$v2" || return 1
  poll_until 30 2 "the renewal reaches the agent" _agys_has "${AGYS_HOME}/${_AGYS_REL}" "$v2" || return 1
  poll_until 30 2 "the renewal reaches the other session" _agys_has "$two" "$v2" || return 1

  _agys_write "$two" "$(_agys_file "" 0)" || return 1
  poll_until 30 2 "the empty copy is refilled" _agys_has "$two" "$v2" || return 1
  _agys_has "${AGYS_HOME}/${_AGYS_REL}" "$v2" || {
    fail_case "the empty copy leaves the agent alone" "the sign-in of the agent changed" "$ag"
    return 1
  }
}

# A session without a sign-in says so, and starts again by itself once the agent is signed in.
case_agysignin_03_signed_out_session_is_reported() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local ag="stress-agys-c"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "${ag}-s1" "$STRESS_NS"
  _agys_agent "$ag" || return 1
  _agys_sessions "${ag}-s1" || return 1
  _agys_signed_out() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.conditions[?(@.type=="EngineSignedOut")].status}')" == "True" ]]
  }
  poll_until 150 3 "the session reports that the engine is signed out" _agys_signed_out || return 1
  local pid
  pid="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.pid}')"
  _agys_write "${AGYS_HOME}/${_AGYS_REL}" "$(_agys_file 1 60)" || return 1
  _agys_back() {
    local now
    now="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.pid}')"
    [[ -n "$now" && "$now" != "$pid" ]] && ! _agys_signed_out
  }
  poll_until 60 3 "the session started again with the sign-in" _agys_back
}

# No engine updates itself: the image switches it off and a job sees the same.
case_agysignin_04_engines_do_not_update_themselves() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local job="stress-no-update" names="DISABLE_AUTOUPDATER OPENCODE_DISABLE_AUTOUPDATE AGY_CLI_DISABLE_AUTO_UPDATE" n
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  require_agent_ready stress-worker || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<YAML || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${job}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: env | grep -cE "UPDATER?=1" > update-switches.txt'
YAML
  wait_job_phase "$job" Completed 180 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
  assert_contains "$REST_BODY" "+3" "the job sees all three switches" || return 1
  for n in $names; do
    assert_eq "1" "$(kctl -n "$STRESS_NS" exec deploy/stress-worker-server -c kubeadp-agent -- printenv "$n")" "$n on the agent" || return 1
  done
}
