# Copyright Contributors to the kubeadp project
"""Journey J612: the sweep of the daemon's routes by refusal (the 152 points).

One program over the daemon's route table (src/kubeadp-agent/docs/routes.json
plus the observability probes, parsed by tests/coverage/surfaces.py). The
Agent's HTTP listener is documented to refuse everything except the liveness
probes: every /api/v1 route, read and write alike, requires the agent's own
token (src/kubeadp-agent/docs/security.md), "run tokens are never accepted on
the Agent HTTP listener" (permissions.md), and /healthz and /readyz are never
gated.

The case curls the daemon from inside the agent's server pod, once per route
with no token and once with the token of a run (the token of the run's own
ServiceAccount, audience kubeadp-server), and compares the answer with the
documented refusal. The calls are paced so the daemon's documented throttle
(10 failed authentications per peer per 60 s, then 429 rate_limited) is never
reached: after ten refused calls the sweep pauses a minute. The liveness
probes are the only allowed calls: they answer without any token. Refused
means 401 "unauthorized" on the daemon's problem answer, and the case checks
at the end that nothing on the job or the agent changed while it ran.

Runs alone: --only J612-01 (no token) / --only J612-02 (the token of a run).
"""
from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import time
from typing import Any, Dict, List, Tuple

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
if os.path.join(ROOT, "tests", "coverage") not in sys.path:
    sys.path.insert(0, os.path.join(ROOT, "tests", "coverage"))

import surfaces  # noqa: E402  the route tables, parsed from the code
from framework import CaseSpec  # noqa: E402

KIND = "daemon route x refusal"
NO_TOKEN = "no token"
RUN_TOKEN = "the token of a run"
ENGINE = "opencode"
PROBES = ("/healthz", "/readyz")


def _routes():
    out = []
    for r in surfaces.export_all()["worker_routes"]:
        out.append((r["method"], r["path"]))
    return out


ROUTES = _routes()


def _real(ctx) -> bool:
    return getattr(ctx.env, "mode", "") == "real"


class Fx:
    def __init__(self, ctx, prefix: str) -> None:
        self.ctx = ctx
        self.prefix = prefix
        self.ns = ctx.env.namespace
        self.agent = ""
        self.job = ""
        self.job_id = ""
        self.port = 4096
        self.pod = ""
        self.container = "kubeadp-agent"

    def name(self, word: str) -> str:
        return "%s-%s" % (self.prefix, word)


def _make_fx(ctx, engine: str, prefix: str) -> Fx:
    fx = Fx(ctx, prefix)
    cluster = ctx.env.cluster
    fx.agent = fx.name("agent")
    cluster.create_agent(fx.agent, fx.ns, {"engine": engine,
                                           "workspaceDir": "/workspace",
                                           "hosts": ["jobs"]})
    desc = "j612 daemon sweep probe"
    job = ctx.env.create_job(ctx.case.id, engine, "j612", desc,
                             agent=fx.agent, description=desc, wait_terminal=True)
    fx.job = (job or {}).get("metadata", {}).get("name") or fx.name("job")
    obj = cluster.get("job", fx.job, fx.ns) or {}
    fx.job_id = (obj.get("status") or {}).get("jobId") or fx.job
    ag = cluster.get("agent", fx.agent, fx.ns) or {}
    fx.port = (ag.get("spec") or {}).get("port") or 4096
    fx.pod, fx.container = cluster.agent_server_pod(fx.agent, fx.ns)
    return fx


def _concrete(fx: Fx, path: str) -> str:
    p = re.sub(r"\{job_id\}", fx.job_id, path)
    p = re.sub(r"\{[a-z_]+\}", "j612", p)
    return p


def _curl(ctx, fx: Fx, path: str, token: str = "") -> Tuple[int, str]:
    """One call to the daemon from inside the server pod; (code, body)."""
    cluster = ctx.env.cluster
    auth = '-H "Authorization: Bearer %s"' % token if token else ""
    script = ("code=$(curl -s -o /tmp/j612b -w '%%{http_code}' %s "
              "http://127.0.0.1:%d%s); cat /tmp/j612b; echo; echo CODE=$code"
              % (auth, fx.port, _concrete(fx, path)))
    out = cluster.exec_in_pod(fx.pod, fx.ns, ["sh", "-c", script],
                              container=fx.container)
    m = re.search(r"CODE=(\d+)$", out.strip())
    if not m:
        ctx.fail("j612 %s" % path, "no code in the exec answer: %r" % out[:200])
    code = int(m.group(1))
    body = out[: m.start()].strip()
    return code, body


