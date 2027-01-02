"""Journey J540: a Job's URL context carries its whole set of url.* options.

A URL context in ``Job.spec.contexts`` (job_contexts.go addJobContext, the
ContextTypeURL case) is fetched at run start by the WORKER daemon
(src/kubeadp-agent/src/core/contexts.rs fetch_url: ``curl -K`` with ``url``,
``output = mountPath``, ``max-time = url.timeout`` (default 30),
``max-filesize`` 10 MiB, one ``header`` per url.headers entry and the
``insecure`` flag for url.insecureSkipTLSVerify).  Job worktrees live in the
Agent server pod, so the fetch runs there: a small recording server bound to
127.0.0.1 of that pod sees the request exactly as the daemon makes it.

The credential (url.secretRef) is resolved by the controller
(job_contexts.go contextURLHeaders): the named Secret must be among the
AGENT's credentials (:295 "the Agent has no credential from Secret %q; a job
uses only credentials of its Agent"), its ``token`` key becomes a Bearer
header and its ``username``+``password`` keys a Basic header; the request the
server RECORDS is the observation.  The project carries the same Secret on a
repository under spec.repos (project_controller.go:221 refuses a project Git
context whose Secret no spec.repos repository reads on the same host), which
is how the worker comes to hold the credential for the host at all.

Every crd_field below is credited by its own observation: the fetched file in
the job worktree, the request line the server recorded, a second (refusing)
value for timeout, and the Text context that must NOT fetch its url.  The
self-proof stub carries no repository and no worktree, so this journey only
runs on the real test cluster.
"""
from __future__ import annotations

import base64
import json
import os
import subprocess
import tempfile
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402
from truth import wait_worker_worktree  # noqa: E402

HTTP_PORT = 18940
TLS_PORT = 18943
STATE = "/tmp/j540-serve"


def _server_js(key_pem: str, cert_pem: str) -> str:
    """One node process serving both ports and recording every request.

    sh and node are the only interpreters in the server container; the
    request log is one JSON line per request, read back by the case with a
    plain ``cat``.
    """
    return (
        "const http=require(\"http\"),https=require(\"https\"),fs=require(\"fs\");\n"
        "const LOG=%s;\n"
        "const bodies={\"/doc1\":\"j540 doc-one\",\"/doc2\":\"j540 doc-two\","
        "\"/doc3\":\"j540 doc-three\",\"/doc4\":\"j540 doc-four\","
        "\"/doctls\":\"j540 doc-tls\",\"/slow\":\"j540 doc-slow\"};\n"
        "function handle(q,s){let d=\"\";q.on(\"data\",c=>d+=c);\n"
        "q.on(\"end\",()=>{\n"
        "fs.appendFileSync(LOG,JSON.stringify({m:q.method,u:q.url,"
        "auth:q.headers[\"authorization\"]||\"\",probe:q.headers[\"x-probe\"]||\"\","
        "accept:q.headers[\"accept\"]||\"\"})+\"\\n\");\n"
        "const u=(q.url||\"\").split(\"?\")[0];\n"
        "const wait=(u===\"/slow\")?6000:0;\n"
        "setTimeout(()=>{s.writeHead(200,{\"Content-Type\":\"text/plain\"});\n"
        "s.end(bodies[u]||\"j540 doc-other\");},wait);\n"
        "});}\n"
        "http.createServer(handle).listen(%d,\"127.0.0.1\");\n"
        "https.createServer({key:%s,cert:%s},handle).listen(%d,\"127.0.0.1\");\n"
        % (json.dumps(STATE + "-reqs.jsonl"), HTTP_PORT,
           json.dumps(key_pem), json.dumps(cert_pem), TLS_PORT)
    )


