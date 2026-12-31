"""Fake CronJob backend for --fake (J8).

Simulates the CronJob REST handler (internal/server/handlers/cronjob_handler.go)
and the CronJob controller (internal/controller/cronjob_controller.go) against
the shared FakeCluster object store. Child Jobs created by a trigger are real
lightweight (engine-free) Job CRs labelled ``kubeadp.io/cronjob=<name>``; those
labeled CRs are the independent source of truth the J8 cases read back via
cluster.get / cluster.list_labeled.
"""

from __future__ import annotations

import datetime as _dt
import uuid
from typing import Any, Dict, List, Optional

CRON_LABEL = "kubeadp.io/cronjob"
TRIGGER_ANN = "kubeadp.io/trigger"
STOP_ANN = "kubeadp.io/stop"
CRON_POLICIES = {"Allow", "Forbid", "Replace"}
DONE_PHASES = ("Completed", "Failed")


def _valid_cron(schedule: str) -> bool:
    """A 5-field cron expression (Minute|Hour|Dom|Month|Dow), mirroring the
    handler's ``cron.NewParser``. Enforces the numeric range of each field so
    an out-of-range value (e.g. minute ``99``) is rejected, as the real parser
    does."""
    parts = (schedule or "").split()
    if len(parts) != 5:
        return False
    bounds = ((0, 59), (0, 23), (1, 31), (1, 12), (0, 7))
    for p, (lo, hi) in zip(parts, bounds):
        if not p:
            return False
        for part in p.split(","):
            if part == "":
                return False
            if "/" in part:
                part = part.split("/", 1)[0]
            if part in ("*", "?"):
                continue
            for piece in part.split("-"):
                if not piece.isdigit():
                    return False
                if not (lo <= int(piece) <= hi):
                    return False
    return True


def _field_matches(expr: str, value: int, lo: int, hi: int) -> bool:
    """One cron field against one value: '*', '*/n', exact, lists, ranges."""
    for part in expr.split(","):
        if part == "*" or part == "?":
            return True
        step = 1
        if "/" in part:
            part, s = part.split("/", 1)
            step = int(s)
        if part == "*":
            start, end = lo, hi
        elif "-" in part:
            a, b = part.split("-", 1)
            start, end = int(a), int(b)
        else:
            start = end = int(part)
        if start <= value <= end and (value - start) % step == 0:
            return True
    return False


def _next_fire(schedule: str, after: _dt.datetime) -> _dt.datetime:
    """The next fire of a 5-field cron expression after `after` (UTC),
    the schedule loop the controller runs (cronjob_controller.go)."""
    bounds = ((0, 59), (0, 23), (1, 31), (1, 12), (0, 6))
    fields = schedule.split()
    candidate = after.replace(second=0, microsecond=0) + _dt.timedelta(minutes=1)
    for _ in range(366 * 24 * 60):
        if (_field_matches(fields[0], candidate.minute, *bounds[0])
                and _field_matches(fields[1], candidate.hour, *bounds[1])
                and _field_matches(fields[2], candidate.day, *bounds[2])
                and _field_matches(fields[3], candidate.month, *bounds[3])
                and _field_matches(fields[4], candidate.weekday(), *bounds[4])):
            return candidate
        candidate += _dt.timedelta(minutes=1)
    return candidate


def _rfc3339(t: _dt.datetime) -> str:
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def _parse_rfc3339(s: str) -> Optional[_dt.datetime]:
    try:
        return _dt.datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ")
    except (ValueError, TypeError):
        return None


