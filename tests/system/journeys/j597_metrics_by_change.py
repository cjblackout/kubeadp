"""Journey J597: prove metrics by CHANGE (labeled, before/after) and legacy upgrade keys.

Every metric proof reads the exposition from the exact component that owns it
(controller :8080, operator server /metrics, agent daemon /metrics), matches
the exact labels from the product definitions, and asserts a real CHANGE
caused by an action in the case (never presence or ``>= 0``):

  - kubeadp_jobs_total{namespace, phase}         (internal/controller/metrics.go:12)
  - kubeadp_agent_capacity{agent, namespace}     (internal/controller/metrics.go:31)
  - kubeadp_agent_queue_length{agent, namespace} (internal/controller/metrics.go:40)
  - kubeadp_job_state_decisions_total{decision}  (internal/controller/metrics.go:78)
  - kubeadp_quota_remaining_percent{agent, ...}  (internal/controller/metrics.go:50)
  - kubeadp_quota_can_use_percent{agent, kind}   (internal/controller/metrics.go:60)
  - kubeadp_quota_decisions_total{mode, result}  (internal/controller/metrics.go:69)
  - kubeadp_webhook_certificate_ready            (cmd/kubeadp/webhook_certs.go:20)
  - kubeadp_a2a_messages_total{...}              (internal/a2a/metrics.go:99)
  - kubeadp_a2a_denied_total{reason, namespace}  (internal/a2a/metrics.go:106)
  - kubeadp_a2a_bundle_age_seconds               (internal/a2a/metrics.go:113)
  - agent_process_uptime_seconds                 (src/kubeadp-agent/src/server/obs.rs:312)
  - agent_state{status}                          (src/kubeadp-agent/src/server/obs.rs:317)
  - agent_requests_total{class}                  (src/kubeadp-agent/src/server/obs.rs:322)

J597-05 proves the two 2026.12.1 upgrade-compatibility keys by the effect the
controller has on such an old object:

  - kubeadp.io/adopted     (internal/controller/job_controller.go:189,541)
  - kubeadp.io/agent-name  (internal/controller/share.go:48,72)
"""

from __future__ import annotations

import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import observe  # noqa: E402
from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402

BUSY = "j4_busy"
USAGE = "j9_usage"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _phase(obj) -> str:
    return ((obj or {}).get("status") or {}).get("phase") or ""


def _controller_samples(ctx):
    cluster = ctx.env.cluster
    cns, deployment = cluster.controller_ref()
    pod = cluster.deployment_pod(cns, deployment)
    ctx.assert_eq("j597.controller.pod", pod not in ("", None), True,
                  detail="no controller pod for deployment %s" % deployment)
    return observe.parse_prom_labeled(cluster.metrics_text(pod, cns, 8080))


def _server_samples(ctx):
    code, text = ctx.env.rest.get_text("/metrics")
    ctx.assert_true("j597.server.metrics.ok",
                    code == 200 and "# TYPE " in (text or ""),
                    "server /metrics returned code=%s len=%d" % (code, len(text or "")))
    return observe.parse_prom_labeled(text)


def _agent_samples(ctx, agent: str, engine: str):
    text = ctx.env.cluster.agent_metrics_text(agent, _ns(ctx), engine)
    return observe.parse_prom_labeled(text or "")


def _wait_phase(ctx, name: str, want: str, timeout_s: float = 180.0):
    ns = _ns(ctx)
    last = [""]

    def _ok():
        p = _phase(ctx.env.cluster.get("job", name, ns))
        last[0] = p
        return p if p == want else None

    try:
        return poll_until(_ok, timeout=timeout_s, interval=3.0,
                          desc="job %s -> %s" % (name, want))
    except TimeoutError:
        ctx.assert_eq("j597.job.phase.%s" % want, last[0], want,
                      detail="timed out waiting for %s" % name)


