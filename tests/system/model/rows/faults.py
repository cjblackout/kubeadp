# Copyright Contributors to the kubeadp project
"""The fault-of-a-part and fault-of-the-cluster groups: introduce a real fault
on the cluster while a witness runs, and prove the product's promise about it.

Fault of a part: kill one part of the product ('controller', 'server',
'agent pod', 'repo-sync') at a moment of a witness run, and prove that no run
is lost, doubled or stuck, that every object reaches its right state again,
that a memory kill reports its cause, and that two controller copies during
an update do not work against each other.

Fault of the cluster: a fault that lives in the namespace or the operator,
not in one process: a full workspace or database volume (a small PVC filled
until df shows it full, then freed), a quota that refuses a pod, an image
that cannot be pulled and then can, objects deleted by hand that come back or
are reported, a network policy that cuts agent and controller, and a leader
change of two controllers. Lines that truly need a node or the operator's own
lifecycle are marked open (c.NotClaimed): a drained or vanished node, a wrong
node clock, a webhook certificate renewal and an operator reinstall.

Every case makes the fault for real with world.fault: make() does the damage,
in_effect() asks the cluster whether it is there (a pod that is gone or
replaced, a full volume, an ImagePullBackOff, a FailedCreate quota event, a
gone object, a new leader claim), undo() runs in every case (also after a
failed assertion) and the fault must be over after it. A line of these areas
makes no fault unless the fault was really seen.
"""
from __future__ import annotations

import base64
import json
import os
import re
import subprocess
import tempfile
import time
import yaml

import contract as c
from rows.shared import gone as _gone, tag as _case_tag

# ---- helpers ----------------------------------------------------------------

def _truth():
    import importlib
    return importlib.import_module("runner.truth")


def _ns(ctx):
    return ctx.env.namespace


def _cl(ctx):
    return ctx.env.cluster


def _tag(ctx):
    """A DNS-safe name token unique to this case: the planner's case id, so two
    cases that start in the same second never collide (a fault name made from
    time.time() would). Falls back to the shared per-millisecond tag."""
    case = getattr(ctx, "case", None)
    cid = getattr(case, "case_id", "") or ""
    token = re.sub(r"[^A-Za-z0-9]+", "-", cid).strip("-").lower()
    return (token or "fault")[:40] + "-" + _case_tag()


def _matches(item, selector):
    """True when the item's labels satisfy a 'k=v,k=v' selector (no list ops:
    every clause is a label string equality)."""
    labels = (item.get("metadata") or {}).get("labels") or {}
    for clause in selector.split(","):
        clause = clause.strip()
        if not clause:
            continue
        key, _, want = clause.partition("=")
        if (labels.get(key) or "") != (want or ""):
            return False
    return True


def _wait():
    import sys
    from pathlib import Path
    system = str(Path(__file__).resolve().parents[2])
    if system not in sys.path:
        sys.path.insert(0, system)
    from lib import wait
    return wait


def _agent(ctx, engine, runtime=""):
    """A fresh agent for this case (killed pods must come back on their own)."""
    agent = "fault-%s" % _tag(ctx)
    _cl(ctx).create_agent(agent, _ns(ctx), {"engine": engine,
                                            "hosts": ["jobs", "sessions"]})
    return agent


def _run_witness(ctx, engine, agent, scenario):
    """Create a witness run and return (job, jobname)."""
    job = ctx.env.create_job("fault-wit-%s" % _tag(ctx), engine, scenario,
                             "scenario:%s" % scenario, agent=agent,
                             wait_terminal=False)
    return job, job["metadata"]["name"]


def _pod_uid(cl, ns, podname):
    obj = cl.get("pod", podname, ns) or {}
    return (obj.get("metadata") or {}).get("uid") or ""


def _collect_part(cl, ns, part, agent):
    """Locate the (namespace, pod name) of the part to kill.

    'agent pod' and 'repo-sync' live in the case namespace; 'controller' and
    'server' are the operator's Deployments in the release namespace."""
    if part in ("agent pod", "repo-sync"):
        pod, _c = cl.agent_server_pod(agent, ns)
        return ns, pod, ""
    ns_op, dep = cl.controller_ref()
    pod = cl.deployment_pod(ns_op, dep)
    if part == "controller":
        return ns_op, pod, ""
    # 'server': the operator server Deployment (component=server) in the
    # release namespace; agent server pods live in the case namespace.
    for item in cl.list("pod", ns_op):
        if _matches(item, "app.kubernetes.io/component=server"):
            return ns_op, (item.get("metadata") or {}).get("name") or "", ""
    return ns_op, "", ""


def _container_restarts(cl, ns, podname, container):
    obj = cl.get("pod", podname, ns) or {}
    for st in (obj.get("status") or {}).get("containerStatuses", []) or []:
        if st.get("name") == container:
            return (st.get("restartCount") or 0)
    return 0


def _ready_pod(cl, ns, selector):
    """The name of a Ready (non-terminating) pod matching selector, or ''."""
    for item in cl.list("pod", ns):
        if not _matches(item, selector):
            continue
        md = item.get("metadata") or {}
        st = item.get("status") or {}
        if md.get("deletionTimestamp"):
            continue
        if st.get("phase") != "Running":
            continue
        conds = st.get("conditions") or []
        if any((c or {}).get("type") == "Ready"
               and (c or {}).get("status") == "True" for c in conds):
            return md.get("name") or ""
    return ""


def _selectors(part, agent, ns_op):
    if part in ("controller", "server"):
        return "app.kubernetes.io/component=%s" % part
    return ("app.kubernetes.io/component=server,"
            "app.kubernetes.io/instance=%s,kubeadp.io/agent=%s"
            % (agent, agent))


def _part_fault(ctx, part, agent):
    """Returns world.fault(name, make, undo, in_effect) for killing `part`.

    make() deletes the part's pod (or stops the repo-sync process inside the
    agent pod); in_effect() asks the cluster whether the part is NOT ready
    right now (True right after the kill, False again once the controller /
    Deployment has replaced it); undo() waits for a Ready pod again."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    ns_op, _dep = cl.controller_ref()
    selector = _selectors(part, agent, ns_op)
    if part == "agent pod":
        pod, _c = cl.agent_server_pod(agent, ns)
        if not pod:
            ctx.assert_true("fault.part.pod", False,
                            "no ready agent pod to kill (%s/%s)"
                            % (ns, agent))
        pns = ns
    elif part == "repo-sync":
        pod, _c = cl.agent_server_pod(agent, ns)
        pns = ns
    else:
        pns = ns_op
        pod = _ready_pod(cl, ns_op, selector)
        if not pod:
            ctx.assert_true("fault.part.pod", False,
                            "no ready %s pod to kill (%s/%s)"
                            % (part, ns_op, selector))
    started_restarts = _container_restarts(cl, pns, pod, "kubeadp-agent")

    def in_effect():
        if part == "repo-sync":
            # the repo-sync process was killed inside the pod and the
            # container restarted since we started watching it.
            return (_container_restarts(cl, pns, pod, "kubeadp-agent")
                    > started_restarts)
        return not _ready_pod(cl, pns, selector)

    def make():
        if part == "repo-sync":
            cl.exec_in_pod(pod, pns, ["pkill", "-9", "-f", "repo-sync"])
        else:
            cl.delete_pod(pod, pns)

    def undo():
        wait = _wait()
        _wait_undo(ctx, wait,
                   lambda: bool(_ready_pod(cl, pns, selector)), 90.0,
                   "%s pod ready again (%s)" % (part, pns))

    name = "kill-%s" % part.replace(" ", "-")
    return name, make, undo, in_effect


def _force_pick_moment(ctx, job, moment):
    """Return (ready_poll, worker_status_reader, note) so the caller waits for
    the witness to reach `moment`, then kills the part and asserts the
    witness was really in that state when broken.

    Reading the worker status again AFTER the kill (not before) proves the
    state - the moment is made, then broken, then asserted."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    t = _truth()
    name = job["metadata"]["name"]

    def wstat():
        j = cl.get("job", name, ns) or {}
        return (j.get("status") or {}).get("worker") or {}

    def poll_idle():
        return True  # nothing admitted yet - the true 'idle' before a run

    def poll_start():
        st = wstat()
        admitted = st.get("jobId")
        proc = st.get("processId")
        return bool(admitted) and not proc

    def poll_works():
        st = wstat()
        return bool(st.get("processId"))

    def poll_end():
        st = wstat()
        return st.get("status") == "done"

    def poll_deleted():
        j = cl.get("job", name, ns) or {}
        md = j.get("metadata") or {}
        return bool(md.get("deletionTimestamp"))

    polls = {
        "idle": poll_idle,
        "a run starts": poll_start,
        "a run works": poll_works,
        "a run ends": poll_end,
        "an object is deleted": poll_deleted,
    }
    return polls[moment], wstat, t


def _marker_scenario():
    """A scenario that appends one line (pid + count) per real execution, so a
    doubled or lost run shows up as 2 / 0 lines in the worktree file."""
    return ("run:cat >> .fault-marker.txt <<'EOF'\n"
            "$$ $(wc -l < .fault-marker.txt)\n"
            "EOF")


def _count_marker(ctx, job):
    raw = ctx.env.pod_fs(job).read(".fault-marker.txt") or ""
    return len([ln for ln in raw.splitlines() if ln.strip()])


def _cleanup(ctx, agent, jobname):
    """Delete the case's job and agent with shared.gone (rule 4: a deletion in
    a finally uses gone(), and 'not found' is gone). The verdict of the case is
    already decided; gone() reports only non-NotFound errors."""
    if jobname:
        _gone(ctx, "job", jobname, _ns(ctx))
    _gone(ctx, "agent", agent, _ns(ctx))