def to_response(crd: Dict[str, Any]) -> Dict[str, Any]:
    spec = crd.get("spec") or {}
    st = crd.get("status") or {}
    jt = (spec.get("jobTemplate") or {}).get("spec") or {}
    resp: Dict[str, Any] = {
        "name": crd["metadata"]["name"],
        "namespace": crd["metadata"]["namespace"],
        "schedule": spec.get("schedule", ""),
        "concurrencyPolicy": spec.get("concurrencyPolicy", ""),
        "suspend": bool(spec.get("suspend")),
        "active": st.get("active", 0),
        "totalExecutions": st.get("totalExecutions", 0),
        "createdAt": crd["metadata"].get("creationTimestamp", ""),
        "labels": crd["metadata"].get("labels") or {},
        "jobTemplate": {"description": jt.get("description") or ""},
    }
    if spec.get("timeZone"):
        resp["timeZone"] = spec["timeZone"]
    if spec.get("maxRetainedJobs") is not None:
        resp["maxRetainedJobs"] = spec["maxRetainedJobs"]
    if spec.get("startingDeadlineSeconds") is not None:
        resp["startingDeadlineSeconds"] = spec["startingDeadlineSeconds"]
    if st.get("lastScheduleTime"):
        resp["lastScheduleTime"] = st["lastScheduleTime"]
    if st.get("lastSuccessfulTime"):
        resp["lastSuccessfulTime"] = st["lastSuccessfulTime"]
    if st.get("nextScheduleTime"):
        resp["nextScheduleTime"] = st["nextScheduleTime"]
    if st.get("conditions"):
        resp["conditions"] = st["conditions"]
    if jt.get("agentRef"):
        resp["jobTemplate"]["agentRef"] = {"name": (jt["agentRef"] or {}).get("name", "")}
    return resp