def _tls_pair() -> tuple:
    """A self-signed key/cert pair (generated here; the fetch asserts the
    insecureSkipTLSVerify flag, so validation is off and any self-signed
    pair does)."""
    with tempfile.TemporaryDirectory() as folder:
        key, cert = os.path.join(folder, "key.pem"), os.path.join(folder, "cert.pem")
        subprocess.run(
            ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
             "-keyout", key, "-out", cert, "-days", "2",
             "-subj", "/CN=j540-recorder",
             "-addext", "subjectAltName=IP:127.0.0.1"],
            check=True, capture_output=True,
        )
        with open(key) as k, open(cert) as c:
            return k.read(), c.read()


def _start_server(c, ag: str, key_pem: str, cert_pem: str) -> None:
    """Run the recorder inside the Agent server pod and wait until it answers.

    A previous run's node is killed first (its pid file survives in the pod),
    and the request log is truncated, so the log holds exactly this run's
    requests.
    """
    pod, container = c.env.cluster.agent_server_pod(ag, c.env.namespace)
    js = _server_js(key_pem, cert_pem)
    c.env.cluster.exec_in_pod(
        pod, c.env.namespace,
        ["sh", "-c",
         "if test -f '%s.pid'; then kill $(cat '%s.pid'); fi; rm -f '%s' '%s.log' '%s.pid'"
         % (STATE, STATE, STATE + "-reqs.jsonl", STATE, STATE)],
        container,
    )
    c.env.cluster.exec_in_pod(
        pod, c.env.namespace,
        ["sh", "-c",
         "cat > '%s.js' <<'J540SRC'\n%sJ540SRC\n"
         "nohup node '%s.js' > '%s.log' 2>&1 & echo $! > '%s.pid'; echo started"
         % (STATE, js, STATE, STATE, STATE)],
        container,
    )
    probe = ("node -e 'const http=require(\"http\");"
             "http.get({host:\"127.0.0.1\",port:%d,path:\"/doc1\",timeout:2000},"
             "r=>{process.stdout.write(\"up\"+r.statusCode);r.resume()})"
             ".on(\"error\",()=>process.stdout.write(\"down\"));'" % HTTP_PORT)

    def _up() -> bool:
        out = c.env.cluster.exec_in_pod(pod, c.env.namespace,
                                        ["sh", "-c", probe], container)
        return "up200" in out

    from lib.wait import poll_until
    poll_until(_up, timeout=30.0, interval=1.0, desc="j540 recorder up")
    return pod, container


def _stop_server(c, ag: str) -> None:
    pod, container = c.env.cluster.agent_server_pod(ag, c.env.namespace)
    c.env.cluster.exec_in_pod(
        pod, c.env.namespace,
        ["sh", "-c",
         "if test -f '%s.pid'; then kill $(cat '%s.pid'); fi; "
         "rm -f '%s' '%s.log' '%s.pid' '%s.js' '%s-reqs.jsonl'"
         % (STATE, STATE, STATE + "-reqs.jsonl", STATE, STATE, STATE, STATE)],
        container,
    )


def _requests(c, pod: str, container: str) -> list:
    out = c.env.cluster.exec_in_pod(
        pod, c.env.namespace, ["cat", STATE + "-reqs.jsonl"], container)
    return [json.loads(line) for line in (out or "").splitlines() if line.strip()]


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-url-context.carryable", ctx.env.mode, "fake")