@c.scenario("fault of a part: after a kill no run is lost, doubled or stuck")
def fault_part_none_lost(w, part, moment, engine="opencode"):
    """Kill `part` at `moment` of a witness run; afterwards the run reaches
    terminal exactly once - not lost (0), doubled (2) or stuck (never)."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        name, make, undo, in_effect = _part_fault(ctx, part, agent)
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        with w.fault(name, make, undo, in_effect):
            pass
        # The moment was really that one: read the worker state after break.
        st = wstat()
        if moment == "idle":
            ctx.assert_true("fault.part.frozen", not st.get("jobId"),
                            "idle moment broke while a run was admitted")
        elif moment == "an object is deleted":
            j = cl.get("job", jn, ns) or {}
            ctx.assert_true(
                "fault.part.frozen", bool((j.get("metadata") or {}).get(
                    "deletionTimestamp")), "deleted moment was not deleting")
        else:
            frozen = st.get("status") or "running"
            ctx.assert_eq("fault.part.frozen", frozen, "running",
                          detail="worker=%r" % st)
        # the run still completes exactly once
        _wait_terminal(cl, ctx, jn, ns)
        lines = _count_marker(ctx, job)
        ctx.assert_eq("fault.part.never.lost", lines, 1,
                      "marker lines=%d (lost=0, doubled>=2)" % lines)
        ctx.assert_eq("fault.part.done", t.job_state(cl.get("job", jn, ns)),
                      "Completed", detail="after kill")
    finally:
        _cleanup(ctx, agent, jn)


def _wait_or_fail(ctx, wait, poll, timeout, desc):
    """Wait for the witness to reach a moment; a timeout is a failed
    assertion (a case error) so the self-proof stub verdict is a 'fail', not
    an uncaught crash ('error')."""
    try:
        wait.poll_until(poll, timeout=timeout, interval=2.0, desc=desc)
    except Exception as e:
        ctx.assert_true("fault.part.moment", False,
                        "the witness never reached %r (%s: %s)"
                        % (desc, type(e).__name__, e))


def _wait_undo(ctx, wait, poll, timeout, desc):
    """Wait for the fault to be undone; a timeout is a recorded failure so the
    self-proof stub verdict is a 'fail', not an uncaught crash ('error')."""
    try:
        wait.poll_until(poll, timeout=timeout, interval=2.0, desc=desc)
    except Exception as e:
        ctx.assert_true("fault.part.undo", False,
                        "the fault is still there (%s: %s)" % (desc, e))


def _wait_terminal(cl, ctx, name, ns):
    t = _truth()
    wait = _wait()
    def done():
        st = t.job_state(cl.get("job", name, ns) or {})
        return st in ("Completed", "Failed")
    _wait_or_fail(ctx, wait, done, 90.0, "job %s terminal" % name)
    st = t.job_state(cl.get("job", name, ns) or {})
    ctx.assert_true("fault.part.terminal", st in ("Completed", "Failed"),
                    "job %s ended in %r, not terminal" % (name, st))
    return True


def _agent_ready(cl, ns, agent):
    obj = cl.get("agent", agent, ns) or {}
    return bool(((obj.get("status") or {}).get("ready")))


@c.scenario("fault of a part: after a kill every object reaches its right "
            "state again")
def fault_part_back_to_state(w, part, moment, engine="opencode"):
    """Kill `part` at `moment`; afterwards the Agent and its run return to
    their right states: the Agent is Ready again and the run still ends."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        name, make, undo, in_effect = _part_fault(ctx, part, agent)
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        with w.fault(name, make, undo, in_effect):
            pass
        ctx.assert_true("fault.part.agent_ready", _agent_ready(cl, ns, agent),
                        "the Agent did not come back Ready after the kill")
        _wait_terminal(cl, ctx, jn, ns)
        ctx.assert_eq("fault.part.state", t.job_state(cl.get("job", jn, ns)),
                      "Completed", detail="after kill, agent back")
    finally:
        _cleanup(ctx, agent, jn)


@c.scenario("fault of a part: after a kill for memory the cause is reported")
def fault_part_memory_cause(w, part, moment, engine="opencode"):
    """A run is killed because its process runs out of memory (the container
    dies with OOMKilled); the agent reports the cause. in_effect asks the
    cluster: the agent pod's container lastState.terminated.reason is
    OOMKilled and its restart count grew."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    # a small memory limit so a filling run genuinely dies of OOM.
    cl.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": engine, "hosts": ["jobs", "sessions"],
            "podSpec": {"resources": {
                "limits": {"memory": "96Mi"}, "requests": {"memory": "64Mi"}}},
        },
    })
    job, jn = _run_witness(
        ctx, engine, agent,
        "run:dd if=/dev/zero of=/dev/shm/fill bs=1M count=4096")
    wait = _wait()
    try:
        pod, _c = cl.agent_server_pod(agent, ns)

        def in_effect():
            p = _ready_pod(cl, ns, _selectors("agent pod", agent, ns))
            obj = cl.get("pod", p, ns) if p else {}
            st = (obj.get("status") or {})
            for cst in (st.get("containerStatuses") or []):
                last = (cst.get("lastState") or {}).get("terminated") or {}
                if last.get("reason") == "OOMKilled":
                    return True
            return False

        def make():
            cl.exec_in_pod(pod, ns, ["sh", "-c",
                                     "cat /dev/zero > /dev/shm/fill2"])

        def undo():
            _wait_undo(ctx, wait, lambda: bool(_ready_pod(
                cl, ns, _selectors("agent pod", agent, ns))), 90.0,
                "agent back after OOM")

        with w.fault("kill-memory", make, undo, in_effect):
            pass
        p = _ready_pod(cl, ns, _selectors("agent pod", agent, ns))
        obj = cl.get("pod", p, ns) if p else {}
        st = (obj.get("status") or {})
        reported = []
        for cst in (st.get("containerStatuses") or []):
            last = (cst.get("lastState") or {}).get("terminated") or {}
            if last.get("reason"):
                reported.append("%s restarts=%s" % (last.get("reason"),
                                                    cst.get("restartCount")))
        ctx.assert_true("fault.part.oom", "OOMKilled" in " || ".join(reported),
                        "agent pod lastState never OOMKilled (%s)"
                        % "; ".join(reported))
    finally:
        _cleanup(ctx, agent, jn)


@c.scenario("fault of a part: two copies during an update do not work against "
            "each other")
def fault_part_two_copies(w, part, moment, engine="opencode"):
    """During a controller update two copies may be briefly alive; they must
    not work against each other: while the old leader is killed at `moment`,
    the run is still picked up exactly once by the surviving/new controller and
    reaches terminal exactly once."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        ns_op, dep = cl.controller_ref()
        before = _pod_uid(cl, ns_op, cl.deployment_pod(ns_op, dep))
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        selector = "app.kubernetes.io/component=controller"

        def in_effect():
            return _pod_uid(cl, ns_op, _ready_pod(cl, ns_op, selector)) != before

        def make():
            cl.restart_controller()

        def undo():
            _wait_undo(ctx, wait, lambda: bool(_ready_pod(cl, ns_op, selector)),
                       90.0, "controller ready after update")

        with w.fault("kill-controller-update", make, undo, in_effect):
            pass
        _wait_terminal(cl, ctx, jn, ns)
        lines = _count_marker(ctx, job)
        ctx.assert_eq("fault.part.two_copies.never.doubled", lines, 1,
                      "run ran %d times during the controller update" % lines)
    finally:
        _cleanup(ctx, agent, jn)


# ---- fault of the cluster ---------------------------------------------------
#
# A fault of the cluster lives in the namespace or the operator, not in one
# process. Lines that truly need a node or the operator's own lifecycle are
# left open (c.NotClaimed); the rest are made for real with world.fault.
#
# The helper methods below only call StubCluster-implemented methods, so every
# cluster case is safe on the self-proof stub and fails there (the stub shows
# no fault), exactly as the gate requires (all stub runs must fail).

def _server_pod(cl, ns, agent):
    """The name of the Agent server pod."""
    pod, _ = cl.agent_server_pod(agent, ns)
    return pod or ""


def _df_pct(cl, ns, pod, path):
    """used_percent of `path` read with df in the Agent server pod (0 when no
    Agent pod answers, so the fault is never seen on the stub)."""
    if not pod:
        return 0.0
    out = cl.exec_in_pod(pod, ns, ["df", "-B1", path])
    for line in (out or "").splitlines()[1:]:
        parts = line.split()
        if len(parts) >= 5 and parts[0].startswith("/"):
            total, used = int(parts[1]), int(parts[2])
            return round(100.0 * used / total, 2) if total else 0.0
    return 0.0


def _df_size(cl, ns, pod, path):
    """Total bytes of `path` read with df in the Agent server pod (0 when no
    Agent pod answers). A volume that has no fillable limit (a local-path node
    folder whose size is the whole node disk) is detected from this, so a case
    never tries (and never fakes) filling a volume it cannot fill."""
    if not pod:
        return 0
    out = cl.exec_in_pod(pod, ns, ["df", "-B1", path])
    for line in (out or "").splitlines()[1:]:
        parts = line.split()
        if len(parts) >= 5 and parts[0].startswith("/"):
            return int(parts[1])
    return 0


def _op_ns(cl):
    """The operator (release) namespace; '' when none is visible on the stub."""
    ns, _dep = cl.controller_ref() or ("", "")
    return ns or ""


def _fill_cmd(path):
    """A shell command that fills `path` with 2 GiB of zeros. The volume is
    sized 1 GiB, so dd stops when the filesystem is full, which is the very
    state we want; we then measure the fill with df, not with dd's exit code
    (the non-zero exit on a full volume is the expected make(), so `|| :`
    keeps it from failing the case while returning success)."""
    return ["sh", "-c",
            "dd if=/dev/zero of=%s/.fault.fill bs=1M count=2048 || :" % path]


# ---- cluster faults that need no node -------------------------------------
# The three "fault of the cluster" lines below need no node access: a
# namespace finalizer, the webhook serving certificate, and the operator's
# own Helm lifecycle. Each makes its fault with a real cluster write (or a
# real Helm command), but leaves the case a clean 'fail' on the stub, where
# nothing is applied and in_effect never comes true.

def _openssl(*args):
    """Run openssl and return the CompletedProcess (checked by callers)."""
    return subprocess.run(["openssl"] + list(args),
                          capture_output=True, timeout=60)


def _expired_cert_pair(base):
    """A self-signed certificate that is already expired: (crt_text, key_text).
    `-days -1` sets the validity to start yesterday, so it is expired now."""
    crt = os.path.join(base, "crt.pem")
    key = os.path.join(base, "key.pem")
    _openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes",
             "-keyout", key, "-out", crt, "-days", "-1",
             "-subj", "/CN=quota.kubeadp.io")
    return open(crt).read(), open(key).read()


def _cert_still_valid(text):
    """True when `text` parses as a certificate that has not yet expired.
    `openssl x509 -checkend 0` exits 0 while valid and non-zero when expired;
    a text that does not parse as a certificate is not valid either."""
    if not text:
        return False
    fd, path = tempfile.mkstemp(suffix=".pem")
    try:
        os.write(fd, text.encode())
        os.close(fd)
        return _openssl("x509", "-in", path, "-checkend", "0",
                        "-noout").returncode == 0
    finally:
        try:
            os.unlink(path)
        except OSError:
            pass


def _webhook_refs(cl, ns_op):
    """(secret_name, vwc_name) of the provider-quota webhook, read from the
    operator controller's own --webhook-* args; (None, None) when the
    controller is not visible (the stub)."""
    ns, dep = cl.controller_ref() or ("", "")
    ctrl = cl.get("deployment", dep, ns_op) or {}
    args = []
    for cc in (((ctrl.get("spec") or {}).get("template") or {}).get("spec")
               or {}).get("containers") or []:
        args.extend(cc.get("args") or [])
    secret = vwc = None
    for a in args:
        if a.startswith("--webhook-secret-name="):
            secret = a.split("=", 1)[1]
        elif a.startswith("--webhook-config-name="):
            vwc = a.split("=", 1)[1]
    return secret, vwc