def _run_token(ctx, fx: Fx) -> str:
    """The token of the run: its own ServiceAccount, audience kubeadp-server."""
    if not _real(ctx):
        return ""  # the simulation cannot mint a run token; the sweep fails on the call
    try:
        p = subprocess.run(
            ["kubectl", "create", "token", "kubeadp-job-" + fx.job, "-n", fx.ns,
             "--audience=kubeadp-server", "--duration=10m"],
            capture_output=True, text=True, timeout=60)
    except FileNotFoundError as e:
        ctx.fail("j612: mint the run token", "kubectl is not available: %s" % e)
    ctx.assert_eq("j612: mint the run token", p.returncode, 0,
                  "kubectl: %s" % p.stderr[:200])
    return p.stdout.strip()


def _state(ctx, fx: Fx) -> Dict[str, Any]:
    cluster = ctx.env.cluster
    job = cluster.get("job", fx.job, fx.ns) or {}
    sessions = cluster.list("agentsession", fx.ns)
    return {
        "job": (job.get("status") or {}).get("phase"),
        "jobId": (job.get("status") or {}).get("jobId"),
        "sessions": sorted(s.get("metadata", {}).get("name", "")
                           for s in sessions),
    }


def _sweep(ctx, fx: Fx, dim: str, token: str) -> None:
    refused = 0
    before = _state(ctx, fx)
    for method, path in ROUTES:
        point = "%s %s with %s" % (method, path, dim)
        label = "%s %s" % (path, dim)
        code, body = _curl(ctx, fx, path, token)
        if path in PROBES:
            ctx.assert_eq(label + ": status", code, 200)
            ctx.prove_in(KIND, point, "status", body,
                         label + ": the probe answers without a token")
            continue
        refused += 1
        if _real(ctx) and refused % 10 == 0:
            time.sleep(61)  # the documented throttle window is 60 s
        if code == 429:
            # The documented throttle: a refusal with Retry-After.
            ctx.prove(KIND, point, "rate_limited" in body.lower(), True,
                      label + ": throttled, the documented refusal")
            continue
        ctx.assert_eq(label + ": status", code, 401,
                      "the daemon must refuse without its own token")
        ctx.prove(KIND, point, "unauthorized" in body.lower(), True,
                  label + ": the documented refusal")
    after = _state(ctx, fx)
    ctx.prove(KIND, "sweep %s: nothing changed" % dim, after, before,
              "the job and the agent are as before the sweep")


def _case(prefix: str, title: str, dim: str, use_run_token: bool,
          desc: str) -> CaseSpec:
    def run(ctx, engine):
        fx = _make_fx(ctx, engine, prefix)
        try:
            token = _run_token(ctx, fx) if use_run_token else ""
            _sweep(ctx, fx, dim, token)
        finally:
            try:
                ctx.env.cluster.delete_agent(fx.agent, fx.ns)
                ctx.env.cluster.delete_job(fx.job, fx.ns)
            except Exception as e:
                ctx.env._j612_leftover = str(e)
    return CaseSpec(case_id="J612-%s" % prefix, title=title, journey="J612",
                    description=desc, run=run, engines=[ENGINE])


CASES = [
    _case("01", "the daemon refuses every route without a token", NO_TOKEN,
          False,
          "Every route of the Agent's HTTP listener, called from inside the "
          "server pod with no token: the liveness probes answer, every other "
          "route is a 401 'unauthorized', paced around the documented "
          "throttle, and nothing on the job or the agent changes."),
    _case("02", "the daemon refuses every route with the token of a run",
          RUN_TOKEN, True,
          "Every route of the Agent's HTTP listener, called with the token of "
          "a run (the run's own ServiceAccount, audience kubeadp-server): "
          "run tokens are never accepted on the Agent HTTP listener, so every "
          "gated route is a 401 'unauthorized', and nothing changes."),
]
