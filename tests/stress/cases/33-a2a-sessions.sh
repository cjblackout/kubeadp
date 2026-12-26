#!/usr/bin/env bash
# Area: Live A2A messaging between sessions (same-engine and cross-engine pairs)
# and between jobs and sessions, including policy allow/deny/remove transitions.
#
# Coverage note:
#   - 06-sessions-a2a.sh (cases 09-11) checks only agent-card reachability and
#     that unauthenticated / unbound-mesh POST /message:send is refused.
#   - 29-a2a-messages.sh checks only auth rejection on POST /api/v1/a2a/v1/messages.
#   - 23-a2a-policies.sh checks only the GET /a2a/can-message oracle.
#   - Nothing previously proved end-to-end session-to-session or job-to-session
#     delivery, reply, framing, task-state lookup, or live policy enforcement.
#
# Every engine stand-in uses node only (the plain kubeadp-agent image has no python).
# Stand-ins are mounted at the engine binary paths the same way 19-hindsight-bank.sh
# mounts them for cases 15b and 15c.

A2A_STANDINS_CM="stress-a2a-sess-standins"
A2A_TEAM_A="stress-a2a-team-a"
A2A_TEAM_B="stress-a2a-team-b"
A2A_PROJECT="stress-a2a-proj"

# Ensure the ConfigMap holding node-only stand-ins for Claude Code and Antigravity
# that drive the per-agent Unix delivery socket (KUBEADP_A2A_LOCAL_SOCKET) and
# invoke `kubeadp-agent a2a-hook` so incoming messages are drained and framed.
_ensure_a2a_session_standins() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${A2A_STANDINS_CM}
  namespace: ${STRESS_NS}