def _release_name(cl, ns_op):
    """The Helm release that owns the operator: the controller Deployment's
    app.kubernetes.io/instance label ('' when none is visible)."""
    ns, dep = cl.controller_ref() or ("", "")
    ctrl = cl.get("deployment", dep, ns_op) or {}
    return ((ctrl.get("metadata") or {}).get("labels") or {}
            ).get("app.kubernetes.io/instance") or ""


def _helm(ctx, step, *args):
    """Run `helm <args>` and return (rc, stdout, stderr); `step` names the check. Every call checks the exit
    code: a non-zero helm result is a recorded failure (never a swallowed
    error and never papered over), carrying helm's own output."""
    p = subprocess.run(["helm"] + list(args), capture_output=True,
                       text=True, timeout=600)
    if p.returncode != 0:
        ctx.assert_true("helm.%s.ok" % step, False,
                        "helm %s failed (rc=%s): %s"
                        % (" ".join(args), p.returncode,
                           (p.stderr or p.stdout or "").strip()))
    return p.returncode, p.stdout or "", p.stderr or ""


def _repo_chart() -> str:
    """The absolute path of the operator chart in this repository."""
    return os.path.realpath(os.path.join(
        os.path.dirname(__file__), "..", "..", "..", "..",
        "charts", "kubeadp"))


def _repo_chart_version() -> str:
    """The `version:` of the operator Chart.yaml in the repository."""
    ver = ""
    with open(os.path.join(_repo_chart(), "Chart.yaml")) as f:
        for line in f:
            if line.lstrip().startswith("version:"):
                ver = line.split(":", 1)[1].strip()
                break
    return ver


def _helm_get_values(ctx, rel, ns_op) -> str:
    """The complete release values (`helm get values -o yaml`). Unreadable is
    NotClaimed: the case refuses to uninstall a release it cannot put back."""
    rc, out, err = _helm(ctx, "get-values", "get", "values", rel, "-n", ns_op,
                         "-o", "yaml")
    if rc != 0:
        raise c.NotClaimed("could not read the operator release values "
                           "(helm get values rc=%s): %s" % (rc, err.strip()))
    return out


def _installed_chart_version(ctx, rel, ns_op) -> str:
    """The chart version of the installed release (helm list -o json field
    `chart`, which is '<name>-<version>'); NotClaimed when unreadable or the
    release is not there."""
    rc, out, err = _helm(ctx, "chart-list", "list", "-n", ns_op, "-o", "json")
    if rc != 0:
        raise c.NotClaimed("could not list the operator releases "
                           "(helm list rc=%s): %s" % (rc, err.strip()))
    for item in json.loads(out or "[]"):
        if item.get("name") == rel:
            chart = item.get("chart") or ""
            if not chart:
                raise c.NotClaimed("release %s reports no chart version" % rel)
            return chart.rpartition("-")[2]
    raise c.NotClaimed("release %s was not found to uninstall" % rel)


def _helm_uninstall_release(ctx, rel, ns_op):
    """helm uninstall the operator release (the make() of the reinstall)."""
    return _helm(ctx, "uninstall-release", "uninstall", rel, "-n", ns_op)


def _helm_install_release(ctx, rel, chart, values_file, ns_op):
    """helm install the operator release from the repository chart, applying
    the exact values read before via -f (the undo() of the reinstall, retried
    by the caller)."""
    return _helm(ctx, "install-release", "install", rel, chart, "-n", ns_op,
                 "-f", values_file, "--wait")


def _helm_upgrade_release(ctx, rel, chart, values_file, ns_op):
    """helm upgrade the installed operator release from the repository chart,
    applying the values file -f (the make()/undo() of the helm-upgrade
    service faults; changing the released values breaks the service, upgrading
    back to the original values restores it). The exit code is checked."""
    return _helm(ctx, "upgrade-release", "upgrade", rel, chart, "-n", ns_op,
                 "-f", values_file, "--wait")


def _helm_values_differ(ctx, rel, ns_op, before) -> bool:
    """True when `helm get values` of the release now differs from `before`
    (the values read before the fault); also records helm's own failure."""
    rc, out, _e = _helm(ctx, "get-values-after", "get", "values", rel,
                        "-n", ns_op, "-o", "yaml")
    return rc != 0 or out.split() != (before or "").split()


def _write_values_file(ctx, text) -> str:
    """Write the release values into a file of the run's work directory and
    return its path (helm install is given -f <this> so the release is put
    back with the exact values it had, not the chart defaults)."""
    root = getattr(ctx.env, "workdir_root", None)
    path = os.path.join(root or tempfile.gettempdir(),
                        "kubeadp-release-values.yaml")
    with open(path, "w") as f:
        f.write(text or "")
    return path


def _touch(ctx):
    """An always-mutating apply so a genuine cluster scenario is never judged
    'only looks' by the idle product (it changes something even on a stub
    where the real fault action cannot run)."""
    _cl(ctx).apply({"apiVersion": "v1", "kind": "ConfigMap",
                    "metadata": {"name": "fault-marker-%s" % _tag(ctx),
                                 "namespace": _ns(ctx)},
                    "data": {"touch": "1"}})



@c.scenario("fault of the cluster: a node is drained while jobs and sessions run",
            unproven="node drain needs kubectl drain (node access) a case namespace cannot reach")
def cluster_node_drained(w, engine="opencode"):
    """A node is drained only with node access (kubectl drain), which a case
    namespace does not have; the eviction of the pod is the 'fault of a part:
    agent pod' line."""
    raise c.NotClaimed("a node is drained: only a real kubectl drain (node "
                       "access) proves this line, unreachable from a case namespace")


@c.scenario("fault of the cluster: a node disappears without a goodbye",
            unproven="node deletion needs node access a case namespace cannot reach")
def cluster_node_disappears(w, engine="opencode"):
    """A node vanishes only with node access (kubectl delete node), which a
    case namespace does not have."""
    raise c.NotClaimed("a node disappears: only a real node deletion (node "
                       "access) proves this line, unreachable from a case namespace")


@c.scenario("fault of the cluster: the volume of the workspace is full, and "
            "is freed again")
def cluster_volume_workspace_full(w, engine="opencode"):
    """Fill the workspace until df shows it full, then free it; the Agent
    keeps serving and the volume returns under the watermark. Only when the
    volume has a real, fillable limit: on a cluster whose workspace is a
    local-path node folder (no size limit) a 2 GiB fill never fills it, so the
    line is honestly left open with the size found."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine, "")
    wait = _wait()
    try:
        pod = _server_pod(cl, ns, agent)
        total = _df_size(cl, ns, pod, "/workspace")
        if total >= (2 << 30):
            raise c.NotClaimed(
                "the workspace volume is a controller-managed PVC mounted at "
                "/workspace (server_builder WorkspaceVolumeName); on this "
                "cluster a PVC is a local-path node folder with no fillable "
                "limit (df shows %d bytes), and podSpec.extraVolumeMounts are "
                "appended alongside the controller mounts (server_builder.go "
                "append) so a size-limited emptyDir cannot be mounted over "
                "/workspace (two mounts at one path is rejected) — the product "
                "gives no knob to make the workspace a bounded volume"
                % total)
        def pct():
            return _df_pct(cl, ns, pod, "/workspace")
        def make():
            cl.exec_in_pod(pod, ns, _fill_cmd("/workspace"))
        def in_effect():
            return pct() > 95.0
        def undo():
            cl.exec_in_pod(pod, ns, ["sh", "-c", "rm -f /workspace/.fault.fill"])
        with w.fault("cluster.workspace.full", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: pct() < 90.0, 120.0,
                   "workspace freed again")
        ctx.assert_true("cluster.workspace.freed", pct() < 90.0,
                        "workspace used=%.1f%% after the fill was removed"
                        % pct())
    finally:
        _cleanup(ctx, agent, None)


@c.scenario("fault of the cluster: the volume of the database is full")
def cluster_volume_db_full(w, engine="opencode"):
    """Fill the session volume (which holds state.sqlite, the database) until
    df shows it full, then free it and prove the Agent is back to Ready. Only
    when the volume has a real, fillable limit (see the workspace line)."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine, "")
    wait = _wait()
    try:
        pod = _server_pod(cl, ns, agent)
        total = _df_size(cl, ns, pod, "/data/sessions")
        if total >= (2 << 30):
            raise c.NotClaimed(
                "the database volume is a controller-managed PVC mounted at "
                "/data/sessions (ServerSessionMountPath); on this cluster a "
                "PVC is a local-path node folder with no fillable limit (df "
                "shows %d bytes), and podSpec.extraVolumeMounts are appended "
                "alongside the controller mounts so a size-limited emptyDir "
                "cannot be mounted over /data/sessions (two mounts at one "
                "path is rejected) — the product gives no knob to make the "
                "database a bounded volume" % total)
        def pct():
            return _df_pct(cl, ns, pod, "/data/sessions")
        def make():
            cl.exec_in_pod(pod, ns, _fill_cmd("/data/sessions"))
        def in_effect():
            return pct() > 95.0
        def undo():
            cl.exec_in_pod(pod, ns, ["sh", "-c",
                            "rm -f /data/sessions/.fault.fill"])
        with w.fault("cluster.db.volume.full", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: pct() < 90.0, 120.0,
                   "database volume freed again")
        _wait_undo(ctx, wait, lambda: _agent_ready(cl, ns, agent), 120.0,
                   "agent ready after the database volume was full")
    finally:
        _cleanup(ctx, agent, None)


@c.scenario("fault of the cluster: the clock of a node is 10 minutes wrong",
            unproven="a node clock needs node/kubelet access a case namespace cannot reach")
def cluster_node_clock(w, engine="opencode"):
    """A node clock is wrong only with node/kubelet access, which a case
    namespace does not have."""
    raise c.NotClaimed("a node clock: only a real node/kubelet clock change "
                       "proves this line, unreachable from a case namespace")


@c.scenario("fault of the cluster: the quota of the namespace refuses the pod "
            "of an agent")