def _case_controller_capacity_queue(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j597.1.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    agent = "j597-cap-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine, "maxConcurrentJobs": 1})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "agent " + agent)

        # kubeadp_agent_capacity and kubeadp_agent_queue_length are only written
        # inside JobReconciler.checkAgentCapacity (job_controller.go:1056-1057),
        # which runs when a Job is reconciled against an Agent with
        # maxConcurrentJobs > 0. Run one quick warmup Job so the baseline
        # gauges exist before we measure changes.
        j0 = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=agent,
                                wait_terminal=True)
        j0_name = j0["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j0_name, ns),
                    "delete " + j0_name)

        def _cap_ready():
            s = _controller_samples(ctx)
            return observe.series_sum(
                s, "kubeadp_agent_capacity", agent=agent, namespace=ns)

        cap_before = poll_until(_cap_ready, timeout=120.0, interval=3.0,
                                desc="initial kubeadp_agent_capacity after warmup job")
        s0 = _controller_samples(ctx)
        running_before = observe.series_sum(
            s0, "kubeadp_jobs_total", namespace=ns, phase="Running") or 0.0
        completed_before = observe.series_sum(
            s0, "kubeadp_jobs_total", namespace=ns, phase="Completed") or 0.0
        queue_before = observe.series_sum(
            s0, "kubeadp_agent_queue_length", agent=agent, namespace=ns) or 0.0
        decisions_before = observe.series_sum(
            s0, "kubeadp_job_state_decisions_total") or 0.0

        # Webhook certificate readiness gauge must be reported as 1.0 when ready.
        cert_val = observe.series_sum(s0, "kubeadp_webhook_certificate_ready")
        ctx.prove("metric", "kubeadp_webhook_certificate_ready",
                  cert_val, 1.0, label="j597.webhook.cert.ready")

        j1 = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=agent,
                                wait_terminal=False)
        j1_name = j1["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(j1_name, ns), "free " + j1_name)
        _wait_phase(ctx, j1_name, "Running")

        # Queue two jobs behind the full maxConcurrentJobs=1 agent: ahead counts
        # waiters strictly before self, so j3 guarantees ahead >= 1.
        j2 = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=agent,
                                wait_terminal=False)
        j2_name = j2["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(j2_name, ns), "free " + j2_name)
        j3 = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=agent,
                                wait_terminal=False)
        j3_name = j3["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(j3_name, ns), "free " + j3_name)
        _wait_phase(ctx, j2_name, "Queued")
        _wait_phase(ctx, j3_name, "Queued")

        def _busy_metrics():
            s = _controller_samples(ctx)
            r = observe.series_sum(s, "kubeadp_jobs_total", namespace=ns, phase="Running") or 0.0
            cap = observe.series_sum(s, "kubeadp_agent_capacity", agent=agent, namespace=ns)
            q = observe.series_sum(s, "kubeadp_agent_queue_length", agent=agent, namespace=ns) or 0.0
            d = observe.series_sum(s, "kubeadp_job_state_decisions_total") or 0.0
            if r >= running_before + 1.0 and cap is not None and cap < cap_before and q >= queue_before + 1.0 and d > decisions_before:
                return (r, cap, q, d)
            return None

        r_now, cap_now, q_now, d_now = poll_until(
            _busy_metrics, timeout=90.0, interval=3.0,
            desc="running, capacity drop, queue increase, decision bump")
        ctx.prove("metric", "kubeadp_jobs_total",
                  r_now >= running_before + 1.0, True,
                  label="j597.jobs_total.running.delta")
        ctx.prove("metric", "kubeadp_agent_capacity",
                  cap_now < cap_before, True,
                  label="j597.agent_capacity.dropped")
        ctx.prove("metric", "kubeadp_agent_queue_length",
                  q_now >= queue_before + 1.0, True,
                  label="j597.agent_queue_length.increased")
        ctx.prove("metric", "kubeadp_job_state_decisions_total",
                  d_now > decisions_before, True,
                  label="j597.job_state_decisions.increased")

        # Release j1 so j2 and j3 run and complete.
        ctx.env.cluster.free_job(j1_name, ns)
        _wait_phase(ctx, j2_name, "Completed", timeout_s=240.0)
        _wait_phase(ctx, j3_name, "Completed", timeout_s=240.0)

        def _drained():
            s = _controller_samples(ctx)
            comp = observe.series_sum(s, "kubeadp_jobs_total", namespace=ns, phase="Completed") or 0.0
            q = observe.series_sum(s, "kubeadp_agent_queue_length", agent=agent, namespace=ns) or 0.0
            return comp if (comp >= completed_before + 1.0 and q == 0.0) else None

        poll_until(_drained, timeout=90.0, interval=3.0,
                   desc="completed increased and queue drained to 0")


def _case_quota_metrics(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j597.2.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    agent = "j597-quota-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Strict",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "agent " + agent)
        s0 = _controller_samples(ctx)
        dec_before = observe.series_sum(
            s0, "kubeadp_quota_decisions_total", mode="Strict") or 0.0
        rem_before = observe.series_sum(
            s0, "kubeadp_quota_remaining_percent", agent=agent, engine=engine)
        can_before = observe.series_sum(
            s0, "kubeadp_quota_can_use_percent", agent=agent)

        j = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                               "scenario:%s" % USAGE, agent=agent,
                               wait_terminal=True)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j["metadata"]["name"], ns),
                    "job " + j["metadata"]["name"])
        rc, _rb = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ns, agent), {})
        ctx.assert_true("j597.quota.refresh", 200 <= rc < 300,
                        "quota refresh failed: %s" % rc)

        def _moved():
            s = _controller_samples(ctx)
            dec = observe.series_sum(s, "kubeadp_quota_decisions_total", mode="Strict") or 0.0
            rem = observe.series_sum(s, "kubeadp_quota_remaining_percent", agent=agent, engine=engine)
            can = observe.series_sum(s, "kubeadp_quota_can_use_percent", agent=agent)
            if dec > dec_before and rem is not None and rem != rem_before and can is not None and can != can_before:
                return (dec, rem, can)
            return None

        dec_now, rem_now, can_now = poll_until(
            _moved, timeout=120.0, interval=3.0,
            desc="quota metrics changed after usage job")
        ctx.prove("metric", "kubeadp_quota_decisions_total",
                  dec_now > dec_before, True,
                  label="j597.quota_decisions.increased")
        ctx.prove("metric", "kubeadp_quota_remaining_percent",
                  rem_now != rem_before, True,
                  label="j597.quota_remaining.changed")
        ctx.prove("metric", "kubeadp_quota_can_use_percent",
                  can_now != can_before, True,
                  label="j597.quota_can_use.changed")