data:
  claude-code: |
    #!/bin/sh
    exec node -e "(() => { \$(tail -n +4 "\$0")
    })()" -- "\$@"
    const fs = require("fs");
    const net = require("net");
    const { execSync } = require("child_process");
    if (process.argv[1] === "auth") {
      console.log('{"loggedIn": true}');
      process.exit(0);
    }
    // As a job the program gets its task on stdin and reports one result.
    if (process.argv.includes("-p")) {
      require("readline").createInterface({ input: process.stdin }).once("line", (line) => {
        const seconds = Number((line.match(/sleep (\d+)/) || [])[1] || 0);
        setTimeout(() => {
          console.log(JSON.stringify({ type: "result", subtype: "success", is_error: false, result: "ok", session_id: "stress" }));
          process.exit(0);
        }, seconds * 1000);
      });
      return;
    }
    const logFile = (process.env.HOME || "/tmp") + "/a2a-standin.log";
    const record = (obj) => fs.appendFileSync(logFile, JSON.stringify(obj) + "\n");
    const sockPath = process.env.KUBEADP_A2A_LOCAL_SOCKET || "";
    const sockCall = (req) => new Promise((resolve, reject) => {
      if (!sockPath) return reject(new Error("missing KUBEADP_A2A_LOCAL_SOCKET"));
      const client = net.createConnection(sockPath, () => {
        client.write(JSON.stringify(req) + "\n");
      });
      let buf = "";
      client.on("data", (d) => {
        buf += d.toString("utf8");
        const nl = buf.indexOf("\n");
        if (nl >= 0) {
          client.end();
          try { resolve(JSON.parse(buf.slice(0, nl))); } catch (e) { reject(e); }
        }
      });
      client.on("error", reject);
    });
    const runHook = (event, payload) => {
      const cfg = JSON.parse(fs.readFileSync((process.env.HOME || "") + "/.claude/settings.json", "utf8"));
      const hooks = cfg.hooks || {};
      const all = (hooks[event] || []).flatMap((e) => e.hooks || [e]);
      const mine = all.find((h) => (h.command || "").includes("a2a-hook"));
      if (!mine) return "";
      return execSync(mine.command, { input: JSON.stringify({ hook_event_name: event, ...payload }), encoding: "utf8" });
    };
    // The program writes this file once it is past its start screens.
    const at = process.argv.findIndex((a) => a === "--session-id" || a === "--resume");
    const sessions = (process.env.HOME || "/tmp") + "/.claude/sessions";
    fs.mkdirSync(sessions, { recursive: true });
    fs.writeFileSync(sessions + "/" + process.pid + ".json", JSON.stringify({ pid: process.pid, sessionId: process.argv[at + 1], status: "idle" }));
    console.log("standin-claude: ready");
    require("readline").createInterface({ input: process.stdin }).on("line", async (line) => {
      const text = line.replace(/\x1b\[20[01]~/g, "").replace(/\r/g, "").trim();
      if (!text) return;
      if (text.startsWith("A2A_SEND:")) {
        try {
          const payload = JSON.parse(text.slice("A2A_SEND:".length));
          const res = await sockCall({ method: "send", target: payload.target, text: payload.text });
          record({ op: "send", target: payload.target, text: payload.text, res });
        } catch (err) {
          record({ op: "send", error: String(err) });
        }
      } else if (text.startsWith("A2A_REPLY:")) {
        try {
          const payload = JSON.parse(text.slice("A2A_REPLY:".length));
          const res = await sockCall({ method: "reply", message_id: payload.message_id, text: payload.text });
          record({ op: "reply", message_id: payload.message_id, text: payload.text, res });
        } catch (err) {
          record({ op: "reply", error: String(err) });
        }
      } else if (text === "A2A_DRAIN") {
        const out = runHook("UserPromptSubmit", { prompt: "poll" });
        record({ op: "drain", out });
      }
      console.log("standin-claude: ok");
    });
  antigravity: |
    #!/bin/sh
    exec node -e "(() => { \$(tail -n +4 "\$0")
    })()" -- "\$@"
    const fs = require("fs");
    const net = require("net");
    const path = require("path");
    const { execFileSync } = require("child_process");
    if (/^[a-z]/.test(process.argv[1] || "")) process.exit(1);
    // kubeadp starts a session interactively when the help names this option.
    if (process.argv.includes("--help")) {
      console.log("--conversation <id>");
      process.exit(0);
    }
    // As a job the program gets its task on stdin and reports one result.
    if (process.argv.includes("--print")) {
      require("readline").createInterface({ input: process.stdin }).once("line", (line) => {
        const seconds = Number((line.match(/sleep (\d+)/) || [])[1] || 0);
        setTimeout(() => {
          console.log(JSON.stringify({ event: "result", result: { conversation_id: "stress", status: "SUCCESS", response: "ok" } }));
          process.exit(0);
        }, seconds * 1000);
      });
      return;
    }
    const logFile = (process.env.HOME || "/tmp") + "/a2a-standin.log";
    const record = (obj) => fs.appendFileSync(logFile, JSON.stringify(obj) + "\n");
    const sockPath = process.env.KUBEADP_A2A_LOCAL_SOCKET || "";
    const sockCall = (req) => new Promise((resolve, reject) => {
      if (!sockPath) return reject(new Error("missing KUBEADP_A2A_LOCAL_SOCKET"));
      const client = net.createConnection(sockPath, () => {
        client.write(JSON.stringify(req) + "\n");
      });
      let buf = "";
      client.on("data", (d) => {
        buf += d.toString("utf8");
        const nl = buf.indexOf("\n");
        if (nl >= 0) {
          client.end();
          try { resolve(JSON.parse(buf.slice(0, nl))); } catch (e) { reject(e); }
        }
      });
      client.on("error", reject);
    });
    const conversationId = "stress-a2a-" + process.pid;
    const transcriptPath = path.join(process.env.HOME || "/tmp", ".gemini/antigravity-cli/brain", conversationId, ".system_generated/logs/transcript.jsonl");
    fs.mkdirSync(path.dirname(transcriptPath), { recursive: true });
    const runHook = (event) => execFileSync("kubeadp-agent", ["a2a-hook", event], { input: JSON.stringify({ conversationId, transcriptPath }), encoding: "utf8" });
    console.log("standin-antigravity: ready");
    require("readline").createInterface({ input: process.stdin }).on("line", async (line) => {
      const text = line.replace(/\x1b\[20[01]~/g, "").replace(/\r/g, "").trim();
      if (!text) return;
      if (text.startsWith("A2A_SEND:")) {
        try {
          const payload = JSON.parse(text.slice("A2A_SEND:".length));
          const res = await sockCall({ method: "send", target: payload.target, text: payload.text });
          record({ op: "send", target: payload.target, text: payload.text, res });
        } catch (err) {
          record({ op: "send", error: String(err) });
        }
      } else if (text.startsWith("A2A_REPLY:")) {
        try {
          const payload = JSON.parse(text.slice("A2A_REPLY:".length));
          const res = await sockCall({ method: "reply", message_id: payload.message_id, text: payload.text });
          record({ op: "reply", message_id: payload.message_id, text: payload.text, res });
        } catch (err) {
          record({ op: "reply", error: String(err) });
        }
      } else if (text === "A2A_DRAIN") {
        const out = runHook("pre-invocation");
        record({ op: "drain", out });
      }
      console.log("standin-antigravity: ok");
    });
EOF
}