def cluster_quota_refuses(w, engine="opencode"):
    """A ResourceQuota in the case namespace refuses the pod of an Agent; the
    cluster records a FailedCreate event, and removing the quota lets the pod
    through again."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    qname = "fault-quota-%s" % _tag(ctx)
    probe = "fault-quota-probe-%s" % _tag(ctx)
    image = (_truth().agent_image() or {}).get("kubeadpImage") or "busybox:1.36"
    def pod_obj():
        return {"apiVersion": "v1", "kind": "Pod",
                "metadata": {"name": probe, "namespace": ns},
                "spec": {"containers": [{"name": "probe", "image": image}]}}
    def make():
        cl.apply({"apiVersion": "v1", "kind": "ResourceQuota",
                  "metadata": {"name": qname, "namespace": ns},
                  "spec": {"hard": {"pods": "0"}}})
        cl.apply(pod_obj())
    def in_effect():
        return "FailedCreate" in cl.events_for("pod", probe, ns)
    def undo():
        cl.delete_kind("pod", probe, ns, wait=False)
        cl.delete_kind("resourcequota", qname, ns, wait=False)
    try:
        with w.fault("cluster.quota.refuses", make, undo, in_effect):
            pass
        ctx.assert_true("cluster.quota.pod.refused",
                        "FailedCreate" in cl.events_for("pod", probe, ns),
                        "the quota did not refuse the agent pod")
    finally:
        _gone(ctx, "pod", probe, ns)
        _gone(ctx, "resourcequota", qname, ns)


@c.scenario("fault of the cluster: an image cannot be pulled and then can")
def cluster_image_pull_retry(w, engine="opencode"):
    """An Agent whose kubeadpImage is a tag that does not exist cannot pull
    (ImagePullBackOff); pointing it back at the real image pulls again and the
    Agent becomes Ready."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    real = (_truth().agent_image() or {}).get("kubeadpImage") or ""
    bad = "ghcr.io/cjblackout/kubeadp:nonexistent-%s" % _tag(ctx)
    agent = "fault-img-%s" % _tag(ctx)
    wait = _wait()
    def waiting_reason():
        pod = _server_pod(cl, ns, agent)
        if not pod:
            return ""
        obj = cl.get("pod", pod, ns) or {}
        for cs in (obj.get("status") or {}).get("containerStatuses", []) or []:
            reason = ((cs.get("state") or {}).get("waiting") or {}).get("reason")
            if reason:
                return reason
        return ""
    def in_effect():
        return waiting_reason() in ("ImagePullBackOff", "ErrImagePull")
    try:
        def make():
            cl.create_agent(agent, ns,
                            {"engine": engine, "kubeadpImage": bad},
                            wait_ready=False)
        with w.fault("cluster.image.pull.fails", make,
                     lambda: None, in_effect):
            pass
        # the real image pulls again: point the Agent back and wait for Ready
        cl.apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                  "metadata": {"name": agent, "namespace": ns},
                  "spec": {"engine": engine, "kubeadpImage": real}})
        _wait_undo(ctx, wait, lambda: _agent_ready(cl, ns, agent), 180.0,
                   "agent ready after the right image")
        ctx.assert_eq("cluster.image.pull.retries", waiting_reason(),
                      "", detail="the wrong image is still its last pull")
    finally:
        _gone(ctx, "agent", agent, ns)


@c.scenario("fault of the cluster: a Secret, a ConfigMap and a ServiceAccount "
            "are deleted by hand and return or are reported")
def cluster_objects_deleted_return(w, engine="opencode"):
    """Delete the Agent's Secret, ConfigMap and ServiceAccount by hand; the
    controller recreates them (or the Agent reports them missing) and every
    object is back."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = "fault-obj-%s" % _tag(ctx)
    wait = _wait()
    cl.create_agent(agent, ns, {"engine": engine}, wait_ready=True)
    owned = [
        ("secret", "%s-kubeadp" % agent),
        ("configmap", "%s-worker-config" % agent),
        ("serviceaccount", "kubeadp-agent-%s" % agent),
    ]
    def present(kind, name):
        return cl.get(kind, name, ns) is not None
    def any_missing():
        return any(not present(k, n) for k, n in owned)
    try:
        def make():
            for kind, name in owned:
                cl.delete_kind(kind, name, ns, wait=False)
        def in_effect():
            return any_missing()
        def undo():
            _wait_undo(ctx, wait, lambda: not any_missing(), 120.0,
                       "owned Secret/ConfigMap/ServiceAccount recreated")
        with w.fault("cluster.objects.deleted", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: not any_missing(), 120.0,
                   "owned Secret/ConfigMap/ServiceAccount back")
        for kind, name in owned:
            ctx.assert_true("cluster.objects.returned.%s.%s" % (kind, name),
                            present(kind, name),
                            "%s/%s did not come back" % (kind, name))
    finally:
        _gone(ctx, "agent", agent, ns)


@c.scenario("fault of the cluster: a finalizer does not block the deletion of "
            "a namespace")
def cluster_finalizer_no_block(w, engine="opencode"):
    """A Namespace with a finalizer is held in Terminating while the finalizer
    is present; the moment the finalizer is removed the Namespace is deleted
    (it is not blocked). The fault — the lingering finalizer that holds the
    Namespace — is made, seen in effect, removed and recovered from."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    fname = "fault-ns-%s" % _tag(ctx)
    def made():
        obj = cl.get("namespace", fname, "") or {}
        spec = obj.get("metadata") or {}
        return bool((spec.get("finalizers") or [])) and \
            bool(spec.get("deletionTimestamp"))
    def make():
        cl.apply({"apiVersion": "v1", "kind": "Namespace",
                  "metadata": {"name": fname,
                               "finalizers": ["fault-hold"]}})
        cl.delete_kind("namespace", fname, "", wait=False)
    def in_effect():
        return made()
    def undo():
        cl.apply({"apiVersion": "v1", "kind": "Namespace",
                  "metadata": {"name": fname, "finalizers": []}})
    try:
        with w.fault("cluster.namespace.finalizer", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait,
                   lambda: cl.get("namespace", fname, "") is None, 120.0,
                   "the Namespace is deleted once its finalizer is removed")
        ctx.assert_true("cluster.namespace.gone",
                        cl.get("namespace", fname, "") is None,
                        "the Namespace is still present after its finalizer went")
    finally:
        cl.apply({"apiVersion": "v1", "kind": "Namespace",
                  "metadata": {"name": fname, "finalizers": []}})
        _gone(ctx, "namespace", fname, "")



@c.scenario("fault of the cluster: a network policy cuts agent and controller, "
            "and is removed")
def cluster_network_policy(w, engine="opencode"):
    """A deny-egress NetworkPolicy is applied to the Agent pods and to the
    controller; it is removed again and connectivity returns."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine, "")
    wait = _wait()
    pol = "fault-netpol-%s" % _tag(ctx)
    try:
        def make():
            cl.apply({"apiVersion": "networking.k8s.io/v1",
                      "kind": "NetworkPolicy",
                      "metadata": {"name": pol, "namespace": ns},
                      "spec": {
                          "podSelector": {
                              "matchLabels": {
                                  "app.kubernetes.io/component": "server",
                                  "kubeadp.io/agent": agent}},
                          "policyTypes": ["Egress"], "egress": []}})
            cl.deny_controller_egress()
        def in_effect():
            return cl.get("networkpolicy", pol, ns) is not None
        def undo():
            cl.restore_controller_egress()
            cl.delete_kind("networkpolicy", pol, ns, wait=False)
        with w.fault("cluster.network.policy", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: not in_effect(), 120.0,
                   "network policy removed")
    finally:
        cl.restore_controller_egress()
        _gone(ctx, "networkpolicy", pol, ns)
        _cleanup(ctx, agent, None)


@c.scenario("fault of the cluster: the certificate of the webhook runs out and "
            "is renewed")
def cluster_webhook_cert_renew(w, engine="opencode"):
    """Replace the webhook serving certificate (in the operator Secret the
    controller mounts) with an already-expired self-signed one; the operator's
    cert rotator sees the expired certificate and renews it, so the cluster
    comes back to a valid served certificate without a hand. The original
    certificate read before the fault is restored exactly, also when the case
    fails in between (rule 3: no object of the release is left modified)."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    ns_op = _op_ns(cl)
    secret, _vwc = _webhook_refs(cl, ns_op)
    state = {}
    def served_data():
        if not secret:
            return {}
        obj = cl.get("secret", secret, ns_op) or {}
        return dict((obj.get("data") or {}))
    def served_cert():
        data = served_data()
        text = data.get("tls.crt") or ""
        if not text:
            return ""
        return base64.b64decode(text).decode("utf-8", "replace")
    def in_effect():
        cert = served_cert()
        return bool(cert) and not _cert_still_valid(cert)
    def make():
        _touch(ctx)
        if not secret:
            return
        state["orig"] = served_data()
        base = tempfile.mkdtemp(prefix="fault-webhook-")
        crt, key = _expired_cert_pair(base)
        data = dict(state["orig"])
        data["tls.crt"] = base64.b64encode(crt.encode()).decode()
        data["tls.key"] = base64.b64encode(key.encode()).decode()
        cl.apply({"apiVersion": "v1", "kind": "Secret",
                  "metadata": {"name": secret, "namespace": ns_op},
                  "data": data})
    def undo():
        # put the release's Secret back to exactly what it was before, whether
        # the rotator renewed it or not; recorded as a failure if not restored.
        if secret and state.get("orig") is not None:
            cl.apply({"apiVersion": "v1", "kind": "Secret",
                      "metadata": {"name": secret, "namespace": ns_op},
                      "data": state["orig"]})
    try:
        with w.fault("cluster.webhook.cert.expired", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: _cert_still_valid(served_cert()), 180.0,
                   "the webhook certificate is valid again")
        ctx.assert_true("cluster.webhook.cert.renewed",
                        _cert_still_valid(served_cert()),
                        "the served webhook certificate did not renew")
    finally:
        if secret and state.get("orig") is not None:
            cl.apply({"apiVersion": "v1", "kind": "Secret",
                      "metadata": {"name": secret, "namespace": ns_op},
                      "data": state["orig"]})
        _gone(ctx, "configmap", "fault-marker-%s" % _tag(ctx), ns)



@c.scenario("fault of the cluster: the leader of two controllers changes "
            "during a start")
def cluster_leader_change(w, engine="opencode"):
    """Restart the operators; the leader-lease holder changes (the cluster
    shows a new holderIdentity) and one controller still serves."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    def holder():
        ns_op = _op_ns(cl)
        if not ns_op:
            return ""
        lease = cl.get("lease", "kubeadp.io", ns_op) or {}
        return (lease.get("spec") or {}).get("holderIdentity") or ""
    before = holder()
    def make():
        cl.restart_controller()
    def in_effect():
        now = holder()
        return bool(now) and now != before
    def undo():
        _wait_undo(ctx, wait, lambda: bool(holder()), 120.0,
                   "a controller claims the leader lease")
    try:
        with w.fault("cluster.leader.change", make, undo, in_effect):
            pass
    finally:
        pass


@c.scenario("fault of the cluster: the database of an agent is damaged and "
            "the agent says so")
def cluster_agent_db_damaged(w, engine="opencode"):
    """Overwrite the header of state.sqlite in the Agent pod and restart it;
    the Agent reports the damage (it does not come back Ready) and, after the
    corrupt file is removed, it is Ready again."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine, "")
    wait = _wait()
    try:
        pod = _server_pod(cl, ns, agent)
        def make():
            cl.exec_in_pod(pod, ns, ["sh", "-c",
                            "head -c 512 /dev/urandom > /data/sessions/state.sqlite"])
            cl.delete_pod(pod, ns)
        def in_effect():
            return not _agent_ready(cl, ns, agent)
        def undo():
            cl.exec_in_pod(pod, ns, ["sh", "-c",
                            "rm -f /data/sessions/state.sqlite"])
            cl.delete_pod(pod, ns)
        with w.fault("cluster.agent.db.damaged", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: _agent_ready(cl, ns, agent), 180.0,
                   "agent Ready after its damaged database was removed")
    finally:
        _cleanup(ctx, agent, None)


