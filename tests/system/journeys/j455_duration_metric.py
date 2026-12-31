"""Journey J455: the controller's job duration metric.

kubeadp_job_duration_seconds is a histogram the controller exposes on its
metrics endpoint (internal/controller/metrics.go:21, controller flag
--metrics-bind-address=:8080). A finished run must move the histogram's
count. The metric is read before and after the run through the API server's
pod proxy and the difference is the proof.
"""

from __future__ import annotations

import observe
from framework import CaseSpec
from lib.wait import poll_until

ENGINES = ["opencode"]
_METRIC = "kubeadp_job_duration_seconds_count"


def _controller_metrics(ctx):
    cluster = ctx.env.cluster
    cns, deployment = cluster.controller_ref()
    pod = cluster.deployment_pod(cns, deployment)
    ctx.assert_eq("j455.controller.pod", pod not in ("", None), True,
                  detail="no controller pod for deployment %s" % deployment)
    return observe.parse_prom(cluster.metrics_text(pod, cns, 8080))


def run_duration_metric(ctx, engine):
    """One finished run moves the duration histogram."""
    ns = ctx.env.namespace
    before = _controller_metrics(ctx)
    base = before.get(_METRIC, 0.0)

    job = ctx.env.create_job(
        "J455-01", engine, "noop", "j455 duration metric",
        wait_terminal=True)

    delta = 0.0
    try:
        def _moved():
            nonlocal delta
            after = _controller_metrics(ctx)
            delta = after.get(_METRIC, 0.0) - base
            return delta if delta >= 1.0 else None
        poll_until(_moved, timeout=180.0, interval=5.0,
                   desc="duration histogram count moves")
    except TimeoutError:
        after = _controller_metrics(ctx)
        delta = after.get(_METRIC, 0.0) - base

    ctx.assert_eq("j455.duration.count", delta >= 1.0, True,
                  detail="%s moved by %s (before=%s)" % (_METRIC, delta, base))
    ctx.prove('metric', 'kubeadp_job_duration_seconds', delta >= 1.0, True,
              label="j455.duration.effect")


CASES = [
    CaseSpec("J455-01", "a finished run moves the duration histogram",
             "metrics", "kubeadp_job_duration_seconds counts the run",
             run=run_duration_metric),
]