_a2a_standin_mount_for() {
  local eng="$1"
  case "$eng" in
    claude-code) printf '/usr/local/bin/claude' ;;
    antigravity) printf '/usr/local/libexec/agy' ;;
    *) printf '' ;;
  esac
}

_a2a_ensure_orch() {
  local name="$1" eng="$2" team="$3"
  local mount_path
  mount_path="$(_a2a_standin_mount_for "$eng")"
  ensure_team "$team"
  ensure_project "$A2A_PROJECT"
  local standin_vol="" standin_mount=""
  if [[ -n "$mount_path" ]]; then
    _ensure_a2a_session_standins || return 1
    standin_vol="
    extraVolumes:
    - name: standins
      configMap:
        name: ${A2A_STANDINS_CM}
        defaultMode: 0755"
    standin_mount="
    extraVolumeMounts:
    - name: standins
      mountPath: ${mount_path}
      subPath: ${eng}
      readOnly: true"
  fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  engine: ${eng}
  projects:
  - name: ${A2A_PROJECT}
  teamRef:
    name: ${team}
  workspaceDir: /workspace
  config: $(mock_config)
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}${standin_vol}${standin_mount}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$name" 120
}

_a2a_create_session() {
  local sess="$1" agent="$2"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${agent}
  project: ${A2A_PROJECT}
  model: mock/mock-model
EOF
  _a2a_sess_running() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 120 2 "session ${sess} phase Running" _a2a_sess_running
}

# Send a command through the orchestrator session message API (retrying while 503 warming up).
_a2a_send_session_prompt() {
  local sess="$1" text="$2"
  local body
  body="$(jq -cn --arg t "$text" '{text: $t}')"
  _a2a_post_ok() {
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "$body"
    [[ "$REST_STATUS" == "200" || "$REST_STATUS" == "202" ]]
  }
  poll_until 90 3 "session ${sess} accepts message" _a2a_post_ok
}

# Run a node snippet inside an agent pod against the orchestrator/worker A2A
# delivery socket (when present) to send a message, drain, or read task state.
_a2a_exec_sock_send() {
  local agent="$1" to_agent="$2" to_kind="$3" to_name="$4" msg_id="$5" text="$6" from_kind="$7" from_name="$8"
  local pod token
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "pod for agent ${agent}" "empty" "get pod"; return 1; }
  token="$(kctl -n "$STRESS_NS" exec "$pod" -- cat /var/run/secrets/kubeadp/mesh/token 2>/dev/null || true)"
  [[ -n "$token" ]] || { fail_case "projected mesh token in ${agent}" "empty" "read mesh token"; return 1; }
  local payload out
  payload="$(jq -cn \
    --arg id "$msg_id" \
    --arg fk "$from_kind" --arg fn "$from_name" \
    --arg ns "$STRESS_NS" --arg ta "$to_agent" --arg tk "$to_kind" --arg tn "$to_name" \
    --arg text "$text" \
    '{messageId:$id,from:{kind:$fk,name:$fn},to:{namespace:$ns,agent:$ta,kind:$tk,name:$tn},text:$text}')"
  out="$(curl -sS -w '\n%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$payload" 2>/dev/null || true)"
  A2A_STATUS="${out##*$'\n'}"
  A2A_BODY="${out%$'\n'*}"
}