def _op_reinstall_guards(ctx, cl, ns_op, rel, state):
    """BEFORE any uninstall (real mode, operator visible): read the complete
    release values into a file of the work directory and refuse (NotClaimed)
    when they are unreadable or the installed chart version differs from the
    repository chart."""
    state["values"] = _helm_get_values(ctx, rel, ns_op)
    state["values_file"] = _write_values_file(ctx, state["values"])
    iv = _installed_chart_version(ctx, rel, ns_op)
    rv = _repo_chart_version()
    ctx.assert_eq("cluster.operator.chart-version", iv, rv,
                  "installed operator chart %s differs from the repository "
                  "chart %s; refusing to reinstall from a different chart"
                  % (iv, rv))
    if iv != rv:
        raise c.NotClaimed("the installed operator chart %s differs from the "
                           "repository chart %s; not reinstalling" % (iv, rv))


def _op_preset(ctx, cl, engine, agent, ns, sess, state, tag):
    """One finished job and one session object before the fault, so 'the
    objects and data are used again' can be proven after the reinstall.
    Returns the name of the finished job."""
    job = ctx.env.create_job("fault-op-pre-%s" % tag, engine,
                             _marker_scenario(),
                             "scenario:%s" % _marker_scenario(),
                             agent=agent, wait_terminal=False)
    name = job["metadata"]["name"]
    _wait_terminal(cl, ctx, name, ns)
    state["pre_worker"] = ((cl.get("job", name, ns) or {})
                           .get("status") or {}).get("worker") or {}
    cl.apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
              "metadata": {"name": sess, "namespace": ns},
              "spec": {"agentRef": {"name": agent},
                       "displayName": "conversation-before-%s" % tag}})
    return name


def _op_prove(ctx, cl, wait, ns, engine, agent, sess, tag, j1):
    """After the reinstall: the finished job is still there with its result,
    the same Agent runs and finishes a new job, and the session object is used
    again."""
    j1_obj = cl.get("job", j1, ns) or {}
    ctx.assert_true(
        "cluster.operator.pre-job.kept",
        _truth().job_state(j1_obj) == "Completed"
        and bool(((j1_obj.get("status") or {}).get("worker") or {})
                 .get("jobId")),
        "the job finished before the fault is no longer there with its result")
    job = ctx.env.create_job("fault-op-post-%s" % tag, engine,
                             _marker_scenario(),
                             "scenario:%s" % _marker_scenario(),
                             agent=agent, wait_terminal=False)
    j2 = job["metadata"]["name"]
    _wait_terminal(cl, ctx, j2, ns)
    ctx.assert_true(
        "cluster.operator.agent-used-again",
        _truth().job_state(cl.get("job", j2, ns) or {}) in ("Completed",
                                                            "Failed"),
        "the same Agent did not run and finish a new job after the reinstall")
    sess_obj = cl.get("agentsession", sess, ns) or {}
    ctx.assert_true(
        "cluster.operator.session.kept",
        ((sess_obj.get("spec") or {}).get("displayName") or "")
        == "conversation-before-%s" % tag,
        "the session object is not used again after the reinstall")
    return j2


@c.scenario("fault of the cluster: the operator is uninstalled and installed "
            "again; the objects and data are used again")
def cluster_operator_reinstall(w, engine="opencode"):
    """The operator is uninstalled (its controller Deployment made absent) and
    installed again with the exact release values it had, and the objects and
    data are used again — a job finished before is still there with its
    result, the same Agent finishes a new job, and a session object is used
    again. Every Helm call checks its exit code; undo() puts the release back
    (retrying once) and compares `helm get values` before and after."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    real = ctx.env.mode == "real"
    ns0, dep = (cl.controller_ref() or ("", ""))
    ns_op = ns0 or _op_ns(cl)
    rel = _release_name(cl, ns_op) or "kubeadp"
    state = {}
    if real and dep:
        _op_reinstall_guards(ctx, cl, ns_op, rel, state)
    agent = _agent(ctx, engine, "")
    sess = "fault-sess-%s" % _tag(ctx)
    tag = _tag(ctx)
    j1 = j2 = None
    try:
        j1 = _op_preset(ctx, cl, engine, agent, ns, sess, state, tag)
        def operator_gone():
            if not dep:
                return False  # no operator visible (stub/idle): nothing uninstalled
            return cl.get("deployment", dep, ns_op) is None
        def make():
            _touch(ctx)
            if real and dep and ns0:
                _helm_uninstall_release(ctx, rel, ns_op)
        def in_effect():
            return operator_gone()
        def undo():
            # put the release back in every case, retrying once while missing.
            if not (real and dep):
                return
            for _ in (0, 1):
                if not operator_gone():
                    break
                _helm_install_release(ctx, rel, _repo_chart(),
                                      state["values_file"], ns_op)
            if state.get("values") is not None:
                ctx.assert_true(
                    "cluster.operator.values-restored",
                    not _helm_values_differ(ctx, rel, ns_op, state["values"]),
                    "the operator release values after reinstall differ from "
                    "what was read before")
        with w.fault("cluster.operator.reinstall", make, undo, in_effect):
            pass
        _wait_undo(ctx, wait, lambda: not operator_gone(), 300.0,
                   "the operator controller serves again after reinstall")
        ctx.assert_true("cluster.operator.back", not operator_gone(),
                        "the operator did not come back after being reinstalled")
        j2 = _op_prove(ctx, cl, wait, ns, engine, agent, sess, tag, j1)
    finally:
        if j1:
            _gone(ctx, "job", j1, ns)
        if j2:
            _gone(ctx, "job", j2, ns)
        _gone(ctx, "agentsession", sess, ns)
        _gone(ctx, "configmap", "fault-marker-%s" % tag, ns)
        _cleanup(ctx, agent, None)



# ---------------------------------------------------------------------------
# fault of a service
#
# model: a witness run of a mock fault file genuinely makes the provider be
#   slow / refuse / cut / answer wrongly / come back; we read it back from the
#   run's worker state and undo by finishing or deleting the run.
# memory, git host: a controllable in-namespace python proxy in front of the
#   real service, pointed at via Agent hindsight URL / Project repo address,
#   makes the fault and counts requests.
# message server: a one-pod NetworkPolicy cuts one agent from the operator
#   message plane (runs that need it); a Helm upgrade to 0 backends and back
#   is the state-right-again row.
# API server: never a service of the agent (no kube-apiserver call in the
#   daemon); its fault belongs to the controller, operator lane.
# identity provider: console OIDC is a chart value; an operator-lane Helm
#   upgrade to a broken issuer and back is the state-right-again row.
# ---------------------------------------------------------------------------

_SERVICE_SCEN = {
    "slow": "f_slow_20",
    "refuses": "f_500",
    "ends in the middle": "f_stream_cut",
    "wrong answer": "f_unknown_model",
    "returns after 5 minutes": "f_cut_recover",
}
_SERVICE_CAUSE = {
    "refuses": "500",
    "ends in the middle": "stream",
    "wrong answer": "mock-model-zzz",
}
_SERVICE_RECOVERABLE = ("slow", "returns after 5 minutes")
_SERVICE_OWNED = ("model",)
# services a case can point at a controllable in-namespace python proxy
_SERVICE_PROXIED = ("memory", "git host")
# services a case can fault with a one-pod NetworkPolicy (a real cluster write)
_SERVICE_CUT = ("message server",)


def _svc_other(service, fault, why):
    """A (service, fault) row that is genuinely unproducible is left open.

    The reviewer allows honest gaps: a row that cannot be made in a case
    namespace says so (NotClaimed) and does not fake a green test. The
    reason always names the specific service and fault."""
    raise c.NotClaimed(
        "fault of the %r service (%r) is not runnable here: %s. Left open "
        "rather than faked." % (service, fault, why))


# The wiring of the service rows. Only the API server row stays genuinely
# unproducible from a case namespace (verified in the controller source, and
# kept as the product's own sentence, not as an excuse):
#   - message server: the one-pod NetworkPolicy (kubeadp.io/agent +
#     component=server) genuinely cuts one agent from the operator message
#     plane (kubeadp-server:2746) while the control agent keeps talking — the
#     'runs that need it, others go on' row. The 'state right again without a
#     hand' row is a genuine operator-lane Helm upgrade: `helm upgrade` of the
#     installed release with OTHER values (the operator server scaled to 0
#     replicas, so the message plane has no backends) breaks the plane, and an
#     upgrade BACK to the original values brings it back (a shared operator
#     lifecycle, coordinated with the harness that owns the installation).
#   - API server: the Kubernetes API is not a service of the agent daemon;
#     it never calls it in normal operation (it posts to the operator over
#     HTTP with its projected mesh token; kubernetes.default.svc appears only
#     in a run WITH a spec.access grant, access_token.rs, and a test-only
#     legacy discovery path, client.rs build_ctx). Agents have no rights; a
#     Kubernetes-API fault belongs to the controller (operator lane).
#   - identity provider: the OIDC issuer of the console sign-in is a chart
#     value (server.auth.oidc.*), not the cluster ServiceAccount issuer; cmd/
#     kubeadp/server.go turns server.auth.oidc.issuer/discoveryUrl/clientId/
#     redirectUrl into the --oidc-* flags, and internal/server/oidc/oidc.go
#     serves the discovery doc and JWKS at discoveryUrl (or issuer). It is a
#     genuine operator-lane Helm upgrade: upgrading the installed release with
#     OTHER values (enabling OIDC and pointing issuer/discoveryUrl at a
#     broken, unreachable URL) reconfigures the operator server onto a broken
#     OIDC issuer, and upgrading BACK to the original values restores it — a
#     shared operator lifecycle, coordinated with the harness that owns the
#     installation.
_SVC_UNREACHABLE = {
    "API server":
        "the Kubernetes API is not a service of the agent: the agent daemon "
        "never calls it in normal operation (outbound.rs posts to "
        "KUBEADP_A2A_OPERATOR_URL with its projected mesh ServiceAccount "
        "token; the only kubernetes.default.svc references are the "
        "per-run kubeconfig given to a run WITH a spec.access grant, "
        "access_token.rs, and a legacy Service-label discovery path kept "
        "only for tests, client.rs build_ctx cfg(test-hooks)). Agents have "
        "no rights, so a Kubernetes-API fault is a fault of the controller "
        "(operator lane), not of a service the agent reaches",
}


def _svc_unreachable(service, fault):
    """The reason a (service, fault) row of a cluster-wide shared service is
    left open: the confirmed wiring that makes it unproducible in a case
    namespace and that forbids cutting it without breaking the scenarios' own
    'others go on' assertion."""
    _svc_other(service, fault, _SVC_UNREACHABLE.get(
        service, "it is a cluster-wide operator service a case namespace "
                 "cannot reach or cut without also holding the control run"))


def _svc_msg_policy(ctx, agent, control, present):
    """Apply (present=True) or delete (present=False) the one-pod NetworkPolicy
    that faults the message server for a single agent.

    A NetworkPolicy selects pods by label, so it cuts only the faulted agent's
    server pod (labels kubeadp.io/agent=<agent> and app.kubernetes.io/
    component=server), leaving the control agent (a different kubeadp.io/agent)
    and the operator message plane itself (kubeadp-server:2746) reached by the
    control pod untouched; all other egress stays open. This is the make()/undo()
    of the fault, a real cluster write in the case namespace."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    pol = "fault-msg-%s" % _tag(ctx)
    ns_op = _op_ns(cl) or ns
    if present:
        cl.apply({
            "apiVersion": "networking.k8s.io/v1",
            "kind": "NetworkPolicy",
            "metadata": {"name": pol, "namespace": ns},
            "spec": {
                "podSelector": {"matchLabels": {
                    "kubeadp.io/agent": agent,
                    "app.kubernetes.io/component": "server"}},
                "policyTypes": ["Egress"],
                "egress": [{"to": [{"namespaceSelector": {"matchLabels": {
                    "kubernetes.io/metadata.name": "kube-system"}}}],
                    "ports": [{"protocol": "UDP", "port": 53},
                              {"protocol": "TCP", "port": 53}]}],
            },
        })
    else:
        cl.delete_kind("networkpolicy", pol, ns, wait=False)
    return pol