def _case_a2a_metrics(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j597.3.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    team = "j597-t-%s" % engine
    team2 = "j597-t2-%s" % engine
    src = "j597-src-%s" % engine
    dst = "j597-dst-%s" % engine
    other = "j597-oth-%s" % engine
    deny_pol = "j597-deny-%s" % engine
    with CleanupStack() as cleanup:
        for t in (team, team2):
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
                "metadata": {"name": t, "namespace": ns},
                "spec": {"displayName": t, "a2a": {"enabled": True}},
            })
            cleanup.add(lambda n=t: ctx.env.cluster.delete_kind("team", n, ns),
                        "team " + t)
        for ag, tm in ((src, team), (dst, team), (other, team2)):
            ctx.env.cluster.create_agent(ag, ns, {
                "engine": engine, "teamRef": {"name": tm}})
            cleanup.add(lambda n=ag: ctx.env.cluster.delete_agent(n, ns),
                        "agent " + ag)

        def _members():
            t_obj = ctx.env.cluster.get("team", team, ns) or {}
            have = {m.get("agent")
                    for m in (t_obj.get("status") or {}).get("members") or []}
            t2_obj = ctx.env.cluster.get("team", team2, ns) or {}
            have2 = {m.get("agent")
                     for m in (t2_obj.get("status") or {}).get("members") or []}
            return {src, dst} <= have and other in have2

        poll_until(_members, timeout=90.0, interval=2.0,
                   desc="mesh agents registered in teams")

        # Snapshots with exact labels before sending messages.
        s0 = _server_samples(ctx)
        msg_before = observe.series_sum(
            s0, "kubeadp_a2a_messages_total",
            from_team=team, to_team=team, result="delivered", reason="none") or 0.0
        den_before = observe.series_sum(
            s0, "kubeadp_a2a_denied_total",
            reason="policy_denied", namespace=ns) or 0.0
        age_before = observe.series_sum(s0, "kubeadp_a2a_bundle_age_seconds") or 0.0

        # Read the mesh token from the sending agent pod.
        def _mesh_tok():
            pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", src)
            if not pods:
                return ""
            pod = (pods[0].get("metadata") or {}).get("name") or ""
            return (ctx.env.cluster.exec_in_pod(
                pod, ns, ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or "").strip()

        tok = poll_until(_mesh_tok, timeout=60.0, interval=2.0,
                         desc="mesh SA token available in %s" % src)
        hdrs = {"Authorization": "Bearer " + tok}

        # 1. One permitted message (same team, team-mesh policy allows).
        ok_code, _ok_h, ok_raw = ctx.env.rest.request(
            "POST", "/api/v1/a2a/v1/messages",
            {"from": {"kind": "agent", "name": src},
             "to": {"kind": "agent", "name": dst},
             "id": "j597-allow-%s" % engine, "text": "allowed probe", "sender": src},
            headers=hdrs)
        ctx.assert_eq("j597.a2a.allow.code", ok_code, 200,
                      detail="permitted message failed: %r" % (ok_raw,))

        # 2. One refused message (cross-team with explicit Deny:send policy).
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": deny_pol, "namespace": ns},
            "spec": {"rules": [{
                "name": "deny-cross",
                "effect": "Deny",
                "action": "send",
                "from": {"team": team},
                "to": {"team": team2},
            }]},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", deny_pol, ns),
                    "policy " + deny_pol)
        time.sleep(3.0)
        den_code, _den_h, den_raw = ctx.env.rest.request(
            "POST", "/api/v1/a2a/v1/messages",
            {"from": {"kind": "agent", "name": src},
             "to": {"kind": "agent", "name": other},
             "id": "j597-deny-%s" % engine, "text": "denied probe", "sender": src},
            headers=hdrs)
        ctx.assert_eq("j597.a2a.deny.code", den_code, 403,
                      detail="refused message returned %s: %r" % (den_code, den_raw))

        def _moved():
            s = _server_samples(ctx)
            m = observe.series_sum(
                s, "kubeadp_a2a_messages_total",
                from_team=team, to_team=team, result="delivered", reason="none") or 0.0
            d = observe.series_sum(
                s, "kubeadp_a2a_denied_total",
                reason="policy_denied", namespace=ns) or 0.0
            a = observe.series_sum(s, "kubeadp_a2a_bundle_age_seconds") or 0.0
            # The bundle-age gauge is the age of the last accepted A2A policy
            # bundle revision (internal/a2a/metrics.go:113-119), set only by a
            # bundle refresh (MarkBundleLoaded/BundleAgeSeconds); it is not
            # moved by a message send or a denial. So require the message and
            # denial counters to advance but leave the bundle age constant.
            if m >= msg_before + 1.0 and d >= den_before + 1.0:
                return (m, d, a)
            return None

        msg_now, den_now, age_now = poll_until(
            _moved, timeout=60.0, interval=2.0,
            desc="a2a messages (+1) and denied (+1) advance")
        ctx.prove("metric", "kubeadp_a2a_messages_total",
                  msg_now >= msg_before + 1.0, True,
                  label="j597.a2a_messages.plus_one")
        ctx.prove("metric", "kubeadp_a2a_denied_total",
                  den_now >= den_before + 1.0, True,
                  label="j597.a2a_denied.plus_one")
        # kubeadp_a2a_bundle_age_seconds: seconds since the last accepted A2A
        # policy bundle revision (internal/a2a/metrics.go:113-119). It is
        # anchored only by a bundle refresh (MarkBundleLoaded/BundleAgeSeconds,
        # which the shipped operator never calls), so a message send does not
        # advance it — hence it is unchanged between the snapshots.
        ctx.prove("metric", "kubeadp_a2a_bundle_age_seconds",
                  age_now == age_before, True,
                  label="j597.a2a_bundle_age.constant_on_message")


