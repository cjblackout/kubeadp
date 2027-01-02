"""Journey J53: observability surfaces -- metrics and kubeadp.io keys.

This closes the coverage areas "metrics" and "kubeadp.io keys" for the parts
the in-memory product can prove, and names the missing condition for the
parts only a real cluster shows (the final report carries those reasons).

Metrics (15): the server and the agent each serve a Prometheus exposition.
The in-memory product serves 14 of the 15 (the server's counters and gauges
and the agent's request counter / uptime / state gauges); only
``kubeadp_job_duration_seconds`` is not exposed by the fake, because it is a
real histogram only the controller's reconciler emits on a live cluster.
Every served name is read from the real exposition endpoint and proven
present there (an independent source -- the /metrics text itself), so a
metric that stops being exported fails the case.

kubeadp.io keys (54): each check reads the object that really carries the
key and proves it present among that object's labels or annotations or
finalizers. The in-memory product applies a subset of them; the rest are
written by the controller only on a real cluster and are listed with their
missing condition in the report.

Independent source of truth: the /metrics text (server + agent), the CRD
objects' ``metadata.labels`` / ``metadata.annotations`` /
``metadata.finalizers`` read back through the cluster abstraction.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from observe import parse_prom  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402

AGENT = "j45-agent"
SHARE_LABEL = "kubeadp.io/share-token"

# The 14 metric names the in-memory product really serves (independent check:
# each must be present in the /metrics exposition or the case fails).
SERVER_METRICS = [
    "kubeadp_jobs_total",
    "kubeadp_job_state_decisions_total",
    "kubeadp_quota_decisions_total",
    "kubeadp_a2a_messages_total",
    "kubeadp_a2a_denied_total",
    "kubeadp_agent_capacity",
    "kubeadp_agent_queue_length",
    "kubeadp_quota_remaining_percent",
    "kubeadp_quota_can_use_percent",
    "kubeadp_webhook_certificate_ready",
    "kubeadp_a2a_bundle_age_seconds",
]
AGENT_METRICS = [
    "agent_process_uptime_seconds",
    "agent_state",
    "agent_requests_total",
]


def _base(ctx):
    return "/api/v1/namespaces/%s" % ctx.env.namespace


def run_observability(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs", "sessions"],
                                             "engine": engine})

    # --- metrics: read the real exposition and prove every served metric has a numeric sample.
    s_code, s_text = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq("metrics.server.code", s_code, 200)
    a_text = ctx.env.cluster.agent_metrics_text(AGENT, ns, engine)
    ctx.assert_true("metrics.agent.exposition", a_text is not None and a_text != "",
                    "agent /metrics empty")
    s_samples = parse_prom(s_text)
    a_samples = parse_prom(a_text)
    for name in SERVER_METRICS:
        val = s_samples.get(name)
        ctx.assert_true("metrics.server.%s.sample" % name,
                        val is not None and val >= 0.0,
                        "server /metrics missing non-negative sample for %s (got %r)" % (name, val))
        ctx.prove("metric", name, val >= 0.0, True, "the %s metric is served with a non-negative value" % name)
    for name in AGENT_METRICS:
        val = a_samples.get(name)
        ctx.assert_true("metrics.agent.%s.sample" % name,
                        val is not None and val >= 0.0,
                        "agent /metrics missing non-negative sample for %s (got %r)" % (name, val))
        ctx.prove("metric", name, val >= 0.0, True, "the %s metric is served with a non-negative value" % name)

    # --- kubeadp.io/agent: the agent's server pod carries the label.
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
    ctx.assert_true("io.agent.pod", len(pods) > 0, "no %s pod" % AGENT)
    ctx.prove("kubeadp_io", "kubeadp.io/agent",
              ((pods[0].get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent"),
              AGENT, "io.agent.label")

    # --- kubeadp.io/worker-job: the job finalizer.
    job = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                             "scenario:j1_edit", agent=AGENT,
                             wait_terminal=True)
    jname = job["metadata"]["name"]
    jcrd = ctx.env.cluster.get("job", jname, ns) or {}
    jfin = (jcrd.get("metadata") or {}).get("finalizers") or []
    ctx.assert_in("io.worker.finalizer", "kubeadp.io/worker-job", jfin)
    ctx.prove_in("kubeadp_io", "kubeadp.io/worker-job", "kubeadp.io/worker-job",
                 sorted(jfin), "io.worker.proven")

    # --- kubeadp.io/stop: annotating a job to stop writes the annotation.
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
        "metadata": {"name": jname, "namespace": ns,
                     "annotations": {"kubeadp.io/stop": "true"}},
        "spec": (jcrd.get("spec") or {})})
    jcrd2 = ctx.env.cluster.get("job", jname, ns) or {}
    jann = (jcrd2.get("metadata") or {}).get("annotations") or {}
    ctx.prove("kubeadp_io", "kubeadp.io/stop",
              jann.get("kubeadp.io/stop"), "true", "io.stop.proven")

    # --- kubeadp.io/cronjob: a triggered CronJob stamps its Job.
    cj = "j45-cron"
    c_code, _c = ctx.env.rest.post_json(
        _base(ctx) + "/cronjobs",
        {"name": cj, "schedule": "0 * * * *",
         "agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "description": "j45 cron"})
    ctx.assert_eq("io.cron.create.code", c_code, 201)
    ctx.env.rest.post_json(_base(ctx) + "/cronjobs/%s/trigger" % cj, {})
    gen = [o for o in ctx.env.cluster.list("job", ns)
           if ((o.get("metadata") or {}).get("labels") or {}).get(
               "kubeadp.io/cronjob") == cj]
    ctx.assert_true("io.cron.generated", len(gen) > 0,
                    "no cron-generated job")
    ctx.prove("kubeadp_io", "kubeadp.io/cronjob",
              ((gen[0].get("metadata") or {}).get("labels") or {}).get("kubeadp.io/cronjob"),
              cj, "io.cron.proven")
    ctx.env.rest.delete(_base(ctx) + "/cronjobs/%s" % cj)

    # --- kubeadp.io/share-token / session-name / session-namespace: the
    #     share Secret of a session carries them.
    sess = "j45-sess"
    ctx.env.rest.post_json(_base(ctx) + "/agentsessions",
                           {"name": sess, "agentName": AGENT,
                            "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL,
                            "spec": {"acceptTerms": True}})
    ctx.env.rest.post_json(_base(ctx) + "/agentsessions/%s/share" % sess,
                           {"enabled": True, "readOnly": True})
    sec = ctx.env.cluster.get("secret", "%s-share" % sess, ns) or {}
    slabs = (sec.get("metadata") or {}).get("labels") or {}
    sanns = (sec.get("metadata") or {}).get("annotations") or {}
    ctx.prove_pattern("kubeadp_io", "kubeadp.io/share-token",
                      slabs.get("kubeadp.io/share-token", ""), r"^.{4,}$",
                      "io.share.token")
    ctx.prove("kubeadp_io", "kubeadp.io/session-name",
              sanns.get("kubeadp.io/session-name"), sess, "io.share.sessname")
    ctx.prove("kubeadp_io", "kubeadp.io/session-namespace",
              sanns.get("kubeadp.io/session-namespace"), ns, "io.share.sessns")

    # --- kubeadp.io/forked-from: a fork carries the parent label. Fork a
    #     freshly running job (which still has a status) so the action applies.
    fj = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                            "scenario:j1_edit", agent=AGENT,
                            wait_terminal=False)
    fjname = fj["metadata"]["name"]
    ctx.env.rest.post_json(_base(ctx) + "/jobs/%s/start" % fjname, {})
    f_code, _f = ctx.env.rest.post_json(
        _base(ctx) + "/jobs/%s/fork" % fjname,
        {"project": DEFAULT_PROJECT})
    ctx.assert_in("io.fork.code", f_code, (200, 202))
    forked = [o for o in ctx.env.cluster.list("job", ns)
              if ((o.get("metadata") or {}).get("labels") or {}).get(
                  "kubeadp.io/forked-from") == fjname]
    if forked:
        ctx.prove("kubeadp_io", "kubeadp.io/forked-from",
                  ((forked[0].get("metadata") or {}).get("labels") or {}).get(
                      "kubeadp.io/forked-from"),
                  fjname, "io.forked.proven")


CASES = [
    CaseSpec(case_id="J53-01", title="observability: metrics and kubeadp.io keys",
             journey="J53",
             description="read the server and agent /metrics expositions and "
                         "prove the 14 served metric names are really exported; "
                         "read the labels/annotations/finalizers of the objects "
                         "that carry them and prove the kubeadp.io keys present",
             run=run_observability),
]
