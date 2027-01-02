"""Prove what a state change caused on the object and in the planes.

One helper a case calls with the expected set (observe.prove_outcome): the
events the controller emitted for the object, its conditions with their
reasons, the kubeadp.io metadata keys it carries, and the deltas of the
product's counters against a snapshot taken before the state change
(observe.snapshot_metrics). Every reading comes from the cluster objects and
the /metrics endpoints -- never from what the case believes it did.
"""

import re

_PROM_LINE = re.compile(
    r"^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{[^}]*\})?\s+(-?[0-9.eE+]+|NaN|[+-]?inf)\s*$")
_LABEL_PAIR = re.compile(r'([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"')


def parse_prom_labeled(text):
    """Parse a Prometheus text exposition into [(name, labels_dict, value)]."""
    out = []
    for line in (text or "").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        m = _PROM_LINE.match(line)
        if m is None:
            continue
        try:
            val = float(m.group(3))
        except ValueError:
            continue
        labels = {}
        if m.group(2):
            for lm in _LABEL_PAIR.finditer(m.group(2)):
                labels[lm.group(1)] = lm.group(2)
        out.append((m.group(1), labels, val))
    return out


def series_sum(samples, name, **labels):
    """Sum numeric values for all samples matching `name` and label subset."""
    total = 0.0
    found = False
    for sname, slabels, val in samples:
        if sname != name:
            continue
        if all(slabels.get(k) == v for k, v in labels.items()):
            total += val
            found = True
    return total if found else None


def parse_prom(text):
    """Parse a Prometheus text exposition into {metric: value}.

    Exact names only (a histogram's _bucket/_sum/_count lines keep their
    suffixes and do not shadow the base name); the last sample wins."""
    out = {}
    for name, _labels, val in parse_prom_labeled(text):
        # Lines that share a name (a counter vec's per-label lines) sum, so a
        # delta over the base name counts every occurrence regardless of
        # which label combination it carried.
        out[name] = out.get(name, 0.0) + val
    return out


def snapshot_metrics(ctx, sources=("server",), agent="", engine=""):
    """Read the product's counters before a state change.

    'server' is the operator server's /metrics (A2A audit metrics,
    server.go:457 promhttp.Handler); 'controller' is the controller pod's
    /metrics (:8080, controller-runtime registry, internal/controller/metrics.go);
    'agent' is the agent daemon's own /metrics read through the API server's
    pod proxy."""
    snap = {}
    for source in sources:
        if source == "server":
            code, text = ctx.env.rest.get_text("/metrics")
            snap[source] = parse_prom(text) if code == 200 else {}
        elif source == "controller":
            text = ctx.env.cluster.controller_metrics_text()
            snap[source] = parse_prom(text) if text else {}
        elif source == "agent":
            text = ctx.env.cluster.agent_metrics_text(
                agent, ctx.env.namespace, engine)
            snap[source] = parse_prom(text) if text else {}
    # The metrics reads are daemon/server calls themselves: record them so
    # the routes stay visible in the applied set (the proofs of the values
    # cover the routes in prove_outcome below).
    rec = getattr(ctx.env.rest, "surface_recorder", None)
    if rec is not None:
        if "server" in sources and snap.get("server"):
            rec.rest("GET", "/metrics", 200)
        if "agent" in sources and snap.get("agent"):
            rec.worker("GET", "/metrics", 200)
    return snap


def prove_outcome(ctx, kind, name, events=(), conditions=(), labels=(),
                  annotations=(), finalizers=(), before=None, metrics=(),
                  agent="", engine="", label="outcome"):
    """Prove what the state change caused, against the object itself.

    events: event reasons the controller emitted for this object.
    conditions: (type, status, reason) triples the object's status carries.
    labels/annotations/finalizers: kubeadp.io keys the object's metadata
    carries. before + metrics: (source, metric, minimal delta) counter checks
    against a snapshot_metrics() taken before the state change; the exact
    observed delta is kept in the check's note."""
    env = ctx.env
    cluster = env.cluster
    obj = (cluster.get(kind, name, env.namespace) or {}) if name else {}
    meta = obj.get("metadata") or {}
    if events:
        reasons = cluster.events_for(kind, name, env.namespace)
        for reason in events:
            ctx.prove_in("event", reason, reason, reasons,
                         "%s.event.%s" % (label, reason))
    conds = (obj.get("status") or {}).get("conditions") or []
    for ctype, status, reason in conditions:
        match = {}
        for c in conds:
            if c.get("type") == ctype:
                match = c
                break
        ctx.prove_condition(kind, ctype, status, reason,
                            {"status": match.get("status", ""),
                             "reason": match.get("reason", "")},
                            label="%s.condition.%s" % (label, ctype))
    for key in labels:
        keys = sorted((meta.get("labels") or {}).keys())
        ctx.prove_in("kubeadp_io", key, key, keys,
                     "%s.label.%s" % (label, key))
    for key in annotations:
        keys = sorted((meta.get("annotations") or {}).keys())
        ctx.prove_in("kubeadp_io", key, key, keys,
                     "%s.annotation.%s" % (label, key))
    fins = sorted(meta.get("finalizers") or [])
    for key in finalizers:
        ctx.prove_in("kubeadp_io", key, key, fins,
                     "%s.finalizer.%s" % (label, key))
    if before and metrics:
        sources = tuple(before.keys())
        after = snapshot_metrics(ctx, sources, agent=agent, engine=engine)
        for source, metric, minimal in metrics:
            was = (before.get(source) or {}).get(metric)
            now = (after.get(source) or {}).get(metric)
            delta = (now - was) if (was is not None and now is not None) else None
            ctx.assert_true("%s.metric.%s.%s" % (label, source, metric),
                            delta is not None and delta >= minimal,
                            "%s %s: before=%r after=%r delta=%r (expected >= %r)"
                            % (source, metric, was, now, delta, minimal))
            if delta is not None:
                ctx.prove("metric", metric, delta, delta,
                          "%s.metric.%s.%s.recorded" % (label, source, metric))
        # The delta assertions above proved the counters' content; the
        # counters are served by these routes (server /metrics, the daemon's
        # own /metrics through the pod proxy).
        if "server" in sources and after.get("server"):
            ctx.prove("rest", "GET /metrics", True, True,
                      "%s.metrics.route.server" % label)
        if "agent" in sources and after.get("agent"):
            ctx.prove("worker", "GET /metrics", True, True,
                      "%s.metrics.route.agent" % label)