# Query the receiving orchestrator/worker A2A GET /tasks/<id> endpoint directly
# inside its pod using the agent's own bearer token.
_a2a_get_task_state() {
  local agent="$1" task_id="$2"
  local pod secret_name api_token
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "pod for agent ${agent}" "empty" "get pod"; return 1; }
  secret_name="$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o jsonpath='{.status.kubeadpSecretName}' 2>/dev/null || true)"
  [[ -n "$secret_name" ]] || secret_name="${agent}-kubeadp"
  api_token="$(kctl -n "$STRESS_NS" get secret "$secret_name" -o jsonpath='{.data.api-token}' 2>/dev/null | base64 -d 2>/dev/null || true)"
  [[ -n "$api_token" ]] || { fail_case "api-token for ${agent}" "empty" "read agent secret"; return 1; }
  local out
  out="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -sS -w '\n%{http_code}' \
    -H "Authorization: Bearer ${api_token}" \
    "http://127.0.0.1:8002/tasks/${task_id}" 2>/dev/null || true)"
  A2A_TASK_STATUS="${out##*$'\n'}"
  A2A_TASK_BODY="${out%$'\n'*}"
}

# Check the receiver pod's stand-in log contains the framed A2A header and
# message marker exactly once (never as bare user text).
_a2a_check_received_once_framed() {
  local agent="$1" sender_name="$2" marker="$3"
  local pod log_text count
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || return 1
  log_text="$(kctl -n "$STRESS_NS" exec "$pod" -- sh -c 'find /data /home/agent /run/kubeadp-agent -name a2a-standin.log -exec cat {} + 2>/dev/null || true' 2>/dev/null || true)"
  [[ "$log_text" == *"--- A2A INCOMING MESSAGE"* ]] || return 1
  [[ "$log_text" == *"$sender_name"* ]] || return 1
  # The line shown to the user repeats the text; count the framed content only.
  count="$(printf '%s\n' "$log_text" | grep -o "n${marker}" | wc -l | tr -d ' ')"
  [[ "$count" == "1" ]]
}

# Core pair runner: same-team send A->B, verify B receives framed exactly once,
# B replies to A, A receives reply framed, A reads B's task state.
_run_session_pair_a2a() {
  local eng_a="$1" eng_b="$2" slug="$3"
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local orch_a="stress-a2a-oa-${slug}" orch_b="stress-a2a-ob-${slug}"
  local sess_a="stress-a2a-sa-${slug}" sess_b="stress-a2a-sb-${slug}"
  local marker="a2a-${slug}-ping-${RANDOM}" reply_marker="a2a-${slug}-pong-${RANDOM}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess_a" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_b" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch_a" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch_b" "$STRESS_NS"

  _a2a_ensure_orch "$orch_a" "$eng_a" "$A2A_TEAM_A" || return 1
  _a2a_ensure_orch "$orch_b" "$eng_b" "$A2A_TEAM_A" || return 1
  _a2a_create_session "$sess_a" "$orch_a" || return 1
  _a2a_create_session "$sess_b" "$orch_b" || return 1

  # Session A sends a message to session B through the server relay.
  _a2a_exec_sock_send "$orch_a" "$orch_b" "session" "$sess_b" "msg-${marker}" "$marker" "session" "$sess_a" || return 1
  assert_eq "200" "$A2A_STATUS" "same-team ${eng_a}->${eng_b} send accepted (${A2A_BODY})" || return 1
  assert_jq "$A2A_BODY" '.delivered == true' "same-team send reports delivered=true" || return 1

  # Idempotent resend with same messageId must not deliver a second copy.
  _a2a_exec_sock_send "$orch_a" "$orch_b" "session" "$sess_b" "msg-${marker}" "$marker" "session" "$sess_a" || return 1

  # Trigger drain on B (for stand-ins) and verify framed delivery exactly once.
  if [[ -n "$(_a2a_standin_mount_for "$eng_b")" ]]; then
    _a2a_send_session_prompt "$sess_b" "A2A_DRAIN" || return 1
    poll_until 60 2 "session ${sess_b} received framed message from ${sess_a} once" \
      _a2a_check_received_once_framed "$orch_b" "$sess_a" "$marker" || return 1
  fi

  # Session B replies to session A.
  _a2a_exec_sock_send "$orch_b" "$orch_a" "session" "$sess_a" "msg-${reply_marker}" "$reply_marker" "session" "$sess_b" || return 1
  assert_eq "200" "$A2A_STATUS" "reply ${eng_b}->${eng_a} accepted (${A2A_BODY})" || return 1
  assert_jq "$A2A_BODY" '.delivered == true' "reply reports delivered=true" || return 1

  if [[ -n "$(_a2a_standin_mount_for "$eng_a")" ]]; then
    _a2a_send_session_prompt "$sess_a" "A2A_DRAIN" || return 1
    poll_until 60 2 "session ${sess_a} received framed reply from ${sess_b} once" \
      _a2a_check_received_once_framed "$orch_a" "$sess_b" "$reply_marker" || return 1
  fi

  # Read task state of B.
  _a2a_get_task_state "$orch_b" "$sess_b" || return 1
  assert_eq "200" "$A2A_TASK_STATUS" "GET /tasks/${sess_b} on ${orch_b} returns 200" || return 1
  assert_jq "$A2A_TASK_BODY" '.status.state != null and .status.state != ""' "task state is populated" || return 1
}