class FakeCronBackend:
    def __init__(self, cluster: Any, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace
        self._seq = 0

    def _key(self, name: str):
        return ("cronjob", self.namespace, name)

    def _crd(self, name: str) -> Optional[Dict[str, Any]]:
        return self.cluster.get("cronjob", name, self.namespace)

    def _ts(self) -> str:
        self._seq += 1
        return "2026-01-01T00:00:%02dZ" % (self._seq % 60)

    def _err(self, err: str, status: int, message: str = "") -> Dict[str, Any]:
        return {"code": status, "obj": {"error": err, "message": message, "code": status}}

    # -- REST handlers -----------------------------------------------------
    def create(self, body: Dict[str, Any]) -> Dict[str, Any]:
        body = body or {}
        schedule = body.get("schedule", "")
        name = body.get("name") or ("cronjob-" + uuid.uuid4().hex[:8])
        if schedule == "":
            return self._err("Schedule is required", 400)
        if not _valid_cron(schedule):
            return self._err("Invalid cron schedule", 400)
        cp = body.get("concurrencyPolicy", "")
        if cp and cp not in CRON_POLICIES:
            return self._err("Invalid concurrencyPolicy", 400,
                             "must be one of: Allow, Forbid, Replace")
        agent_ref = body.get("agentRef")
        if not (agent_ref or {}).get("name"):
            return self._err("Invalid request", 400, "agentRef is required: a job runs on an Agent")
        if self._crd(name) is not None:
            return self._err("CronJob already exists", 409)

        jt: Dict[str, Any] = {}
        if body.get("description"):
            jt["description"] = body["description"]
        jt["agentRef"] = {"name": agent_ref["name"]}
        # The run settings live in the job template (the real handler maps
        # the body fields onto jobTemplate.spec).
        if body.get("project"):
            jt["project"] = body["project"]
        if body.get("model"):
            jt["model"] = body["model"]
        spec: Dict[str, Any] = {"schedule": schedule, "jobTemplate": {"spec": jt}}
        if cp:
            spec["concurrencyPolicy"] = cp
        if body.get("timeZone"):
            spec["timeZone"] = body["timeZone"]
        if body.get("suspend"):
            spec["suspend"] = True
        if body.get("maxRetainedJobs") is not None:
            spec["maxRetainedJobs"] = body["maxRetainedJobs"]
        if body.get("startingDeadlineSeconds") is not None:
            spec["startingDeadlineSeconds"] = body["startingDeadlineSeconds"]

        crd = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "CronJob",
            "metadata": {"name": name, "namespace": self.namespace,
                         "uid": str(uuid.uuid4()), "creationTimestamp": self._ts(),
                         "labels": {}},
            "spec": spec,
            "status": {"active": 0, "totalExecutions": 0,
                       "nextScheduleTime": _rfc3339(_next_fire(
                           schedule, _dt.datetime.utcnow())),
                       "conditions": []},
        }
        self.cluster.apply(crd)
        return {"code": 201, "obj": to_response(self._crd(name))}

    def get(self, name: str) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        self._fire_due(crd)
        return {"code": 200, "obj": to_response(self._crd(name))}

    def list(self) -> Dict[str, Any]:
        for o in self.cluster.list("cronjob", self.namespace):
            self._fire_due(o)
        items = [to_response(o) for o in self.cluster.list("cronjob", self.namespace)]
        return {"code": 200, "obj": {"cronJobs": items, "total": len(items)}}

    def update(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        body = body or {}
        spec = crd["spec"]
        if body.get("schedule"):
            if not _valid_cron(body["schedule"]):
                return self._err("Invalid cron schedule", 400)
            spec["schedule"] = body["schedule"]
        if body.get("timeZone") is not None:
            spec["timeZone"] = body["timeZone"]
        if body.get("concurrencyPolicy"):
            if body["concurrencyPolicy"] not in CRON_POLICIES:
                return self._err("Invalid concurrencyPolicy", 400,
                                 "must be one of: Allow, Forbid, Replace")
            spec["concurrencyPolicy"] = body["concurrencyPolicy"]
        if body.get("suspend") is not None:
            spec["suspend"] = body["suspend"]
        if body.get("maxRetainedJobs") is not None:
            spec["maxRetainedJobs"] = body["maxRetainedJobs"]
        if body.get("startingDeadlineSeconds") is not None:
            spec["startingDeadlineSeconds"] = body["startingDeadlineSeconds"]
        if body.get("description") is not None:
            spec["jobTemplate"]["spec"]["description"] = body["description"]
        self.cluster.apply(crd)
        return {"code": 200, "obj": to_response(self._crd(name))}

    def delete(self, name: str) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        # Child Jobs carry an OwnerReference to the CronJob (createJob), so the
        # API server's garbage collector removes them with the parent.
        for j in self._children(name):
            self.cluster.objects.pop(("job", self.namespace,
                                      (j.get("metadata") or {}).get("name", "")), None)
        self.cluster.objects.pop(self._key(name), None)
        return {"code": 204, "obj": None}

    def _set_suspend(self, name: str, val: bool) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        crd["spec"]["suspend"] = val
        # cronjob_controller.go:131-135: a suspended CronJob carries
        # Ready=False/Suspended until it is resumed.
        conds = crd["status"].setdefault("conditions", [])
        ready = {"type": "Ready", "lastTransitionTime": self._ts()}
        for c in conds:
            if c.get("type") == "Ready":
                ready = c
                break
        if val:
            crd["status"].pop("nextScheduleTime", None)
            ready.update({"status": "False", "reason": "Suspended",
                          "message": "CronJob is suspended"})
        else:
            crd["status"]["nextScheduleTime"] = _rfc3339(_next_fire(
                crd["spec"].get("schedule", "* * * * *"),
                _dt.datetime.utcnow()))
            ready.update({"status": "True", "reason": "Scheduled",
                          "message": "Waiting for next schedule"})
        if ready not in conds:
            conds.append(ready)
        self.cluster.apply(crd)
        return {"code": 200, "obj": to_response(self._crd(name))}

    def suspend(self, name: str) -> Dict[str, Any]:
        return self._set_suspend(name, True)

    def resume(self, name: str) -> Dict[str, Any]:
        return self._set_suspend(name, False)

    def _precheck(self, crd: Dict[str, Any]) -> tuple:
        """Mirror controller.TriggerPrecheck: (reason, message) of the skip,
        or ("", "") when a child Job will be created."""
        spec = crd.get("spec") or {}
        if spec.get("suspend"):
            return ("Suspended", "CronJob is suspended")
        if self._at_retained(crd):
            mrj = spec.get("maxRetainedJobs")
            return ("MaxRetainedJobsReached",
                    "Cannot create Jobs: %d/%d retained Jobs"
                    % (len(self._children(crd["metadata"]["name"])), mrj))
        active = self._active(crd)
        policy = spec.get("concurrencyPolicy") or "Forbid"
        if active and policy == "Forbid":
            return ("ActiveJobExists",
                    "%d active Job(s) (concurrencyPolicy: Forbid)" % len(active))
        return ("", "")

    def trigger(self, name: str) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        self._fire_due(crd)
        crd = self._crd(name)
        # Handler prechecks (409 when the trigger is skipped), then always
        # sets the annotation; the controller removes it + reconciles.
        reason, message = self._precheck(crd)
        crd.setdefault("metadata", {}).setdefault("annotations", {})[TRIGGER_ANN] = "true"
        self.cluster.apply(crd)
        self._reconcile(name)
        if reason:
            return self._err("CronJob trigger skipped", 409, message)
        # cronjob_controller.go:176: a manual trigger that creates the Job
        # emits Triggered.
        self.cluster._emit("CronJob", name, "Triggered")
        return {"code": 200, "obj": {"message": 'CronJob "%s" triggered' % name}}

    def history(self, name: str) -> Dict[str, Any]:
        crd = self._crd(name)
        if crd is None:
            return self._err("CronJob not found", 404)
        self._fire_due(crd)
        items = sorted(self._children(name),
                       key=lambda j: (j.get("metadata") or {}).get("creationTimestamp", ""),
                       reverse=True)
        jobs = [{"name": (j.get("metadata") or {}).get("name", ""),
                 "namespace": (j.get("metadata") or {}).get("namespace", ""),
                 "phase": (j.get("status") or {}).get("phase", ""),
                 "agentRef": (j.get("spec") or {}).get("agentRef", "")} for j in items]
        return {"code": 200, "obj": {"jobs": jobs, "total": len(items)}}

    # -- controller --------------------------------------------------------
    def _children(self, name: str) -> List[Dict[str, Any]]:
        return self.cluster.list_labeled("job", self.namespace, CRON_LABEL, name)

    def _active(self, crd: Dict[str, Any]) -> List[Dict[str, Any]]:
        name = crd["metadata"]["name"]
        return [j for j in self._children(name)
                if (j.get("status") or {}).get("phase") not in DONE_PHASES]

    def _at_retained(self, crd: Dict[str, Any]) -> bool:
        mrj = (crd.get("spec") or {}).get("maxRetainedJobs")
        if mrj is None:
            return False
        return len(self._children(crd["metadata"]["name"])) >= mrj

    def _create_child(self, crd: Dict[str, Any]) -> Dict[str, Any]:
        name = crd["metadata"]["name"]
        jt = (crd.get("spec", {}).get("jobTemplate", {}).get("spec", {})) or {}
        agent = (jt.get("agentRef") or {}).get("name", "")
        self._seq += 1
        jobname = "%s-%d" % (name, 1000000000 + self._seq)
        # The controller materializes the job template as the Job spec:
        # the child runs with every setting the template carries, not a
        # hand-picked subset (internal/controller/cronjob_controller.go
        # buildJobFromTemplate).
        job_spec: Dict[str, Any] = dict(jt)
        if not job_spec.get("agentRef") and agent:
            job_spec["agentRef"] = {"name": agent}
        job = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": jobname, "namespace": self.namespace,
                         "uid": str(uuid.uuid4()), "creationTimestamp": self._ts(),
                         "labels": {CRON_LABEL: name}, "annotations": {},
                         # The job controller owns every Job it admits, cron
                         # children included (kubeadp.io/worker-job).
                         "finalizers": ["kubeadp.io/worker-job"]},
            "spec": job_spec,
            "status": {"phase": "Running", "jobId": jobname},
        }
        self.cluster.apply(job)
        return job

    def _set_cond(self, crd: Dict[str, Any], reason: str, msg: str,
                  status: str = "True") -> None:
        st = crd["status"]
        st["conditions"] = [c for c in st.get("conditions", []) if c.get("reason") != reason]
        st["conditions"].append({"type": "Ready", "status": status,
                                 "reason": reason, "message": msg,
                                 "lastTransitionTime": self._ts()})

    def _stop_child(self, job: Dict[str, Any]) -> None:
        # Mirror stopJob + the Job controller: the stop annotation is applied
        # and the (Running) Job is finished as Completed.
        job.setdefault("metadata", {}).setdefault("annotations", {})[STOP_ANN] = "true"
        job["status"]["phase"] = "Completed"
        self.cluster.apply(job)

    def _fire_due(self, crd: Dict[str, Any]) -> None:
        """The scheduled path of the controller (cronjob_controller.go
        :143-176, :428-435): every pass fires the schedules that came
        due, under the concurrency policy."""
        if crd.get("spec", {}).get("suspend"):
            return
        name = crd["metadata"]["name"]
        nxt = _parse_rfc3339(crd["status"].get("nextScheduleTime", ""))
        if nxt is None:
            return
        now = _dt.datetime.utcnow()
        while nxt <= now:
            reason, _msg = self._precheck(crd)
            if reason == "MaxRetainedJobsReached":
                pass  # the schedule is skipped and advanced
            elif reason == "ActiveJobExists":
                pass  # Forbid: skipped while a child runs
            else:
                if self._active(crd):
                    # Replace stops the active children first and says
                    # so (:428-435).
                    self.cluster._emit("CronJob", name, "ReplacedJobs")
                    for job in self._active(crd):
                        self._stop_child(job)
                self._create_child(crd)
            crd["status"]["lastScheduleTime"] = _rfc3339(nxt)
            nxt = _next_fire(crd["spec"].get("schedule", "* * * * *"), nxt)
        crd["status"]["nextScheduleTime"] = _rfc3339(nxt)
        self.cluster.apply(crd)

    def _reconcile(self, name: str) -> None:
        # Mirror the real MANUAL-TRIGGER path (cronjob_controller.go): it
        # shares its gates with the scheduled path — suspended, retained
        # limit, then concurrencyPolicy (Forbid skips, Replace stops actives
        # first, Allow proceeds) — and sets a status condition for every
        # outcome.
        crd = self._crd(name)
        if crd is None:
            return
        # The annotation is consumed on every pass (even while suspended), so
        # a trigger set while suspended cannot leak and fire after a resume.
        (crd.get("metadata", {}).get("annotations") or {}).pop(TRIGGER_ANN, None)
        spec = crd["spec"]
        st = crd["status"]
        if spec.get("suspend"):
            st.pop("nextScheduleTime", None)
            self._set_cond(crd, "Suspended", "CronJob is suspended", "False")
            self.cluster.apply(crd)
            return
        reason, message = self._precheck(crd)
        if reason == "MaxRetainedJobsReached":
            self._set_cond(crd, "MaxRetainedJobsReached", message, "False")
            self.cluster.apply(crd)
            return
        if reason == "ActiveJobExists":
            self._set_cond(crd, "ActiveJobExists", message, "True")
            self.cluster.apply(crd)
            return
        # Replace stops the active children first.
        if self._active(crd):
            self.cluster._emit("CronJob", name, "ReplacedJobs")
        for job in self._active(crd):
            self._stop_child(job)
        self._create_child(crd)
        st["lastScheduleTime"] = self._ts()
        st["totalExecutions"] = st.get("totalExecutions", 0) + 1
        st["active"] = len(self._active(crd))
        self._set_cond(crd, "Scheduled", "Job created successfully", "True")
        self.cluster.apply(crd)
