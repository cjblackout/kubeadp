#!/usr/bin/env bash
# opencode smoke v2: exercises the real opencode 2.x binary in serve mode
# (/api/session, /api/session/active, /api/session/:id, /api/session/:id/prompt)
# and drives a prompt through kubeadp-agent worker's opencode engine against a
# local mock OpenAI-compatible model endpoint, asserting NDJSON events and
# the final result.
#
# Environment:
#   OPENCODE_BIN   path or name of the opencode binary (default: $AGENT_RUN_OPENCODE_PATH or opencode)
#   BIN_DIR        directory containing kubeadp-agent (default: searches PATH)
#   KEEP=1         keep the temporary work directory on exit

set -euo pipefail

OPENCODE_BIN="${OPENCODE_BIN:-${AGENT_RUN_OPENCODE_PATH:-opencode}}"
if ! command -v "$OPENCODE_BIN" >/dev/null 2>&1; then
  echo "SKIP: opencode binary not found (OPENCODE_BIN=${OPENCODE_BIN}); skipping opencode smoke v2."
  exit 0
fi
OPENCODE_PATH="$(command -v "$OPENCODE_BIN")"

if [ -n "${BIN_DIR:-}" ] && [ -x "${BIN_DIR}/kubeadp-agent" ]; then
  KUBEADP_AGENT_BIN="${BIN_DIR}/kubeadp-agent"
elif command -v kubeadp-agent >/dev/null 2>&1; then
  KUBEADP_AGENT_BIN="$(command -v kubeadp-agent)"
else
  echo "FAIL: kubeadp-agent binary not found (set BIN_DIR or add to PATH)" >&2
  exit 1
fi

for cmd in node curl git; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "FAIL: required command '$cmd' not found" >&2
    exit 1
  fi
done

WORK_DIR="$(mktemp -d)"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  if [ "${KEEP:-0}" != "1" ]; then
    # A program of the worker may still write for a moment after its end.
    for _ in 1 2 3 4 5; do
      rm -rf "$WORK_DIR" 2>/dev/null && break
      sleep 1
    done
  else
    echo "KEEP=1: preserving $WORK_DIR"
  fi
}
trap cleanup EXIT

export HOME="$WORK_DIR/home"
mkdir -p "$HOME/.config/opencode" "$WORK_DIR/workspace/proj" "$WORK_DIR/workspace/projects" "$WORK_DIR/state"
ln -sf "$WORK_DIR/workspace/proj" "$WORK_DIR/workspace/projects/proj"

git config --global user.email smoke@example.invalid
git config --global user.name smoke
(
  cd "$WORK_DIR/workspace/proj"
  git init -q -b main
  echo "hello" > README.md
  git add -A
  git commit -q -m init
)

MOCK_PORT="${MOCK_PORT:-18080}"
SERVE_PORT="${SERVE_PORT:-18081}"
WORKER_PORT="${WORKER_PORT:-18082}"

cat > "$HOME/.config/opencode/opencode.json" <<EOF
{
  "\$schema": "https://opencode.ai/config.json",
  "autoupdate": false,
  "share": "disabled",
  "model": "mock/mock-1",
  "small_model": "mock/mock-1",
  "providers": {
    "mock": {
      "package": "@ai-sdk/openai-compatible",
      "name": "mock",
      "settings": {
        "baseURL": "http://127.0.0.1:${MOCK_PORT}/v1",
        "apiKey": "x"
      },
      "models": {
        "mock-1": {
          "name": "mock-1",
          "limit": { "context": 8192, "output": 1024 }
        }
      }
    }
  }
}
EOF