# Same-engine A2A session pair: OpenCode to OpenCode (red if relay, framing, or task lookup breaks).
case_a2asess_01_opencode_to_opencode() {
  _run_session_pair_a2a opencode opencode oc-oc
}

# Same-engine A2A session pair: Claude Code to Claude Code (red if hook drain, framing, or dedup breaks).
case_a2asess_02_claude_to_claude() {
  _run_session_pair_a2a claude-code claude-code cc-cc
}

# Same-engine A2A session pair: Antigravity to Antigravity (red if Antigravity hook drain or framing breaks).
case_a2asess_03_antigravity_to_antigravity() {
  _run_session_pair_a2a antigravity antigravity ag-ag
}

# Mixed-engine A2A session pair: Claude Code to OpenCode (red if engine boundary breaks delivery/reply).
case_a2asess_04_claude_to_opencode() {
  _run_session_pair_a2a claude-code opencode cc-oc
}

# Mixed-engine A2A session pair: OpenCode to Claude Code (red if engine boundary breaks delivery/reply).
case_a2asess_05_opencode_to_claude() {
  _run_session_pair_a2a opencode claude-code oc-cc
}

# Mixed-engine A2A session pair: Antigravity to Claude Code (red if engine boundary breaks delivery/reply).
case_a2asess_06_antigravity_to_claude() {
  _run_session_pair_a2a antigravity claude-code ag-cc
}

# Mixed-engine A2A session pair: Claude Code to Antigravity (red if engine boundary breaks delivery/reply).
case_a2asess_07_claude_to_antigravity() {
  _run_session_pair_a2a claude-code antigravity cc-ag
}