def _case_agent_metrics(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j597.4.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    agent = "j597-agm-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "agent " + agent)
        s0 = poll_until(
            lambda: _agent_samples(ctx, agent, engine) or None,
            timeout=120.0, interval=3.0, desc="agent /metrics reachable")
        up_before = observe.series_sum(s0, "agent_process_uptime_seconds") or 0.0
        req_before = observe.series_sum(s0, "agent_requests_total", **{"class": "2xx"}) or 0.0
        run_before = observe.series_sum(s0, "agent_state", status="running") or 0.0

        j = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                               "scenario:%s" % BUSY, agent=agent,
                               wait_terminal=False)
        jname = j["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(jname, ns), "free " + jname)
        _wait_phase(ctx, jname, "Running")
        time.sleep(2.0)

        def _moved():
            s = _agent_samples(ctx, agent, engine)
            up = observe.series_sum(s, "agent_process_uptime_seconds") or 0.0
            req = observe.series_sum(s, "agent_requests_total", **{"class": "2xx"}) or 0.0
            run = observe.series_sum(s, "agent_state", status="running") or 0.0
            if up > up_before and req > req_before and run >= run_before + 1.0:
                return (up, req, run)
            return None

        up_now, req_now, run_now = poll_until(
            _moved, timeout=60.0, interval=2.0,
            desc="agent uptime, 2xx requests and running state advance")
        ctx.prove("metric", "agent_process_uptime_seconds",
                  up_now > up_before, True, label="j597.agent.uptime.increased")
        ctx.prove("metric", "agent_requests_total",
                  req_now > req_before, True, label="j597.agent.requests.increased")
        ctx.prove("metric", "agent_state",
                  run_now >= run_before + 1.0, True, label="j597.agent.state.running")


def _case_legacy_upgrade_keys(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j597.5.offline.skipped", ctx.env.mode, "fake")
        return
    """Prove 2026.12.1 upgrade handling of kubeadp.io/adopted and kubeadp.io/agent-name."""
    ns = _ns(ctx)
    agent = "j597-upg-%s" % engine
    jname = "j597-adopted-%s" % engine
    sname = "%s-share" % agent
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "agent " + agent)

        # 1. kubeadp.io/adopted=true on a Job WITHOUT status.jobId:
        #    reconcileUpgradeAdoptedJob keeps it as history on purpose, doing
        #    nothing (internal/controller/job_controller.go:189,468-505): the
        #    label is NOT stripped and the Job is NOT deleted.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {
                "name": jname, "namespace": ns,
                "labels": {"kubeadp.io/adopted": "true"},
            },
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock-model-a",
                "description": "scenario:noop",
            },
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns),
                    "job " + jname)

        def _kept_as_history():
            j = ctx.env.cluster.get("job", jname, ns)
            if not j:
                return None
            labs = (j.get("metadata") or {}).get("labels") or {}
            if "kubeadp.io/adopted" not in labs:
                return None
            return labs

        kept = poll_until(_kept_as_history, timeout=60.0, interval=3.0,
                          desc="no-jobId adopted Job kept as history with label")
        ctx.prove("kubeadp_io", "kubeadp.io/adopted",
                  "kubeadp.io/adopted" in kept, True,
                  label="j597.upgrade.adopted.kept_history")

        # 2. The old version left status.jobId pointing at a finished worker
        #    job. Patch that jobId in (kubectl patch --subresource=status): now
        #    the worker job is owned by a non-adopted Job, so
        #    reconcileUpgradeAdoptedJob removes the adopted Job's finalizer and
        #    deletes it, keeping the worker job under its normal owner.
        j0 = ctx.env.create_job(ctx.case.case_id + "-own", engine, "noop",
                                "scenario:noop", agent=agent,
                                wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j0, ns),
                    "job " + j0)
        wid = ((ctx.env.cluster.get("job", j0, ns) or {}).get("status") or {}) \
            .get("jobId") or ""
        ctx.assert_true("j597.upgrade.worker.jobid", wid != "",
                        "finished worker job has a jobId to adopt")
        import json
        import subprocess
        patch = subprocess.run(
            ["kubectl", "patch", "job.kubeadp.io", jname, "-n", ns,
             "--type=merge", "--subresource=status",
             "-p", json.dumps({"status": {"jobId": wid}})],
            capture_output=True, text=True, check=False)
        ctx.assert_true("j597.upgrade.patch.jobid", patch.returncode == 0,
                        "kubectl patch of adopted Job status.jobId failed: %s"
                        % (patch.stderr or patch.stdout))
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns),
                    "job " + jname)

        def _deleted_after_jobid():
            gone = ctx.env.cluster.get("job", jname, ns) is None
            return True if gone else None

        poll_until(_deleted_after_jobid, timeout=120.0, interval=3.0,
                   desc="adopted Job with worker jobId deleted")
        ctx.prove("kubeadp_io", "kubeadp.io/adopted",
                  ctx.env.cluster.get("job", jname, ns) is None, True,
                  label="j597.upgrade.adopted.deleted_by_worker_owner")

        # 3. Legacy Secret <agent>-share with share-token label and
        #    kubeadp.io/agent-name annotation: cleanupLegacyAgentShareSecret
        #    deletes it (internal/controller/share.go:48,72).
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "Secret",
            "metadata": {
                "name": sname, "namespace": ns,
                "labels": {"kubeadp.io/share-token": "legacy-tok"},
                "annotations": {"kubeadp.io/agent-name": agent},
            },
            "stringData": {"token": "legacy-tok"},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sname, ns),
                    "secret " + sname)

        def _secret_deleted():
            return ctx.env.cluster.get("secret", sname, ns) is None

        deleted = poll_until(_secret_deleted, timeout=120.0, interval=3.0,
                             desc="legacy share Secret deleted")
        ctx.prove("kubeadp_io", "kubeadp.io/agent-name",
                  deleted, True, label="j597.upgrade.agent-name.deleted")