# 1. Start local mock OpenAI-compatible model endpoint
node -e '
const http = require("http");
const REPLY = "MOCK-OK from the mock llm";
const port = Number(process.argv[1]);
http.createServer((req, res) => {
  let body = "";
  req.on("data", (c) => body += c);
  req.on("end", () => {
    if (req.url.startsWith("/v1/models")) {
      res.setHeader("content-type", "application/json");
      return res.end(JSON.stringify({ object: "list", data: [{ id: "mock-1", object: "model" }] }));
    }
    if (req.url.startsWith("/v1/chat/completions")) {
      let j = {};
      try { j = JSON.parse(body); } catch (_) {}
      const id = "chatcmpl-mock", created = Math.floor(Date.now() / 1000), model = j.model || "mock-1";
      if (j.stream) {
        res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
        const chunk = (delta, fin, usage) => "data: " + JSON.stringify({ id, object: "chat.completion.chunk", created, model, choices: [{ index: 0, delta, finish_reason: fin }], ...(usage ? { usage } : {}) }) + "\n\n";
        res.write(chunk({ role: "assistant", content: "" }, null));
        for (const w of REPLY.split(" ")) res.write(chunk({ content: w + " " }, null));
        res.write(chunk({}, "stop", { prompt_tokens: 7, completion_tokens: 6, total_tokens: 13 }));
        res.write("data: [DONE]\n\n");
        return res.end();
      }
      res.setHeader("content-type", "application/json");
      return res.end(JSON.stringify({ id, object: "chat.completion", created, model, choices: [{ index: 0, message: { role: "assistant", content: REPLY }, finish_reason: "stop" }], usage: { prompt_tokens: 7, completion_tokens: 6, total_tokens: 13 } }));
    }
    res.statusCode = 404;
    res.end("{}");
  });
}).listen(port, "127.0.0.1");
' "$MOCK_PORT" > "$WORK_DIR/mock.log" 2>&1 &
PIDS+=($!)

for _ in $(seq 1 30); do
  curl -sf "http://127.0.0.1:${MOCK_PORT}/v1/models" >/dev/null && break
  sleep 0.5
done
curl -sf "http://127.0.0.1:${MOCK_PORT}/v1/models" >/dev/null
echo "PASS: mock model endpoint up on 127.0.0.1:${MOCK_PORT}"

# 2. Start opencode in serve mode and exercise 2.x API routes
SERVE_PASSWORD="smoke-password"
(
  cd "$WORK_DIR/workspace/proj"
  OPENCODE_SERVER_PASSWORD="$SERVE_PASSWORD" OPENCODE_PASSWORD="$SERVE_PASSWORD" \
    "$OPENCODE_PATH" serve --hostname 127.0.0.1 --port "$SERVE_PORT" > "$WORK_DIR/opencode-serve.log" 2>&1
) &
SERVE_PID=$!
PIDS+=($SERVE_PID)

SERVE_URL="http://127.0.0.1:${SERVE_PORT}"
for _ in $(seq 1 120); do
  curl -sf -u "opencode:${SERVE_PASSWORD}" "${SERVE_URL}/api/session/active" >/dev/null 2>&1 && break
  sleep 0.5
done
if ! curl -sf -u "opencode:${SERVE_PASSWORD}" "${SERVE_URL}/api/session/active" >/dev/null; then
  echo "FAIL: opencode serve did not become ready on ${SERVE_URL}/api/session/active" >&2
  cat "$WORK_DIR/opencode-serve.log" >&2 || true
  exit 22
fi
echo "PASS: opencode serve up (GET /api/session/active)"

SESSION_JSON="$(curl -sf -u "opencode:${SERVE_PASSWORD}" -X POST "${SERVE_URL}/api/session" -H 'content-type: application/json' -d '{"title":"smoke-v2"}')"
SESSION_ID="$(node -e 'const j=JSON.parse(process.argv[1]); console.log(j.id || (j.data && j.data.id) || "");' "$SESSION_JSON")"
if [ -z "$SESSION_ID" ]; then
  echo "FAIL: POST /api/session did not return a session id: $SESSION_JSON" >&2
  exit 1
fi
echo "PASS: POST /api/session created session $SESSION_ID"

curl -sf -u "opencode:${SERVE_PASSWORD}" "${SERVE_URL}/api/session/${SESSION_ID}" >/dev/null
echo "PASS: GET /api/session/${SESSION_ID}"

PROMPT_OUT="$(mktemp)"
PROMPT_STATUS="$(curl -s -o "$PROMPT_OUT" -w '%{http_code}' -u "opencode:${SERVE_PASSWORD}" -X POST "${SERVE_URL}/api/session/${SESSION_ID}/prompt" \
  -H 'content-type: application/json' \
  -d '{"text":"say hi"}')"
