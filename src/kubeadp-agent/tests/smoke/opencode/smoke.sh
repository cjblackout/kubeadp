#!/bin/bash
# opencode engine smoke test against the mock LLM (same pod, localhost).
export HOME=/work/home

# ==============================================================================
# The kubeadp-agent image bundles the opencode CLI engine at the image's
# /usr/local/bin/opencode (KA-16/KA-17); no init container provisions /tools any
# more, so the engine is invoked from its bundled path.
# ==============================================================================
mkdir -p "$HOME/.config/opencode" /workspace/proj /workspace/project-a /work/state
# ==============================================================================

res=0; ok() { echo "SMOKE PASS $*"; }; bad() { echo "SMOKE FAIL $*"; res=1; }
git config --global user.email smoke@example.invalid; git config --global user.name smoke
(cd /workspace/proj && git init -q -b main && echo hello > README.md && git add -A && git commit -q -m init) || bad fixture-repo
cat > "$HOME/.config/opencode/opencode.json" <<'J'
{"$schema":"https://opencode.ai/config.json","autoupdate":false,"share":"disabled",
 "model":"mock/mock-1","small_model":"mock/mock-1",
 "provider":{"mock":{"npm":"@ai-sdk/openai-compatible","name":"mock","options":{"baseURL":"http://127.0.0.1:8080/v1","apiKey":"x"},
  "models":{"mock-1":{"name":"mock-1","limit":{"context":8192,"output":1024}}}}}}
J
for i in $(seq 1 60); do curl -sf http://127.0.0.1:8080/v1/models >/dev/null && break; sleep 1; done
curl -sf http://127.0.0.1:8080/v1/models >/dev/null && ok mock-up || { bad mock-up; exit 1; }
echo "== step 1: plain opencode run against the mock =="
cd /workspace/proj
timeout 120 /usr/local/bin/opencode run --format json -m mock/mock-1 "say hi" > /work/oc-direct.log 2>&1; echo "opencode exit=$?"
head -c 1500 /work/oc-direct.log; echo
grep -q 'MOCK-OK' /work/oc-direct.log && ok opencode-direct-reply || bad opencode-direct-reply
grep -q '"type":"step_finish"' /work/oc-direct.log && ok opencode-step-finish || bad opencode-step-finish
echo "== step 2: kubeadp-agent worker =="
head -c 48 /dev/urandom | base64 -w0 > /work/rootkey; chmod 600 /work/rootkey

# TEMPORARY WORKAROUNDS (KA-9): KUBEADP_SANDBOX_HOME
export KUBEADP_JOBSET_ROOT_KEY_FILE=/work/rootkey KUBEADP_ROLE=worker KUBEADP_API_ALLOW_UNAUTHENTICATED=1 AGENT_RUN_STATE_ROOT=/work/state AGENT_RUN_WORKSPACE_ROOT=/workspace AGENT_RUN_OPENCODE_PATH=/usr/local/bin/opencode KUBEADP_SANDBOX_HOME=/work/home