def run_url_context(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    tag = "j540-%s" % engine
    proj, ag = tag + "-proj", tag + "-agent"
    secret_a, secret_b = tag + "-cred-a", tag + "-cred-b"
    job_main, job_ok, job_fast = tag + "-job", tag + "-job-slow30", tag + "-job-slow1"
    base, creds = ensure_gitea()
    ensure_git_secret(ns, secret_a, creds)
    user_b, pass_b = "j540-user-b", "j540-pass-b"
    started = False
    c.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": secret_b, "namespace": ns},
        "type": "Opaque",
        "stringData": {"username": user_b, "password": pass_b},
    })
    try:
        # The project carries the Secret on a repository under spec.repos (no
        # Git context): the worker holds the credential for the gitea host
        # because a spec.repos repository reads that host with it.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J540 url contexts",
            "repos": [{
                "name": "repo-a",
                "git": {"repository": "%s/mock/repo-a.git" % base,
                        "ref": "HEAD",
                        "secretRef": {"name": secret_a}},
            }],
        })
        # The URL credential itself must be among the Agent's credentials
        # (job_contexts.go:295); two named Secrets so secretRef.name is
        # distinguishable from any present credential.
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "credentials": [
                {"name": tag + "-cred-a", "secretRef": {"name": secret_a}},
                {"name": tag + "-cred-b", "secretRef": {"name": secret_b}},
            ],
        })
        key_pem, cert_pem = _tls_pair()
        pod, container = _start_server(c, ag, key_pem, cert_pem)
        started = True
        http_base = "http://127.0.0.1:%d" % HTTP_PORT
        tls_base = "https://127.0.0.1:%d" % TLS_PORT

        c.env.cluster.create_job(job_main, ns, {
            "agentRef": {"name": ag},
            "project": proj,
            "model": "mock-model-a",
            "contexts": [
                {"name": "plain", "type": "URL", "mountPath": "fetched/one.txt",
                 "url": {"source": http_base + "/doc1"}},
                {"name": "hdr", "type": "URL", "mountPath": "fetched/two.txt",
                 "url": {"source": http_base + "/doc2",
                         "headers": {"Accept": "text/plain",
                                     "X-Probe": "j540-hdr"}}},
                {"name": "tls", "type": "URL", "mountPath": "fetched/tls.txt",
                 "url": {"source": tls_base + "/doctls",
                         "insecureSkipTLSVerify": True}},
                {"name": "cred-a", "type": "URL", "mountPath": "fetched/three.txt",
                 "url": {"source": http_base + "/doc3",
                         "secretRef": {"name": secret_a}}},
                {"name": "cred-b", "type": "URL", "mountPath": "fetched/four.txt",
                 "url": {"source": http_base + "/doc4",
                         "secretRef": {"name": secret_b}}},
                # type is what selects the behaviour: the same url block on a
                # Text context must NOT be fetched.
                {"name": "textual", "type": "Text", "mountPath": "fetched/text.txt",
                 "text": "j540 text-content",
                 "url": {"source": http_base + "/doc5"}},
            ],
            "description": "RUN: echo ok > .done",
        }, "noop", engine, "prove the job url contexts",
            max_runtime=60, wait_terminal=True)

        # The second value of url.timeout: the same slow source with a
        # generous timeout delivers; with a 1s timeout against a 6s answer
        # the fetch fails and the run never starts.
        c.env.cluster.create_job(job_ok, ns, {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "contexts": [{"name": "slow", "type": "URL",
                          "mountPath": "fetched/slow.txt",
                          "url": {"source": http_base + "/slow",
                                  "timeout": 30}}],
            "description": "RUN: echo ok > .done",
        }, "noop", engine, "prove the url timeout delivers",
            max_runtime=60, wait_terminal=True)
        jo_fast = c.env.cluster.create_job(job_fast, ns, {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "contexts": [{"name": "slow", "type": "URL",
                          "mountPath": "fetched/slow.txt",
                          "url": {"source": http_base + "/slow",
                                  "timeout": 1}}],
            "description": "RUN: echo ok > .done",
        }, "noop", engine, "prove the url timeout refuses",
            max_runtime=60, wait_terminal=True)

        wt = wait_worker_worktree(c.env.cluster, job_main, ns)
        pfs = c.env.pod_fs(wt)
        wt_ok = wait_worker_worktree(c.env.cluster, job_ok, ns)
        pfs_ok = c.env.pod_fs(wt_ok)
        reqs = _requests(c, pod, container)
        by_path = {}
        for r in reqs:
            by_path.setdefault(r["u"].split("?")[0], []).append(r)
        # /slow lines belong to the two timeout probes below; every other
        # requested path must be one of the main job's named sources.
        src_paths = sorted(p for p in by_path if p != "/slow")

        # -- the fetched documents in the worktree (url, url.source) --
        one = pfs.read("fetched/one.txt").strip()
        two = pfs.read("fetched/two.txt").strip()
        c.prove("crd_field", "Job.spec.contexts[].url",
                (one, two), ("j540 doc-one", "j540 doc-two"),
                "the URL context of a job is fetched into its mountPath")
        c.prove("crd_field", "Job.spec.contexts[].url.source",
                (one, two, src_paths),
                ("j540 doc-one", "j540 doc-two", ["/doc1", "/doc2", "/doc3",
                                                  "/doc4", "/doctls"]),
                "each source is fetched and no other address is requested")
        # -- type selects the behaviour: Text is not fetched --
        c.prove("crd_field", "Job.spec.contexts[].type",
                (pfs.read("fetched/text.txt").strip(), "/doc5" in by_path),
                ("j540 text-content", False),
                "a Text context places its text and never fetches its url; "
                "the URL context fetches")
        # -- headers reach the request the server saw --
        hdr_reqs = by_path.get("/doc2", [])
        c.prove("crd_field", "Job.spec.contexts[].url.headers",
                ((hdr_reqs[0]["probe"] if hdr_reqs else ""),
                 (hdr_reqs[0]["accept"] if hdr_reqs else "")),
                ("j540-hdr", "text/plain"),
                "the request the server received carries the context's "
                "headers")
        # -- insecureSkipTLSVerify: only with the flag does the self-signed
        # endpoint answer at all --
        c.prove("crd_field", "Job.spec.contexts[].url.insecureSkipTLSVerify",
                pfs.read("fetched/tls.txt").strip(), "j540 doc-tls",
                "the fetch to the self-signed HTTPS endpoint succeeds only "
                "with the flag set")
        # -- secretRef: the credential the server recorded --
        auth_a = "Basic " + base64.b64encode(
            ("%s:%s" % (creds[0], creds[1])).encode()).decode()
        auth_b = "Basic " + base64.b64encode(
            ("%s:%s" % (user_b, pass_b)).encode()).decode()
        cred_reqs = {"a": by_path.get("/doc3", []),
                     "b": by_path.get("/doc4", [])}
        c.prove("crd_field", "Job.spec.contexts[].url.secretRef",
                ([r["auth"] for r in cred_reqs["a"]],
                 [r["auth"] for r in cred_reqs["b"]]),
                ([auth_a], [auth_b]),
                "the request carries the Basic credential of the referenced "
                "Secret")
        c.prove("crd_field", "Job.spec.contexts[].url.secretRef.name",
                cred_reqs["b"][0]["auth"] if cred_reqs["b"] else "",
                auth_b,
                "each named Secret's own value is sent: b's request names "
                "secret b, not the agent's other credential")
        # -- timeout: the second value refuses --
        phase_fast = (jo_fast.get("status") or {}).get("phase")
        c.prove("crd_field", "Job.spec.contexts[].url.timeout",
                (pfs_ok.read("fetched/slow.txt").strip(), phase_fast),
                ("j540 doc-slow", "Failed"),
                "timeout 30 delivers the slow document; the same source with "
                "timeout 1 fails the run")
    finally:
        if started:
            _stop_server(c, ag)
        c.env.cluster.delete_kind("Secret", secret_a, ns)
        c.env.cluster.delete_kind("Secret", secret_b, ns)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J540-01",
        title="a Job's URL context carries its whole set of url.* options",
        journey="J540",
        description=(
            "a Job whose spec.contexts has five URL contexts (plain source, "
            "headers, self-signed HTTPS with insecureSkipTLSVerify, and two "
            "secretRef credentials of two named Secrets) plus a Text context "
            "carrying a url block that must not be fetched; a recording node "
            "server bound to 127.0.0.1 of the Agent server pod (where the "
            "worker fetches) records every request, and a second pair of "
            "jobs gives url.timeout its second value (30 delivers, 1 fails "
            "the run against a 6s answer). Real only."),
        run=run_url_context,
    ),
]