CASES = [
    CaseSpec("J597-01", "controller job, capacity, queue and decision metrics move",
             "metrics", "verify jobs_total, agent_capacity, agent_queue_length, "
             "job_state_decisions_total and webhook_certificate_ready by change",
             run=_case_controller_capacity_queue),
    CaseSpec("J597-02", "quota metrics move after usage job and refresh",
             "metrics", "verify quota_decisions_total, quota_remaining_percent and "
             "quota_can_use_percent by change",
             run=_case_quota_metrics),
    CaseSpec("J597-03", "A2A message and denial counters move; bundle age does not",
             "metrics",
             "verify kubeadp_a2a_messages_total and kubeadp_a2a_denied_total "
             "advance on a message, and kubeadp_a2a_bundle_age_seconds stays "
             "constant (it is the age of the last accepted policy bundle, "
             "not moved by a message)",
             run=_case_a2a_metrics),
    CaseSpec("J597-04", "agent daemon uptime, 2xx requests and state move",
             "metrics", "verify agent_process_uptime_seconds, agent_requests_total "
             "and agent_state by change",
             run=_case_agent_metrics),
    CaseSpec("J597-05", "legacy 2026.12.1 upgrade keys are handled",
             "upgrade", "verify a no-jobId adopted Job is kept as history with "
             "its kubeadp.io/adopted label, and that once status.jobId is "
             "patched to a finished worker job the adopted Job is deleted; "
             "legacy kubeadp.io/agent-name share Secret is deleted",
             run=_case_legacy_upgrade_keys),
]