if [ "$PROMPT_STATUS" -lt 200 ] || [ "$PROMPT_STATUS" -ge 300 ]; then
  echo "FAIL: POST /api/session/${SESSION_ID}/prompt returned status $PROMPT_STATUS: $(cat "$PROMPT_OUT")" >&2
  rm -f "$PROMPT_OUT"
  exit 22
fi
rm -f "$PROMPT_OUT"
echo "PASS: POST /api/session/${SESSION_ID}/prompt"

# Synthetic message: an A2A delivery stored as its own message kind (never a
# user message). The real 2.x server requires a msg_ id, accepts a repeated id
# (2xx/409) and returns the stored synthetic message.
SYN_BODY='{"id":"msg_smoke_a2a","text":"A2A smoke text","description":"A2A from peer-a (hop 1)","metadata":{"source":"a2a","sender":"peer-a","message_id":"smoke_a2a","hop":1}}'
# Note: command substitutions use backticks (not the dollar-paren form) because
# the unpushed diff of this script is passed to the build gate as a literal
# patch parameter, where a dollar-paren substitution would be read as a
# build-system variable reference.
SYN_OUT=`mktemp`
SYN_STATUS=`curl -s -o "$SYN_OUT" -w '%{http_code}' -u "opencode:${SERVE_PASSWORD}" -X POST "${SERVE_URL}/api/session/${SESSION_ID}/synthetic" \
  -H 'content-type: application/json' -d "$SYN_BODY"`
if [ "$SYN_STATUS" -lt 200 ] || [ "$SYN_STATUS" -ge 300 ]; then
  echo "FAIL: POST /api/session/${SESSION_ID}/synthetic returned status $SYN_STATUS: `cat "$SYN_OUT"`" >&2
  rm -f "$SYN_OUT"
  exit 22
fi
# The stored message must be its own kind, carrying the description.
node -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const d=(j.data&&j.data.payload)||j.data||{};const t=(j.data&&j.data.type)||d.type;const desc=(j.data&&j.data.payload&&j.data.payload.description)||d.description;if(t!=="synthetic"){console.error("FAIL: stored synthetic message type is "+t);process.exit(1);}if(!String(desc).includes("peer-a")){console.error("FAIL: stored synthetic message lost its description: "+desc);process.exit(1);console.error(require("fs").readFileSync(process.argv[1],"utf8"));}' "$SYN_OUT"
echo "PASS: POST /api/session/${SESSION_ID}/synthetic (stored as type=synthetic)"
# A repeated id for the same message counts as delivered (2xx or 409).
SYN_DUP_STATUS=`curl -s -o "$SYN_OUT" -w '%{http_code}' -u "opencode:${SERVE_PASSWORD}" -X POST "${SERVE_URL}/api/session/${SESSION_ID}/synthetic" \
  -H 'content-type: application/json' -d "$SYN_BODY"`
if [ "$SYN_DUP_STATUS" -lt 200 ] || [ "$SYN_DUP_STATUS" -ge 300 ]; then
  echo "FAIL: repeated synthetic id returned status $SYN_DUP_STATUS (expected 2xx or 409): `cat "$SYN_OUT"`" >&2
  rm -f "$SYN_OUT"
  exit 22
fi
rm -f "$SYN_OUT"
echo "PASS: repeated synthetic id is delivered (status $SYN_DUP_STATUS)"

# Stop opencode serve before starting the worker so it does not contend on
# $HOME/.config/opencode/ while the worker seeds deps and runs opencode run.
kill "$SERVE_PID" 2>/dev/null || true
wait "$SERVE_PID" 2>/dev/null || true

# 3. Start kubeadp-agent worker and run an opencode job
head -c 48 /dev/urandom | base64 -w0 > "$WORK_DIR/rootkey"
chmod 600 "$WORK_DIR/rootkey"

export KUBEADP_JOBSET_ROOT_KEY_FILE="$WORK_DIR/rootkey"
export KUBEADP_ROLE=worker
export KUBEADP_API_ALLOW_UNAUTHENTICATED=1
export AGENT_RUN_API_LISTEN="127.0.0.1:${WORKER_PORT}"
export AGENT_RUN_STATE_ROOT="$WORK_DIR/state"
export AGENT_RUN_WORKSPACE_ROOT="$WORK_DIR/workspace"
export AGENT_RUN_OPENCODE_PATH="$OPENCODE_PATH"
export KUBEADP_SANDBOX_HOME="$HOME"