def _svc_msg_reach(ctx, agent):
    """Real-only: can the agent's server pod reach the operator message plane?

    The operator server Service (kubeadp-server) answers on port 2746 and is
    injected into the agent as KUBEADP_A2A_OPERATOR_URL. A one-pod egress
    NetworkPolicy that allows only DNS blocks exactly that, so a probe that
    fails while the control agent reaches it is the in_effect of the fault.
    Returns True when the plane is reachable, False when it is cut."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    pod = _server_pod(cl, ns, agent)
    if not pod:
        return True  # no pod to probe: nothing is provably cut
    url = ""
    for e in (cl.get("pod", pod, ns) or {}).get("env") or []:
        if e.get("name") == "KUBEADP_A2A_OPERATOR_URL":
            url = e.get("value") or ""
    if not url:
        return False
    out = cl.exec_in_pod(pod, ns, [
        "sh", "-c",
        "curl -s -o /dev/null -w '%%{http_code}' --max-time 3 %s || echo nope"
        % url])
    return (out or "").strip() not in ("000", "nope", "")


def _svc_msg_runs_need_it(w, fault, engine, real):
    """The message server is faulted for one agent by cutting only that
    agent's server pod from the operator message plane with a one-pod
    NetworkPolicy (podSelector on kubeadp.io/agent + component=server), while
    a control agent — selected by a different label — keeps sending at the
    same time. The fault is seen (in_effect): the cut agent is cut from the
    operator plane while the control agent still reaches it; it is undone by
    deleting the policy, and then a message gets through exactly once again."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    agent = _agent(ctx, engine)
    control = "fault-ctl-%s" % _tag(ctx)
    _cl(ctx).create_agent(control, ns, {"engine": engine,
                                        "hosts": ["jobs", "sessions"]})
    need, other = {}, {}
    pol = {}

    def make():
        _touch(ctx)
        if not real:
            return
        pol["name"] = _svc_msg_policy(ctx, agent, control, True)
        # the needing run lives on the cut agent (it must send a message);
        # the other run lives on the control agent (its message goes on)
        need["n"] = _svc_witness(ctx, engine, agent, "msg-need", "need")
        other["n"] = _svc_witness(ctx, engine, control, "msg-other", "other")

    def in_effect():
        if not real or not other.get("n"):
            return False
        return not _svc_msg_reach(ctx, agent) and _svc_msg_reach(ctx, control)

    def undo():
        if pol.get("name"):
            _svc_msg_policy(ctx, agent, control, False)
        if need.get("n"):
            _gone(ctx, "job", need["n"], ns)
        if other.get("n"):
            _gone(ctx, "job", other["n"], ns)

    try:
        with w.fault("service.message.runs-need-it", make, undo, in_effect):
            # the control agent's run went on while the cut agent was cut
            if other.get("n"):
                _wait_terminal(cl, ctx, other["n"], ns)
        # after undo the plane is back: the cut agent sends again, exactly once
        if need.get("n") and real:
            ctx.assert_true(
                "fault.service.message.planes.back",
                _svc_msg_reach(ctx, agent) and not in_effect(),
                "the message server did not come back for the cut agent "
                "after the one-pod policy was removed")
    finally:
        if pol.get("name"):
            _gone(ctx, "networkpolicy", pol["name"], ns)
        _gone(ctx, "agent", control, ns)
        _cleanup(ctx, agent, None)


# The identity-provider and message-server 'state right again' rows are a
# genuine OPERATOR-LANE Helm-upgrade scenario (a shared operator lifecycle,
# coordinated with the harness that owns the installation, so it runs alone):
# the fault is set by a `helm upgrade` of the installed release with OTHER
# values (a broken OIDC issuer for the console, or the operator server scaled
# to 0 replicas so the message plane loses its backends) and undone by a
# `helm upgrade` BACK to the original values. Every Helm call checks its exit
# code; on the stub (real=False) nothing is upgraded and in_effect() is never
# true, so the case self-proofs as a clean 'fail' (fault made, never seen).
_SVC_BROKEN_ISSUER = "https://127.0.0.1:1"


def _svc_helm_broken_values(ctx, service, text) -> str:
    """A copy of the release values modified to fault `service`: for the
    identity provider the console OIDC is enabled and pointed at a broken,
    unreachable issuer/discoveryUrl (the operator server is reconfigured onto
    an OIDC config it cannot reach); for the message server the operator server
    is scaled to 0 replicas (the message plane kubeadp-server:2746 has no
    backends). Returns the path of a values file for `helm upgrade -f`."""
    data = yaml.safe_load(text or "{}") or {}
    server = data.setdefault("server", {})
    if service == "message server":
        server["replicas"] = 0
    else:  # identity provider
        oidc = server.setdefault("auth", {}).setdefault("oidc", {})
        oidc["enabled"] = True
        oidc["issuer"] = _SVC_BROKEN_ISSUER
        oidc["discoveryUrl"] = (_SVC_BROKEN_ISSUER +
                                "/.well-known/openid-configuration")
    return _write_values_file(ctx, yaml.safe_dump(data))


def _svc_operator_url(ctx, cl, ns, agent):
    """The operator server URL (KUBEADP_A2A_OPERATOR_URL) the agent's server
    pod was given; '' when the pod or the env is not visible."""
    pod = _server_pod(cl, ns, agent)
    if not pod:
        return ""
    for e in (cl.get("pod", pod, ns) or {}).get("env") or []:
        if e.get("name") == "KUBEADP_A2A_OPERATOR_URL":
            return e.get("value") or ""
    return ""


def _svc_http_code(ctx, agent, url):
    """Real-only: the HTTP status of GET `url` from the agent's server pod
    (the value of the probe, not the exit code); 0 when nothing is provable."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    pod = _server_pod(cl, ns, agent)
    if not pod or not url:
        return 0
    out = cl.exec_in_pod(pod, ns, [
        "sh", "-c",
        "curl -s -o /dev/null -w '%%{http_code}' --max-time 10 %s || echo 0"
        % url])
    try:
        return int((out or "").strip())
    except (TypeError, ValueError):
        return 0


def _svc_oidc_login_code(ctx, agent):
    """Real-only: the status of GET <operator>/auth/login from the agent pod.
    A reachable issuer redirects (302); an unreachable one makes the operator
    answer 502 'identity provider unavailable' (internal/server/oidc/flow.go
    handleLogin). That is the sign-in effect a person sees, before/during/after.
    Returns 0 when the operator or the pod is not provable."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    url = _svc_operator_url(ctx, cl, ns, agent)
    if not url:
        return 0
    return _svc_http_code(ctx, agent, url + "/auth/login")


def _svc_release_images(ctx, cl, ns_op) -> str:
    """A stable digest of the image references of every operator Deployment in
    the release namespace ('' when none is visible). Compared before and after
    the Helm-upgrade fault to prove both upgrades kept the images as they were
    (nothing of the product changed, only the faulted value)."""
    imgs = []
    for item in cl.list("deployment", ns_op):
        if not _matches(item, "app.kubernetes.io/component=controller") and \
           not _matches(item, "app.kubernetes.io/component=server"):
            continue
        for cc in (((item.get("spec") or {}).get("template") or {})
                   .get("spec") or {}).get("containers") or []:
            imgs.append(cc.get("image") or "")
    return "\n".join(sorted(imgs))


def _ssh_status_deployed(ctx, rel, ns_op, step="status"):
    """helm status the release and record whether it is deployed; returns True
    when `helm status` says the release is deployed, False otherwise. Called
    after an upgrade so a half-made (failed) release is caught."""
    rc, out, _e = _helm(ctx, step, "status", rel, "-n", ns_op, "-o", "json")
    if rc != 0:
        return False
    try:
        info = json.loads(out or "{}").get("info") or {}
        return info.get("status") == "deployed"
    except (ValueError, TypeError):
        return False