# Cross-team session messaging is refused without a rule, allowed after adding
# an A2APolicy Allow rule, and refused again after removing the rule.
# Red if policy compilation, cache invalidation, or deny enforcement breaks.
case_a2asess_08_cross_team_policy_toggle() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local orch_a="stress-a2a-xt-a" orch_b="stress-a2a-xt-b"
  local sess_a="stress-a2a-xts-a" sess_b="stress-a2a-xts-b"
  local pol="stress-a2a-xt-allow"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '/api/v1/namespaces/${STRESS_NS}/a2apolicies/${pol}' >/dev/null 2>&1 || true"
  cleanup_k8s agentsessions.kubeadp.io "$sess_a" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_b" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch_a" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch_b" "$STRESS_NS"

  _a2a_ensure_orch "$orch_a" claude-code "$A2A_TEAM_A" || return 1
  _a2a_ensure_orch "$orch_b" antigravity "$A2A_TEAM_B" || return 1
  _a2a_create_session "$sess_a" "$orch_a" || return 1
  _a2a_create_session "$sess_b" "$orch_b" || return 1

  # 1. Cross-team send is refused without a rule.
  _a2a_exec_sock_send "$orch_a" "$orch_b" "session" "$sess_b" "xt-deny-1" "should-fail-1" "session" "$sess_a" || return 1
  assert_eq "403" "$A2A_STATUS" "cross-team send without rule is refused (${A2A_BODY})" || return 1
  assert_contains "$A2A_BODY" "policy_denied" "refusal reports policy_denied" || return 1

  # 2. Add Allow rule and verify delivery succeeds.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/a2apolicies" \
    "{\"name\":\"${pol}\",\"spec\":{\"rules\":[{\"name\":\"allow-xt\",\"effect\":\"Allow\",\"actions\":[\"send\",\"reply\"],\"from\":{\"agent\":\"${orch_a}\"},\"to\":{\"agent\":\"${orch_b}\"}}]}}"
  assert_http_status "201" "create cross-team allow policy" || return 1

  _xt_allowed() {
    _a2a_exec_sock_send "$orch_a" "$orch_b" "session" "$sess_b" "xt-allow-${RANDOM}" "allowed-ping" "session" "$sess_a" || return 1
    [[ "$A2A_STATUS" == "200" ]]
  }
  poll_until 60 2 "cross-team send allowed after policy added" _xt_allowed || return 1

  # 3. Remove Allow rule and verify delivery is refused again.
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/a2apolicies/${pol}"
  assert_http_status "204" "delete cross-team allow policy" || return 1

  _xt_denied() {
    _a2a_exec_sock_send "$orch_a" "$orch_b" "session" "$sess_b" "xt-deny-2-${RANDOM}" "should-fail-2" "session" "$sess_a" || return 1
    [[ "$A2A_STATUS" == "403" && "$A2A_BODY" == *"policy_denied"* ]]
  }
  poll_until 60 2 "cross-team send refused again after policy removed" _xt_denied || return 1
}

# Job-to-session and session-to-job messaging within the same team works and
# task state is readable on both sides.
# Red if worker/orchestrator delivery endpoint or principal kind check breaks.
case_a2asess_09_job_and_session_roundtrip() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local worker="stress-a2a-job-w" orch="stress-a2a-job-o"
  local sess="stress-a2a-js-sess" job="stress-a2a-js-job"
  local marker="a2a-js-${RANDOM}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$worker" "$STRESS_NS"

  ensure_mock_llm || return 1
  ensure_worker_agent "$worker" opencode "/workspace" "$A2A_TEAM_A" || return 1
  _a2a_ensure_orch "$orch" claude-code "$A2A_TEAM_A" || return 1
  _a2a_create_session "$sess" "$orch" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${worker}
  project: ${worker}
  model: mock/mock-model
  description: 'RUN: echo "alive" && tail -f /dev/null'
EOF
  wait_job_phase "$job" "Running" 120 || return 1
  local job_id
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null || true)"
  [[ -n "$job_id" ]] || { fail_case "job has status.jobId" "(empty)" "get jobId"; return 1; }

  # Job -> Session
  _a2a_exec_sock_send "$worker" "$orch" "session" "$sess" "js-${marker}" "$marker" "job" "$job" || return 1
  assert_eq "200" "$A2A_STATUS" "job->session send accepted (${A2A_BODY})" || return 1
  assert_jq "$A2A_BODY" '.delivered == true' "job->session reports delivered=true" || return 1

  _a2a_send_session_prompt "$sess" "A2A_DRAIN" || return 1
  poll_until 60 2 "session received framed message from job once" \
    _a2a_check_received_once_framed "$orch" "$job_id" "$marker" || return 1

  # Session -> Job
  _a2a_exec_sock_send "$orch" "$worker" "job" "$job" "sj-${marker}" "reply-${marker}" "session" "$sess" || return 1
  assert_eq "200" "$A2A_STATUS" "session->job send accepted (${A2A_BODY})" || return 1
  assert_jq "$A2A_BODY" '.delivered == true' "session->job reports delivered=true" || return 1

  _a2a_get_task_state "$worker" "$job_id" || return 1
  assert_eq "200" "$A2A_TASK_STATUS" "GET /tasks/${job_id} on worker returns 200" || return 1
  assert_jq "$A2A_TASK_BODY" '.status.state != null and .status.state != ""' "job task state is populated" || return 1
}