"$KUBEADP_AGENT_BIN" worker > "$WORK_DIR/worker.log" 2>&1 &
WORKER_PID=$!
PIDS+=($WORKER_PID)

WORKER_API="http://127.0.0.1:${WORKER_PORT}/api/v1"
for _ in $(seq 1 40); do
  curl -sf "http://127.0.0.1:${WORKER_PORT}/healthz" >/dev/null 2>&1 && break
  sleep 0.5
done
if ! curl -sf "http://127.0.0.1:${WORKER_PORT}/healthz" >/dev/null; then
  if kill -0 "$WORKER_PID" 2>/dev/null; then
    echo "FAIL: kubeadp-agent worker (pid $WORKER_PID, alive) did not answer /healthz" >&2
  else
    echo "FAIL: kubeadp-agent worker (pid $WORKER_PID, exited) did not answer /healthz" >&2
  fi
  cat "$WORK_DIR/worker.log" >&2 || true
  exit 7
fi
echo "PASS: kubeadp-agent worker up on 127.0.0.1:${WORKER_PORT}"

START_OUT="$(curl -sf -X POST "${WORKER_API}/jobs" \
  -H 'content-type: application/json' \
  -d '{"project":"proj","prompt":"say hi","engine":"opencode","model":"mock/mock-1","sandbox":false}')"
JOB_ID="$(echo "$START_OUT" | grep -o "Job '[0-9a-f]*'" | head -1 | sed -E "s/Job '([0-9a-f]+)'/\1/")"
if [ -z "$JOB_ID" ]; then
  echo "FAIL: could not extract job id from: $START_OUT" >&2
  exit 1
fi
echo "PASS: started opencode job $JOB_ID"

STATUS=""
for _ in $(seq 1 90); do
  STATUS="$(curl -sf "${WORKER_API}/jobs/${JOB_ID}" | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const j=JSON.parse(s);console.log((j.data&&(j.data.job?j.data.job.status:j.data.status))||"");})')"
  case "$STATUS" in
    done|failed|self-terminated|incomplete|quota-exhausted) break ;;
  esac
  sleep 1
done

if [ "$STATUS" != "done" ]; then
  echo "FAIL: job $JOB_ID ended with status '$STATUS'" >&2
  echo "--- job log ---" >&2
  curl -sf "${WORKER_API}/jobs/${JOB_ID}/log?offset=0&plane=all" >&2 || true
  echo "--- job result ---" >&2
  curl -sf "${WORKER_API}/jobs/${JOB_ID}/result" >&2 || true
  echo "--- worker.log ---" >&2
  tail -n 30 "$WORK_DIR/worker.log" >&2 || true
  echo "--- env HOME/XDG ---" >&2
  env | grep -E '^(HOME|XDG_|OPENCODE_|KUBEADP_SANDBOX_HOME)=' >&2 || true
  echo "--- opencode config ---" >&2
  cat "$HOME/.config/opencode/opencode.json" >&2 || true
  echo "--- opencode models ---" >&2
  (cd "$WORK_DIR/workspace/proj" && "$OPENCODE_PATH" models) >&2 || true
  echo "--- opencode logs ---" >&2
  for f in "$HOME/.local/share/opencode/log/"*; do
    [ -f "$f" ] || continue
    echo "== $f ==" >&2
    tail -n 80 "$f" >&2 || true
  done
  exit 1
fi
echo "PASS: job $JOB_ID completed with status=done"

# Assert NDJSON events in job log and final result
curl -sf "${WORKER_API}/jobs/${JOB_ID}/log" > "$WORK_DIR/job.log"
grep -q '"type":"step_finish"' "$WORK_DIR/job.log"
echo "PASS: NDJSON step_finish event observed"

curl -sf "${WORKER_API}/jobs/${JOB_ID}/result" > "$WORK_DIR/result.json"
grep -q 'MOCK-OK' "$WORK_DIR/result.json"
echo "PASS: final result contains MOCK-OK"

echo "SMOKE V2 PASS"