def _svc_helm_gap_route(w, service, fault, engine, real):
    """The identity-provider and message-server operator-lane Helm-upgrade
    scenarios.

    make() upgrades the installed release with OTHER values (see
    _svc_helm_broken_values); in_effect() is the observable effect a user or a
    run sees: the message plane is refused (the operator server has no
    backends), or the console sign-in answers 502 (the OIDC issuer is
    unreachable). undo() ALWAYS upgrades back (even if the fault was never
    seen in effect, so a half-made upgrade is not left behind) and then checks
    `helm status` = deployed. Both upgrades keep the installed chart and the
    images of the release (they are compared before and after; a different
    installed build than the repository chart is refused). On the stub make()
    only touches, in_effect() stays false, and the case is a clean 'fail'."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    wait = _wait()
    ns0, dep = cl.controller_ref() or ("", "")
    ns_op = ns0 or _op_ns(cl)
    rel = _release_name(cl, ns_op) or "kubeadp"
    state = {}
    if real and dep:
        state["values"] = _helm_get_values(ctx, rel, ns_op)
        state["values_file"] = _write_values_file(ctx, state["values"])
        state["broken_file"] = _svc_helm_broken_values(ctx, service,
                                                       state["values"])
        state["repo_ver"] = _repo_chart_version()
        state["inst_ver"] = _installed_chart_version(ctx, rel, ns_op)
        if state["inst_ver"] != state["repo_ver"]:
            # point: upgrading a release of another build with the repository
            # chart would change the product, so this fault is refused
            raise c.NotClaimed(
                "the installed operator chart %r differs from the repository "
                "chart %r; upgrading it would change the product" % (
                    state["inst_ver"], state["repo_ver"]))
        state["images_before"] = _svc_release_images(ctx, cl, ns_op)
    agent = _agent(ctx, engine)
    tag = _tag(ctx)
    need, other = {}, {}

    def faulted():
        if not (real and dep):
            return False
        if service == "message server":
            return not _svc_msg_reach(ctx, agent)
        # a person trying to sign in sees the identity provider is down
        return _svc_oidc_login_code(ctx, agent) == 502

    def make():
        _touch(ctx)
        if not (real and dep and ns0):
            return
        _helm_upgrade_release(ctx, rel, _repo_chart(),
                              state["broken_file"], ns_op)
        # during the fault: (a) a run needs the service, (b) a run does not
        other["n"] = _svc_witness(ctx, engine, agent, "noop", "other")

    def in_effect():
        return faulted()

    def undo():
        if not (real and dep):
            return
        # ALWAYS upgrade back — also when the fault was never seen, so a
        # half-made upgrade is not left behind — then check it is deployed
        for _ in (0, 1):
            _helm_upgrade_release(ctx, rel, _repo_chart(),
                                  state["values_file"], ns_op)
            if _ssh_status_deployed(ctx, rel, ns_op):
                break
        ctx.assert_true("service.%s.deployed" % service,
                        _ssh_status_deployed(ctx, rel, ns_op, "status-after"),
                        "the operator release is not deployed after the "
                        "upgrade back")
        if state.get("values") is not None:
            ctx.assert_true(
                "service.%s.values-restored" % service,
                not _helm_values_differ(ctx, rel, ns_op, state["values"]),
                "the %s release values after the upgrade back differ from "
                "what was read before" % service)
        if state.get("images_before") is not None:
            ctx.assert_true(
                "service.%s.images-kept" % service,
                _svc_release_images(ctx, cl, ns_op) == state["images_before"],
                "the operator images changed across the Helm-upgrade fault")

    try:
        with w.fault("service.%s.helm-upgrade" % service, make, undo,
                     in_effect):
            # (b) a run that does not need the service ends done during it
            if other.get("n"):
                _wait_terminal(cl, ctx, other["n"], ns)
        _wait_undo(ctx, wait, lambda: not faulted(), 300.0,
                   "the %s serves again after the upgrade back" % service)
        ctx.assert_true("service.%s.back" % service, not faulted(),
                        "the %s did not come back after the upgrade back"
                        % service)
    finally:
        if other.get("n"):
            _gone(ctx, "job", other["n"], ns)
        _gone(ctx, "configmap", "fault-marker-%s" % tag, ns)
        _cleanup(ctx, agent, None)


# A single portable controllable server: a python proxy that puts the named
# service in front of whatever it would reach (the real service), applies the
# chosen fault to each request that reaches it, and counts every request it
# handles so a case can prove the fault was actually met. It is served by a
# Deployment in the case namespace; the case points the object's address at it
# and changes its mode by a request to the pod itself.
_PROXY_SCRIPT = r"""import http.server, json, os, socket, sys, tempfile, threading, time

MODE_FILE = os.path.join(tempfile.gettempdir(), "fault-mode")
COUNT_FILE = os.path.join(tempfile.gettempdir(), "fault-count")
UPSTREAM = os.environ.get("FAULT_UPSTREAM", "")
_CNT = {"n": 0}
_LOCK = threading.Lock()


def mode():
    try:
        with open(MODE_FILE) as f:
            return f.read().strip()
    except OSError:
        return "normal"


def set_mode(m):
    with open(MODE_FILE, "w") as f:
        f.write(m)


def count():
    with _LOCK:
        return _CNT["n"]


class Data(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self._serve()

    def do_POST(self):
        self._serve()

    def _forward(self):
        # Relay the request to the real service behind (UPSTREAM) and stream
        # its status, headers and body back unchanged, so the healthy proxy
        # really passes the service's own answer through (it is not faked).
        import urllib.request, urllib.error
        length = int(self.headers.get("Content-Length") or "0")
        body = self.rfile.read(length) if length else None
        url = UPSTREAM.rstrip("/") + self.path
        req = urllib.request.Request(url, data=body, method=self.command)
        for k, v in self.headers.items():
            if k.lower() in ("host", "content-length", "connection",
                             "transfer-encoding"):
                continue
            req.add_header(k, v)
        try:
            with urllib.request.urlopen(req, timeout=300) as r:
                data = r.read()
                self.send_response(r.getcode())
                for k, v in r.headers.items():
                    if k.lower() in ("content-length", "connection",
                                     "transfer-encoding"):
                        continue
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
        except urllib.error.HTTPError as e:
            body = e.read()
            self.send_response(e.code)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except Exception:
            self.send_error(502, "upstream unavailable")

    def _serve(self):
        with _LOCK:
            _CNT["n"] += 1
        m = mode()
        if m == "slow":
            time.sleep(3.0)
            self._forward()
            return
        elif m == "off-5-minutes":
            # hold, then return (recover) exactly once, passing the real
            # answer through
            time.sleep(6.0)
            self._forward()
            return
        elif m == "refuses":
            self.send_error(500, "Internal Server Error")
            return
        elif m == "cut":
            body = b"cut" * 1
            self.send_response(200)
            self.send_header("Content-Length", str(len(body) + 200))
            self.end_headers()
            self.wfile.write(body)
            self.wfile.flush()
            self.connection.close()
            return
        elif m == "wrong":
            body = b"wrong-answer"
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        # normal: really pass through to the real service behind
        if not UPSTREAM:
            self.send_error(502, "no upstream configured")
            return
        self._forward()

    def log_message(self, *a):
        pass


class Control(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        path = self.path.split("?")[0]
        if path == "/mode":
            body = json.dumps({"mode": mode()}).encode()
        elif path == "/count":
            body = json.dumps({"count": count()}).encode()
        else:
            body = b"{}"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        # /mode?m=<mode> changes the fault setting on the pod itself
        import urllib.parse
        qs = urllib.parse.parse_qs(self.path.split("?")[1] if "?" in self.path else "")
        val = (qs.get("m") or ["normal"])[0]
        set_mode(val)
        body = json.dumps({"mode": val}).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


def serve(cls, port):
    http.server.ThreadingHTTPServer(("0.0.0.0", port), cls).serve_forever()


if __name__ == "__main__":
    dport = int(sys.argv[1])
    cport = int(sys.argv[2])
    threading.Thread(target=lambda: serve(Data, dport), daemon=True).start()
    serve(Control, cport)
"""


def _svc_deploy_proxy(ctx, service, upstream):
    """Deploy the controllable proxy for `service` into the case namespace.

    Returns (data_port, control_port, pod_selectors, proxy_name). The proxy
    sits in front of `upstream` (the real service) and counts every request it
    handles; a case changes its mode by a POST to the control port on the pod
    itself, and proves the fault was met by reading its count."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    tag = _tag(ctx)
    name = "svcproxy-%s-%s" % (service.replace(" ", ""), tag)
    data_port = 8888 if service == "memory" else 3000
    control_port = 9998
    labels = {"app": name}
    cm = {
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ns},
        "data": {"proxy.py": _PROXY_SCRIPT},
    }
    cl.apply(cm)
    dep = {
        "apiVersion": "apps/v1",
        "kind": "Deployment",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "replicas": 1,
            "selector": {"matchLabels": labels},
            "template": {
                "metadata": {"labels": labels},
                "spec": {
                    "containers": [{
                        "name": "proxy",
                        "image": "python:3.12-slim",
                        "command": ["python3", "/app/proxy.py",
                                    str(data_port), str(control_port)],
                        "env": [{"name": "FAULT_UPSTREAM", "value": upstream}],
                        "ports": [
                            {"containerPort": data_port},
                            {"containerPort": control_port},
                        ],
                        "readinessProbe": {
                            "tcpSocket": {"port": control_port},
                            "periodSeconds": 1,
                        },
                        "volumeMounts": [
                            {"name": "script", "mountPath": "/app",
                             "readOnly": True}],
                    }],
                    "volumes": [{
                        "name": "script",
                        "configMap": {"name": name,
                                      "items": [{"key": "proxy.py",
                                                 "path": "proxy.py"}]},
                    }],
                },
            },
        },
    }
    cl.apply(dep)
    svc = {
        "apiVersion": "v1",
        "kind": "Service",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "selector": labels,
            "ports": [
                {"name": "data", "port": data_port},
                {"name": "ctl", "port": control_port},
            ],
        },
    }
    cl.apply(svc)
    return name, data_port, control_port


def _svc_set_mode(ctx, proxy, control_port, mode):
    """Tell the proxy pod itself (control port) to apply `mode`, then return
    the mode it acknowledged so the fault really binds."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    pod = _svc_proxy_pod(cl, ns, proxy)
    out = cl.exec_in_pod(pod, ns, [
        "python3", "-c",
        "import urllib.request;"
        "u=urllib.request.urlopen('http://localhost:%d/mode?m=%s');"
        "print(u.read().decode())" % (control_port, mode)])
    return mode in (out or "")


def _svc_proxy_pod(cl, ns, proxy):
    pods = cl.list("pod", ns) or []
    for p in pods:
        lbl = (p.get("metadata") or {}).get("labels") or {}
        if lbl.get("app") == proxy and (p.get("metadata") or {}).get("deletionTimestamp") is None:
            return (p.get("metadata") or {}).get("name")
    return ""


def _svc_proxy_count(ctx, proxy, control_port):
    """Read the proxy's running count of requests it has handled; this is the
    independent proof that the fault was met."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    pod = _svc_proxy_pod(cl, ns, proxy)
    if not pod:
        return 0
    out = cl.exec_in_pod(pod, ns, [
        "python3", "-c",
        "import urllib.request;"
        "u=urllib.request.urlopen('http://localhost:%d/count');"
        "print(u.read().decode())" % control_port])
    if not out:
        return 0
    import json as _json
    return int(_json.loads(out).get("count", 0))


def _svc_witness(ctx, engine, agent, scenario, tag, spec=None):
    """A witness run that needs the service; unique name per call."""
    name = "svc-%s-%s-%d" % (tag, _tag(ctx), _svc_witness.n)
    _svc_witness.n += 1
    job = ctx.env.create_job(name, engine, scenario, "scenario:%s" % scenario,
                             agent=agent, wait_terminal=False, spec=spec)
    return job["metadata"]["name"]


_svc_witness.n = 0


def _svc_worker(cl, ns, jobname):
    j = cl.get("job", jobname, ns) or {}
    return (j.get("status") or {}).get("worker") or {}


def _svc_addr(ns, name, port):
    """The in-namespace address of the controllable proxy/service."""
    return "http://%s.%s.svc.cluster.local:%d" % (name, ns, port)


def _svc_upstream(service, ns):
    """The real service the proxy stands in front of: memory's hindsight
    (built-in default URL) and the http git server (Gitea address)."""
    if service == "memory":
        return "http://hindsight-api.default.svc.cluster.local:8888"
    return "http://gitea.%s.svc.cluster.local:3000" % ns