# tiny JSON helper (no jq in the image): jf '<js expr on j>' reads stdin
jf() { node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{const j=JSON.parse(s);const v=eval(process.argv[1]);console.log(v===undefined?"":(typeof v==="object"?JSON.stringify(v):v))}catch(e){console.log("")}})' "$1"; }
nohup kubeadp-agent worker > /work/worker.log 2>&1 &
for i in $(seq 1 60); do curl -sf http://127.0.0.1:8002/healthz >/dev/null && break; sleep 1; done
curl -sf http://127.0.0.1:8002/healthz >/dev/null && ok worker-up || { bad worker-up; tail -30 /work/worker.log; exit 1; }
API=http://127.0.0.1:8002/api/v1
curl -s $API/capabilities > /work/caps.json
OC=$(jf 'JSON.stringify((j.capabilities||j.engines||[]).find(e=>e.engine==="opencode"))' < /work/caps.json)
echo "opencode capability entry: $OC" | head -c 900; echo
for ch in hook tool_result idle_turn; do echo "$OC" | grep -q "$ch" && ok caps-channel-$ch || bad caps-channel-$ch; done
echo "defaults: $(jf 'JSON.stringify(j.defaults)' < /work/caps.json)"
echo "== step 3: opencode job through the API =="
curl -s -X POST $API/jobs -H 'content-type: application/json' -d '{"project":"proj","prompt":"say hi","engine":"opencode","model":"mock/mock-1","sandbox":false}' > /work/start.json
JID=$(grep -o "Job '[0-9a-f]*'" /work/start.json | head -1 | sed -E "s/Job '([0-9a-f]+)'/\1/")
echo "job id: $JID"; [ -n "$JID" ] && ok job-started || { bad job-started; cat /work/start.json; exit 1; }
curl -s $API/jobs/$JID | head -c 500; echo
st() { curl -s $API/jobs/$1 | jf 'j.data && (j.data.job ? j.data.job.status : j.data.status)'; }
for i in $(seq 1 90); do S=$(st $JID); case "$S" in done|failed|self-terminated|incomplete|quota-exhausted) break;; esac; sleep 2; done
echo "job status=$S"; [ "$S" = done ] && ok job-done || bad job-done-$S
curl -s $API/jobs/$JID/result > /work/result.json; head -c 800 /work/result.json; echo
grep -q 'MOCK-OK' /work/result.json && ok job-result-text || bad job-result-text
echo "--- job log (head) ---"; curl -s $API/jobs/$JID/log | head -c 1200; echo
echo "--- events (SSE, 5s) ---"; timeout 5 curl -sN $API/jobs/$JID/events | head -c 600; echo
echo "== step 3b: the seeded deps tree links into the image =="
CFG="$HOME/.config/opencode"
[ -d "$CFG/node_modules" ] && [ ! -L "$CFG/node_modules" ] && ok nm-real-dir || bad nm-real-dir
[ -d "$CFG/node_modules/@opencode" ] && [ ! -L "$CFG/node_modules/@opencode" ] && ok scope-real-dir || bad scope-real-dir
LINK=$(readlink "$CFG/node_modules/@opencode/plugin" 2>/dev/null)
[ "$LINK" = "/opt/opencode-deps/node_modules/@opencode/plugin" ] && ok plugin-linked || bad plugin-linked-"${LINK:-none}"
[ -f "$CFG/package-lock.json" ] && ok lock-present || bad lock-present
# tree snapshot: file types, paths and link targets of node_modules + lock mtime
snap() { (cd "$CFG" && find node_modules -mindepth 1 -maxdepth 2 -printf '%y %p %l\n' 2>/dev/null | sort; stat -c '%Y' package-lock.json 2>/dev/null); }
# A plugin that imports @opencode/plugin (and, later, a user package): opencode
# must load it from the linked tree WITHOUT an install (no egress in this pod).
mkdir -p "$CFG/plugin/smoke-deps/plugin"
cat > "$CFG/plugin/smoke-deps/plugin/index.js" <<'M'
import * as P from "@opencode/plugin";
import { writeFileSync } from "node:fs";
export default { id: "smoke-deps", setup: async () => { writeFileSync(process.cwd() + "/smoke-deps-loaded", String(P)); } };
M
node -e 'const fs=require("fs");const p=process.env.HOME+"/.config/opencode/opencode.json";const j=JSON.parse(fs.readFileSync(p,"utf8"));j.plugin=j.plugin||[];const d=process.env.HOME+"/.config/opencode/plugin/smoke-deps/plugin";if(!j.plugin.includes(d))j.plugin.push(d);fs.writeFileSync(p,JSON.stringify(j));'
snap > /work/tree-before
find /workspace -name smoke-deps-loaded -delete 2>/dev/null || true
curl -s -X POST $API/jobs -H 'content-type: application/json' -d '{"project":"proj","prompt":"deps proof","engine":"opencode","model":"mock/mock-1","sandbox":false}' > /work/start2.json
JID2=$(grep -o "Job '[0-9a-f]*'" /work/start2.json | head -1 | sed -E "s/Job '([0-9a-f]+)'/\1/")
echo "deps-proof job id: $JID2"; [ -n "$JID2" ] && ok job2-started || { bad job2-started; cat /work/start2.json; }
for i in $(seq 1 90); do S2=$(st $JID2); case "$S2" in done|failed|self-terminated|incomplete|quota-exhausted) break;; esac; sleep 2; done
echo "deps-proof job status=$S2"; [ "$S2" = done ] && ok job2-done || bad job2-done-$S2
MARK=$(find /workspace -name smoke-deps-loaded 2>/dev/null | head -1)
[ -n "$MARK" ] && ok plugin-loaded || bad plugin-loaded
snap > /work/tree-after
if diff -q /work/tree-before /work/tree-after >/dev/null 2>&1; then ok tree-unchanged; else bad tree-unchanged; diff /work/tree-before /work/tree-after | head -20; fi
echo "== step 3c: a user package.json with one more dependency still works =="
mkdir -p "$CFG/node_modules/smoke-user-dep"
echo '{"name":"smoke-user-dep","version":"1.0.0","main":"index.js"}' > "$CFG/node_modules/smoke-user-dep/package.json"
echo 'module.exports = 42;' > "$CFG/node_modules/smoke-user-dep/index.js"
# the user adds a dependency (a real install: package dir, package.json and lock entry)
node -e 'const fs=require("fs");const c=process.env.HOME+"/.config/opencode";const p=JSON.parse(fs.readFileSync(c+"/package.json","utf8"));p.dependencies=p.dependencies||{};p.dependencies["smoke-user-dep"]="1.0.0";fs.writeFileSync(c+"/package.json",JSON.stringify(p));const l=JSON.parse(fs.readFileSync(c+"/package-lock.json","utf8"));l.packages[""].dependencies["smoke-user-dep"]="1.0.0";l.packages["node_modules/smoke-user-dep"]={version:"1.0.0"};fs.writeFileSync(c+"/package-lock.json",JSON.stringify(l));'
cp "$CFG/package.json" /work/user-pkg-before
cp "$CFG/package-lock.json" /work/user-lock-before
cat > "$CFG/plugin/smoke-deps/plugin/index.js" <<'M'
import * as P from "@opencode/plugin";
import * as U from "smoke-user-dep";
import { writeFileSync } from "node:fs";
export default { id: "smoke-deps", setup: async () => { writeFileSync(process.cwd() + "/smoke-deps-loaded", P && U ? "loaded" : "missing"); } };
M
find /workspace -name smoke-deps-loaded -delete 2>/dev/null || true
curl -s -X POST $API/jobs -H 'content-type: application/json' -d '{"project":"proj","prompt":"user dep proof","engine":"opencode","model":"mock/mock-1","sandbox":false}' > /work/start3.json
JID3=$(grep -o "Job '[0-9a-f]*'" /work/start3.json | head -1 | sed -E "s/Job '([0-9a-f]+)'/\1/")
echo "user-dep job id: $JID3"; [ -n "$JID3" ] && ok job3-started || { bad job3-started; cat /work/start3.json; }
for i in $(seq 1 90); do S3=$(st $JID3); case "$S3" in done|failed|self-terminated|incomplete|quota-exhausted) break;; esac; sleep 2; done
echo "user-dep job status=$S3"; [ "$S3" = done ] && ok job3-done || bad job3-done-$S3
MARK2=$(find /workspace -name smoke-deps-loaded 2>/dev/null | head -1)
[ -n "$MARK2" ] && grep -q loaded "$MARK2" && ok user-dep-resolved || bad user-dep-resolved
cmp -s /work/user-pkg-before "$CFG/package.json" && ok user-pkg-untouched || bad user-pkg-untouched
cmp -s /work/user-lock-before "$CFG/package-lock.json" && ok user-lock-untouched || bad user-lock-untouched
[ -d "$CFG/node_modules/smoke-user-dep" ] && [ ! -L "$CFG/node_modules/smoke-user-dep" ] && ok user-pkg-dir-real || bad user-pkg-dir-real
[ "$(readlink "$CFG/node_modules/@opencode/plugin" 2>/dev/null)" = "/opt/opencode-deps/node_modules/@opencode/plugin" ] && ok plugin-still-linked || bad plugin-still-linked
echo "== step 4: retry resumes the same conversation =="
curl -s -X POST $API/jobs/$JID/retry -H 'content-type: application/json' -d '{"prompt":"and again"}' | head -c 300; echo
sleep 3
for i in $(seq 1 90); do S2=$(st $JID); case "$S2" in done|failed|self-terminated|incomplete|quota-exhausted) break;; esac; sleep 2; done
[ "$S2" = done ] && ok retry-done || bad retry-done-$S2
echo "mock chat requests so far: $(grep -c 'POST /v1/chat/completions' /work/mock.log)"
echo "== step 5: harness opencode config materialised =="
find "$HOME/.config/opencode" -maxdepth 4 -type f | head -20
node -e 'const j=JSON.parse(require("fs").readFileSync(process.env.HOME+"/.config/opencode/opencode.json","utf8"));console.log("keys:",Object.keys(j).join(","));process.exit((j.mcp&&j.mcp.a2a)?0:1)' && ok mcp-a2a-config || bad mcp-a2a-config
node -e 'const j=JSON.parse(require("fs").readFileSync(process.env.HOME+"/.config/opencode/opencode.json","utf8"));process.exit(j.provider&&j.provider.mock?0:1)' && ok provider-kept || bad provider-kept
echo "== a2a-hook transform on an empty inbox =="
echo '{}' | timeout 20 kubeadp-agent a2a-hook transform; echo "a2a-hook transform exit=$?"
echo "== worker log tail =="; tail -12 /work/worker.log
echo "SMOKE RESULT: $([ $res = 0 ] && echo PASS || echo FAIL)"