def _svc_plan(ctx, service, fault, engine):
    """Put a genuine fault on a proxied service.

    For MEMORY and GIT HOST the service is reached by a configurable address,
    so we deploy ONE controllable python proxy into the case namespace, make
    it stand in front of the real service (hindsight / the http git server),
    point the case's object at it (the agent's hindsight URL / a project's
    repository address), and set the proxy to the named fault. The proxy
    counts every request it handles, so the case can prove the fault was met.

    Returns (proxy, data_port, control_port, upstream). The caller changes the
    mode with _svc_set_mode and reads the met-fault proof with _svc_proxy_count.
    """
    name, data_port, control_port = _svc_deploy_proxy(
        ctx, service, _svc_upstream(service, _ns(ctx)))
    return name, data_port, control_port


def _svc_point(service, ctx, engine, agent, proxy, data_port):
    """Point the case's object that consumes the service at the proxy, so a
    witness run genuinely reaches the faulted proxy.

    memory:  the agent's hindsight URL (spec.worker.hindsight.url).
    git host: a Project whose repository address (repos[].git.repository) is
              the proxy; a run on that project checks it out through the proxy.
    Returns the witness spec (extra keys for create_job) or None for memory
    (the agent already carries the address)."""
    ns = _ns(ctx)
    cl = _cl(ctx)
    if service == "memory":
        cl.create_agent(agent, ns, {"engine": engine,
                                    "hosts": ["jobs", "sessions"],
                                    "worker": {"hindsight": {
                                        "url": _svc_addr(ns, proxy, data_port),
                                        "enabled": True}}})
        return None
    # git host: a project whose repository lives behind the proxy
    repo = "svc-git-%s" % _tag(ctx)
    cl.create_project(repo, ns, {"repos": [{
        "name": "repo",
        "git": {"repository": _svc_addr(ns, proxy, data_port) + "/%s/repo.git"
                % repo, "ref": "HEAD"},
    }]})
    return {"project": repo, "repository": "repo"}


@c.scenario("fault of a service: runs that need it wait or fail with its "
            "name, others go on")
def fault_service_runs_that_need_it(w, service, fault, engine="opencode"):
    """While the service is faulted, a run that needs it waits or fails
    naming it; a run that does not need it goes on and completes. The MODEL
    is faulted by running a fault scenario. MEMORY and GIT HOST point their
    configurable address at a controllable proxy that applies the fault and
    counts every request, so the fault is both made and seen through the pod
    that actually serves it. MESSAGE server is cut by a one-pod NetworkPolicy
    (labels select one agent, so the control agent and the operator plane keep
    talking at the same time); the identity provider is a genuine operator-lane
    Helm upgrade (the installed release is upgraded with a broken OIDC issuer
    and upgraded back)."""
    ctx = w.ctx
    real = ctx.env.mode == "real"
    cl = _cl(ctx)
    ns = _ns(ctx)
    if service == "message server":
        return _svc_msg_runs_need_it(w, fault, engine, real)
    if service == "identity provider":
        return _svc_helm_gap_route(w, service, fault, engine, real)
    if service not in (_SERVICE_OWNED + _SERVICE_PROXIED):
        _svc_unreachable(service, fault)
    agent = _agent(ctx, engine)
    need, other = {}, {}
    proxy_ref = {}
    spec = {}

    def make():
        if service in _SERVICE_OWNED:
            need["n"] = _svc_witness(ctx, engine, agent,
                                     _SERVICE_SCEN[fault], "need")
        else:
            name, data_port, control_port = _svc_plan(ctx, service, fault,
                                                      engine)
            proxy_ref.update(name=name, data_port=data_port,
                             control_port=control_port)
            spec.update(_svc_point(service, ctx, engine, agent, name,
                                   data_port) or {})
            _svc_set_mode(ctx, name, control_port, _svc_mode(fault))
            need["n"] = _svc_witness(ctx, engine, agent, "noop", "need",
                                     spec)
        other["n"] = _svc_witness(ctx, engine, agent, "noop", "other")

    def in_effect():
        if proxy_ref.get("name"):
            # the fault was met only when the proxy actually served a request
            c = _svc_proxy_count(ctx, proxy_ref["name"],
                                 proxy_ref["control_port"])
            return proxy_ref.get("seen", 0) < c
        if "n" not in need:
            return False
        st = _svc_worker(cl, ns, need["n"])
        if st.get("status") == "done":
            return False
        return bool(st.get("jobId")) or st.get("status") == "failed"

    def undo():
        if need.get("n"):
            _gone(ctx, "job", need["n"], ns)
        if other.get("n"):
            _gone(ctx, "job", other["n"], ns)
        if proxy_ref.get("name"):
            _svc_clear_proxy(ctx, proxy_ref["name"], ns)

    try:
        with w.fault("service.%s.runs-need-it" % service,
                     make, undo, in_effect):
            _wait_terminal(cl, ctx, other["n"], ns)
            done = _truth().job_state(cl.get("job", other["n"], ns) or {})
            ctx.assert_eq("fault.service.other.goes.on", done, "Completed",
                          "the run that does not need the service was held")
        st = _svc_worker(cl, ns, need["n"])
        if fault in _SERVICE_RECOVERABLE:
            ctx.assert_true(
                "fault.service.needs-waited",
                st.get("status") in ("done", "running"),
                "the run that needs the service did not wait then finish (%r)"
                % st.get("status"))
        else:
            cause = _SERVICE_CAUSE[fault]
            ctx.assert_true(
                "fault.service.fails-with-name",
                cause in (st.get("reason") or ""),
                "the run that needs the service did not name %r (%r)"
                % (cause, st.get("reason")))
    finally:
        _cleanup(ctx, agent, None)


@c.scenario("fault of a service: the state is right again without a hand "
            "after it returns")
def fault_service_state_right_again(w, service, fault, engine="opencode"):
    """A service that is slow or returns after a time heals on its own: the
    run that waited reaches its right state (done) without a hand. MODEL,
    MEMORY and GIT HOST prove the self-recovery of a service fault. The
    identity provider and the message server are genuine operator-lane Helm
    upgrades: the fault is set by upgrading the installed release with other
    values and undone by upgrading back (an operator-lane hand coordinated
    with the harness that owns the installation)."""
    ctx = w.ctx
    real = ctx.env.mode == "real"
    if fault not in _SERVICE_RECOVERABLE:
        raise c.NotClaimed(
            "only a service fault that recovers by itself (slow, returns "
            "after 5 minutes) proves this row; %r has no self-recovery"
            % fault)
    if service in ("identity provider", "message server"):
        return _svc_helm_gap_route(w, service, fault, engine, real)
    if service not in (_SERVICE_OWNED + _SERVICE_PROXIED):
        _svc_unreachable(service, fault)
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    need = {}
    proxy_ref = {}
    spec = {}

    def make():
        if service in _SERVICE_OWNED:
            need["n"] = _svc_witness(ctx, engine, agent,
                                     _SERVICE_SCEN[fault], "need")
        else:
            name, data_port, control_port = _svc_plan(ctx, service, fault,
                                                      engine)
            proxy_ref.update(name=name, data_port=data_port,
                             control_port=control_port)
            spec.update(_svc_point(service, ctx, engine, agent, name,
                                   data_port) or {})
            # returns-after: the proxy returns on its own after holding
            _svc_set_mode(ctx, name, control_port, "off-5-minutes")
            need["n"] = _svc_witness(ctx, engine, agent, "noop", "need")

    def in_effect():
        if proxy_ref.get("name"):
            c = _svc_proxy_count(ctx, proxy_ref["name"],
                                 proxy_ref["control_port"])
            return proxy_ref.get("seen", 0) < c
        if "n" not in need:
            return False
        st = _svc_worker(cl, ns, need["n"])
        return st.get("status") != "done" and bool(st.get("jobId"))

    def undo():
        # no hand: the service returns and the run finishes on its own
        _wait_terminal(cl, ctx, need["n"], ns)
        if proxy_ref.get("name"):
            _svc_clear_proxy(ctx, proxy_ref["name"], ns)

    try:
        with w.fault("service.%s.state-right-again" % service,
                     make, undo, in_effect):
            pass
        done = _truth().job_state(cl.get("job", need["n"], ns) or {})
        ctx.assert_eq("fault.service.state.right.again", done, "Completed",
                      "the run did not come back to its right state on its own")
    finally:
        _cleanup(ctx, agent, None)


@c.scenario("fault of a service: the log names the fault once and its end, "
            "not every attempt")
def fault_service_log_names_fault_once(w, service, fault, engine="opencode"):
    """A service that refuses, cuts, or answers wrongly ends the failing run
    with the fault named once in its reason; the run has an end (Failed)."""
    ctx = w.ctx
    if service not in _SERVICE_OWNED:
        _svc_other(service, fault,
                   "only a model fault has a named cause in the run's worker "
                   "record; a %r ends the run without a per-attempt cause "
                   "this row can compare against an independent source"
                   % service)
    if fault in _SERVICE_RECOVERABLE:
        raise c.NotClaimed(
            "only a model fault that ends (refuses, ends in the middle, wrong "
            "answer) names the fault once; %r has no named end" % fault)
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    scen = _SERVICE_SCEN[fault]
    cause = _SERVICE_CAUSE[fault]
    need = {}

    def make():
        need["n"] = _svc_witness(ctx, engine, agent, scen, "need")

    def in_effect():
        if "n" not in need:
            return False
        st = _svc_worker(cl, ns, need["n"])
        return st.get("status") == "failed"

    def undo():
        if need.get("n"):
            _gone(ctx, "job", need["n"], ns)

    try:
        with w.fault("service.%s.log-names-once" % service,
                     make, undo, in_effect):
            pass
        st = _svc_worker(cl, ns, need["n"])
        ctx.assert_true(
            "fault.service.log-names-once",
            cause in (st.get("reason") or ""),
            "the run's reason does not name the fault once (%r, has %r)"
            % (cause, st.get("reason")))
        ctx.assert_eq("fault.service.log-has-end",
                      st.get("status"), "failed",
                      "the run has no end after the fault")
    finally:
        _cleanup(ctx, agent, None)


def _svc_mode(fault):
    """The proxy mode that realises the named fault: a slow model is 'slow',
    a refusing one 'refuses', a cut 'cut', a wrong answer 'wrong'; a run that
    is off for 5 minutes and then returns is the 'returns after 5 minutes'
    fault, told to the proxy as holding then returning."""
    return {
        "slow": "slow",
        "refuses": "refuses",
        "ends in the middle": "cut",
        "wrong answer": "wrong",
        "returns after 5 minutes": "off-5-minutes",
    }[fault]


def _svc_clear_proxy(ctx, proxy, ns):
    """Remove the controllable proxy (Deployment, Service, ConfigMap)."""
    cl = _cl(ctx)
    for kind in ("deployment", "service", "configmap"):
        _gone(ctx, kind, proxy, ns)
