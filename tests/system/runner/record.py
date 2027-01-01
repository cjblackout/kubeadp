# Copyright Contributors to the kubeadp project
"""SurfaceRecorder: what one passing case PROVED about the product.

A surface counts as covered only when ctx.prove(...) checked its result:

1. The client hooks (REST request answered, manifest accepted by the API
   server) call rest()/worker()/manifest() with the OBSERVED answer. A 2xx
   (or 101) REST answer records the matched route pattern in `applied` --
   the call happened, but it proves nothing by itself. A 4xx/5xx answer
   records the matched route in `refused` -- the route answered, but the
   call was refused, so it can never cover the route by itself (dump()
   keeps such a route out of `covered` when no successful call to it
   happened in the same case; the case may still prove the refusal of a
   CRD rule through ctx.prove). A manifest records its spec-field paths
   in `applied` only after the API server (or the fake in its place)
   accepted the object.
2. ctx.prove(...) asserts a result and records the surface in one step;
   there is no way to record without an assertion. For the 'rest' and
   'worker' kinds the surface may be the concrete 'METHOD <path>' the case
   called; it is normalized to the route pattern of the surface registry.
   A route is covered by proving the CONTENT of its answer or the EFFECT
   of the call in the cluster, the pod or the mock -- never by a status
   code alone (the linter refuses that).
3. The combination and sequence figures are recorded from what really
   happened: an accepted manifest records the dimension-value PAIRS the
   object carries (kind 'pair', auto-extracted from tests/system/model),
   and ctx.observe(...) records a state transition the case WATCHED on a
   cluster object (kinds 'transition' and 'transition_pair', consecutive
   per object key). Unknown transitions land in 'unmatched'.

dump() returns {'mode', 'case', 'engine', 'covered': {kind: [surfaces]},
'applied': {kind: [surfaces]}, and 'refused': {kind: [surfaces]} when the
case was refused somewhere}. Only the 'covered' bucket feeds the coverage
gate; 'applied' is reported in its own column so it is visible what a case
set up or called without proving; 'refused' keeps a surface that answered
only with refusals visible without covering it.
"""

from __future__ import annotations

import re
from typing import Any, Dict, List, Optional

INDEX_RE = re.compile(r"\[\d+\]")


def _route_tables() -> tuple:
    """(rest_patterns, worker_patterns) from tests/coverage/surfaces.py.

    Lazy import: the extractor lives outside the runner package and is only
    needed when a client hook fires. Patterns are 'METHOD <path>' ids.
    """
    from pathlib import Path

    import sys

    cov = str(Path(__file__).resolve().parents[2] / "coverage")
    if cov not in sys.path:
        sys.path.insert(0, cov)
    import surfaces as _surfaces

    rest = ["%s %s" % (r["method"], r["pattern"]) for r in _surfaces.load_rest_routes()]
    worker = ["%s %s" % (r["method"], r["path"]) for r in _surfaces.load_worker_routes()]
    return rest, worker


def _match_route(method: str, path: str, patterns: List[str]) -> Optional[str]:
    """Best-matching 'METHOD <pattern>' for a concrete call, or None.

    A pattern matches when the method is equal, the segment count matches
    and every literal segment is equal ({x} segments match anything). The
    best match is the one with the most literal segments.
    """
    mparts = path.strip("/").split("/") if path else []
    best = None
    best_score = -1
    for pat in patterns:
        pm, _, pp = pat.partition(" ")
        if pm != method:
            continue
        parts = pp.strip("/").split("/") if pp else []
        if len(parts) != len(mparts):
            continue
        score = 0
        ok = True
        for lit, seg in zip(parts, mparts):
            if lit.startswith("{") and lit.endswith("}"):
                continue
            if lit != seg:
                ok = False
                break
            score += 1
        if ok and score > best_score:
            best = pat
            best_score = score
    return best


# Operator route (exact registry id) -> daemon routes that served it.
#
# Derived from the product's own call sites, not guessed:
# - server handlers proxy through internal/kubeadp.Client (each mapping names
#   the handler and the client call);
# - job actions travel operator -> controller executeWorkerAction
#   (internal/controller/job_actions.go) -> the worker daemon;
# - sessions and run credentials are applied by the controller
#   (agentsession_apply.go, access_token.go, run_creds.go);
# - the A2A mesh delivers through the target agent's daemon
#   (a2a_messages_handler.go withWorker -> DeliverA2AMessage).
# An operator route missing here reaches no daemon route (CRD-only paths).
WORKER_MAP: Dict[str, tuple] = {
    # agent_worker.go / worker_proxy_handler.go:40 DoRaw POST /api/v1/jobs
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs": ("POST /api/v1/jobs",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs": ("GET /api/v1/jobs",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair": ("POST /api/v1/jobs/repair",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info": ("GET /api/v1/info",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities": ("GET /api/v1/capabilities",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models": ("GET /api/v1/models",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota": ("GET /api/v1/quota",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects": ("GET /api/v1/projects",),
    "GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches": ("GET /api/v1/projects/{name}/branches",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc": ("POST /api/v1/gc",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init": ("POST /api/v1/init",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status": ("GET /api/v1/auth/status",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods": ("GET /api/v1/auth/methods",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start": ("POST /api/v1/auth",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code": ("POST /api/v1/auth/code",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel": ("POST /api/v1/auth/cancel",),
    "PUT /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials": ("PUT /api/v1/auth/credentials",),
    "DELETE /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}": ("DELETE /api/v1/auth/credentials/{provider}",),
    "GET /api/v1/namespaces/{namespace}/agents/{name}/quota": ("GET /api/v1/quota",),
    "POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh": ("POST /api/v1/quota/refresh",),
    # agent_terminal_handler.go: Info + Wait while the terminal is open
    "GET /api/v1/namespaces/{namespace}/agents/{name}/terminal": ("GET /api/v1/info", "POST /api/v1/jobs/wait"),
    # agentsession_terminal_handler.go: bridge to the orchestrator's attach
    "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal": ("GET /api/v1/sessions/{name}/attach",),
    # agentsession_handler.go: session controls and transcripts
    "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start": ("POST /api/v1/sessions/{name}/start",),
    "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop": ("POST /api/v1/sessions/{name}/stop",),
    "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart": ("POST /api/v1/sessions/{name}/restart",),
    "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log": ("GET /api/v1/sessions/{name}/log",),
    "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/files": ("GET /api/v1/sessions/{name}/files",),
    "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/cat": ("GET /api/v1/sessions/{name}/cat",),
    "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message": ("POST /api/v1/sessions/{name}/message",),
    # the controller applies and deletes sessions through the daemon
    # (agentsession_apply.go SessionGet + ApplySession/DeleteSession)
    "GET /api/v1/namespaces/{namespace}/agentsessions/{name}": ("GET /api/v1/sessions/{name}",),
    "POST /api/v1/namespaces/{namespace}/agentsessions/": ("PUT /api/v1/sessions/{name}",),
    "DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}": ("DELETE /api/v1/sessions/{name}",),
    # job read surfaces (job_actions.go / job_session_handler.go, resolved
    # from the Job's status.jobId); the transcript reads the data plane of
    # /log (jobs.go TranscriptPortion)
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/logs": ("GET /api/v1/jobs/{job_id}/log",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/session": ("GET /api/v1/jobs/{job_id}",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages": ("GET /api/v1/jobs/{job_id}/log",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/events": ("GET /api/v1/jobs/{job_id}/events",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/report": ("GET /api/v1/jobs/{job_id}/result",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/todo": ("GET /api/v1/jobs/{job_id}/todo",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions": ("GET /api/v1/jobs/{job_id}/permissions",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/export": ("GET /api/v1/jobs/{job_id}/export",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/diff": ("GET /api/v1/jobs/{job_id}/diff",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/files": ("GET /api/v1/jobs/{job_id}/files",),
    "GET /api/v1/namespaces/{namespace}/jobs/{name}/cat": ("GET /api/v1/jobs/{job_id}/cat",),
    # job actions (job_actions.go executeWorkerAction); resume and unrevert
    # are pause-with-paused-false and revert-with-empty-commit; fork and
    # review create Job objects and call no worker route
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/kill": ("POST /api/v1/jobs/{job_id}/kill",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/stop": ("POST /api/v1/jobs/{job_id}/kill",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/retry": ("POST /api/v1/jobs/{job_id}/retry",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/message": ("POST /api/v1/jobs/{job_id}/message",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt": ("POST /api/v1/jobs/{job_id}/interrupt",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/pause": ("POST /api/v1/jobs/{job_id}/pause",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/resume": ("POST /api/v1/jobs/{job_id}/pause",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/compact": ("POST /api/v1/jobs/{job_id}/compact",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/revert": ("POST /api/v1/jobs/{job_id}/revert",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert": ("POST /api/v1/jobs/{job_id}/revert",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/commit": ("POST /api/v1/jobs/{job_id}/commit",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/discard": ("POST /api/v1/jobs/{job_id}/discard",),
    "POST /api/v1/namespaces/{namespace}/jobs/{name}/clean": ("DELETE /api/v1/jobs/{job_id}/clean",),
    # access tokens (controller/access_token.go)
    "PUT /api/v1/namespaces/{namespace}/jobs/{name}/access": ("PUT /api/v1/jobs/{job_id}/access-token",),
    "PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access": ("PUT /api/v1/sessions/{name}/access-token",),
    # (the run-credentials routes PUT/DELETE /api/v1/{jobs,sessions}/.../credentials
    # are delivered by run_creds.go only when the run carries spec.credentials;
    # they are proven by the run-credentials journey, not mapped here)
    # A2A mesh: the server delivers to the target agent's daemon
    # (a2a_messages_handler.go:421 withWorker -> DeliverA2AMessage)
    "POST /api/v1/a2a/v1/messages": ("POST /api/v1/a2a/deliver",),
    # A2A read (a2a_read_handler.go:210-226 worker.Files/Cat/Fetch; Fetch is
    # the archive route, jobs.go:961)
    "POST /api/v1/a2a/v1/read": ("GET /api/v1/jobs/{job_id}/files", "GET /api/v1/jobs/{job_id}/cat", "GET /api/v1/jobs/{job_id}/archive"),
    # project branches (projects.go ProjectBranches)
    "GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches": ("GET /api/v1/projects/{name}/branches",),
}


class SurfaceRecorder:
    """Per-case surface usage; one instance per case run."""

    def __init__(self, mode: str = "", case: str = "", engine: str = "") -> None:
        self.mode = mode
        self.case = case
        self.engine = engine
        self._covered: Dict[str, set] = {}
        self._applied: Dict[str, set] = {}
        # Refused answers (4xx/5xx routes, non-zero cli exits) per kind:
        # visible in the dump, and kept out of 'covered' by dump() when no
        # successful call to the same surface happened in this case.
        self._refused: Dict[str, set] = {}
        # Surfaces with a SUCCESSFUL answer in this case (2xx route answer,
        # zero-exit cli command): the counterpart of _refused that decides
        # whether a refusal keeps a surface open.
        self._succeeded: Dict[str, set] = {}
        self._unmatched: set = set()
        self._objects: Dict[tuple, Dict[str, Any]] = {}
        # Kinds of the manifests the API server accepted (see
        # framework.started_a_pod): a case that accepted none of the pod
        # starting kinds runs its pods nowhere and is not re-run on the
        # second pod runtime.
        self._kinds: set = set()
        # Set by pin_runtime(): the case manages the pod runtime itself,
        # so Cluster.apply must not inject the pass's runtimeClassName.
        self.runtime_pinned = False
        # Who drives the runs of this case and with what authority: merged
        # into every run's dimension view so the caller dimensions pair with
        # the object settings the same workflow carries.
        self._run_context: Dict[str, str] = {}
        self._role_provider = None
        self._last_transition: Dict[str, str] = {}

    # -- client hooks (called by the REST/cluster wrappers) ----------------

    def rest(self, method: str, path: str, status: int) -> None:
        """A REST answer arrived. A 2xx/101 answer puts the matched route
        into 'applied' (the call was made and accepted); it becomes covered
        only through ctx.prove of its content or effect. A 4xx/5xx answer
        records the matched route as refused: the route answered, but the
        call was refused, so it can never cover the route by itself."""
        path = path.split("?", 1)[0]
        rec = _match_route(method, path, _route_tables_cached()[0])
        if rec is None:
            if 200 <= status < 300 or status == 101:
                self._unmatched.add("%s %s" % (method, path))
            return
        if 200 <= status < 300 or status == 101:
            self._applied.setdefault("rest", set()).add(rec)
            self._succeeded.setdefault("rest", set()).add(rec)
        else:
            self._refused.setdefault("rest", set()).add(rec)

    def worker(self, method: str, path: str, status: int) -> None:
        """A daemon (worker) answer arrived; same rule as rest()."""
        path = path.split("?", 1)[0]
        rec = _match_route(method, path, _route_tables_cached()[1])
        if rec is None:
            if 200 <= status < 300 or status == 101:
                self._unmatched.add("worker %s %s" % (method, path))
            return
        if 200 <= status < 300 or status == 101:
            self._applied.setdefault("worker", set()).add(rec)
            self._succeeded.setdefault("worker", set()).add(rec)
        else:
            self._refused.setdefault("worker", set()).add(rec)

    def set_context(self, caller: str = "", caller_role: str = "") -> None:
        """Declare the caller plane of this case's runs (who started them)."""
        if caller:
            self._run_context["caller"] = caller
        if caller_role:
            self._run_context["caller-role"] = self._universe_role(caller_role)

    @staticmethod
    def _universe_role(role: str) -> str:
        """Map the journey's persona names onto the model's caller-role
        values (a namespace-bound caller is 'namespace-scoped', an
        explicit grant list 'custom-rules')."""
        if role.startswith("single:") or role.startswith("namespace:"):
            return "namespace-scoped"
        if role in ("custom", "custom-rules"):
            return "custom-rules"
        return role

    def set_role_provider(self, provider) -> None:
        """Read the caller-role at manifest time (journeys switch roles
        mid-case; the recorded pair must carry the role that created the
        object, not the case's first role)."""
        self._role_provider = provider

    # -- refusal hooks (called by Context and the client wrappers) ---------

    def refuse(self, kind: str, surface: str) -> None:
        """The surface answered but REFUSED the call (a 4xx/5xx route
        answer, a non-zero exit of a proven cli command). The report shows
        it, and dump() keeps it out of 'covered' when no successful call
        to the same surface happened in this case: a surface that is only
        ever called in refusals must stay open."""
        self._refused.setdefault(kind, set()).add(surface)

    def success(self, kind: str, surface: str) -> None:
        """A successful answer for this surface in this case (a 2xx route
        answer, a zero-exit cli command): cancels the refusal for this
        case, the surface may be covered."""
        self._succeeded.setdefault(kind, set()).add(surface)

    def option(self, flag: str) -> None:
        """A command-line option a zero-exit run passed (prove_cli):
        covers the 'option of the command line' point for that flag."""
        self._covered.setdefault("cli_option", set()).add(flag)

    def accepted_kinds(self) -> set:
        """Kinds of the manifests the API server accepted in this case."""
        return set(self._kinds)

    def pin_runtime(self) -> None:
        """This case manages the pod runtime itself: it asserts the
        runtimeClassName an Agent gets from its own template or from the
        KubeadpConfig agentDefaults, so the gvisor pass must not inject
        its own runtimeClassName onto the agents the case creates (an
        agent-level value would outrank the one under test and break the
        case's assertion)."""
        self.runtime_pinned = True

    def manifest(self, obj: Dict[str, Any]) -> None:
        """The API server ACCEPTED a manifest: its spec fields and
        kubeadp.io keys move to the 'applied' bucket (the case set them up).
        They become covered only through ctx.prove(...) of their effect.
        The dimension values the object carries are recorded as value
        PAIRS (within the object, and against the referenced agent when
        the workload names one) -- what the case really configured."""
        kind = str((obj or {}).get("kind") or "")
        if kind:
            self._kinds.add(kind)
        spec = (obj or {}).get("spec")
        if kind and isinstance(spec, dict):
            self._walk(spec, "%s.spec" % kind, "crd_field", root=True)
        self._walk_kubeadp_io(obj or {})
        self._record_pairs(obj or {})

    def _record_pairs(self, obj: Dict[str, Any]) -> None:
        """Record what ONE run carried: the '<a>+<b>' pairs of its
        dimension values and the triples of core settings.

        The settings of a run belong together: a Job/AgentSession is merged
        with its Agent and the Agent's Project (model merge_run) and the
        pairs are recorded for the run, not for a single object. Objects
        without a run context (Agent, Project, CronJob) record their own
        dimensions.

        They go to 'applied', not 'covered': accepting the object shows the
        product STORED the values, it does not show a run carrying them. A
        pair/triple counts 'covered' only when the run that carried the
        settings shows the effect, which ctx.prove_run records once the
        case read the settings back from the product."""
        kind = obj.get("kind")
        name = str(((obj.get("metadata") or {}).get("name")) or "")
        self._objects[(kind, name)] = obj
        spec = obj.get("spec") or {}
        ref = None
        if isinstance(spec, dict):
            ref = (spec.get("agentRef") or {}).get("name")
            if not ref and kind == "CronJob":
                jt = (spec.get("jobTemplate") or {}).get("spec") or {}
                ref = (jt.get("agentRef") or {}).get("name")
        # A Job that a CronJob created (label kubeadp.io/cronjob) records
        # the schedule as its caller, not the REST plane of this case.
        ctx = dict(self._run_context)
        if self._role_provider is not None:
            try:
                ctx["caller-role"] = self._universe_role(
                    self._role_provider() or "admin")
            except Exception:
                pass
        labels = (obj.get("metadata") or {}).get("labels") or {}
        if kind == "Job" and labels.get("kubeadp.io/cronjob"):
            ctx["caller"] = "cronjob"
        if kind in ("Job", "AgentSession", "CronJob") and ref:
            agent_obj = self._objects.get(("Agent", ref))
            proj_name = None
            if agent_obj:
                projects = (agent_obj.get("spec") or {}).get("projects") or []
                proj_name = ((projects[0] or {}).get("name") if projects else None)
            if not proj_name and isinstance(spec.get("project"), str):
                proj_name = spec.get("project")
            project_obj = self._objects.get(("Project", proj_name)) if proj_name else None
            dims = _dimensions_merge_run(obj, agent_obj, project_obj)
            if kind == "CronJob":
                # A schedule's run also carries the settings its job
                # template materializes onto the child (the effective
                # configuration of a cron-triggered run). The template's
                # explicit value outranks the run-level defaults.
                jt = ((spec.get("jobTemplate") or {}).get("spec")) or {}
                if jt:
                    # The template is the child job's spec: its values are
                    # the runs' effective settings and outrank what the
                    # project or the run-level defaults carry.
                    for k, v in _dimensions_extract(
                            {"kind": "Job", "spec": jt}).items():
                        dims[k] = v
        else:
            dims = _dimensions_extract(obj)
        for k, v in ctx.items():
            dims.setdefault(k, v)
        dims = {k: v for k, v in dims.items() if v}
        if not dims:
            return
        vals = sorted(dims.items())
        for i, (da, va) in enumerate(vals):
            for db, vb in vals[i + 1:]:
                if da == db:
                    continue
                a, b = sorted(("%s=%s" % (da, va), "%s=%s" % (db, vb)))
                self._applied.setdefault("pair", set()).add("%s+%s" % (a, b))
        for t in _dimensions_triples_of(dims):
            self._applied.setdefault("triple", set()).add(t)

    def observe(self, resource: str, action: str, from_state: str,
                to_state: str, key: str = "", observed: str = "") -> None:
        """The case WATCHED a state transition on a cluster object (the
        journey asserts the states itself; observe only records). The
        transition and the pair with the previous transition on the same
        object are covered when the model knows them; unknown ones land in
        'unmatched' so the model gap stays visible."""
        tid = _transitions_module().transition_id(
            {"resource": resource, "from": from_state, "action": action, "to": to_state})
        seen = self._covered if observed == to_state else self._applied
        if tid in _model_transitions_cached():
            seen.setdefault("transition", set()).add(tid)
        else:
            self._unmatched.add(tid)
            return
        k = key or resource
        prev = self._last_transition.get(k)
        self._last_transition[k] = tid
        if prev:
            prev_to = prev.rsplit("--> ", 1)[-1]
            if prev_to == (from_state or "new"):
                pair = "%s => %s" % (prev, tid)
                if pair in _model_pairs_cached():
                    seen.setdefault("transition_pair", set()).add(pair)
                else:
                    self._unmatched.add(pair)

    # -- prove hooks (called by Context.prove*) ----------------------------

    def prove_condition(self, kind: str, ctype: str, status: str,
                        reason: str) -> None:
        """Record '<Kind>:<Type>=<Status>/<Reason>' with the CRD kind name
        (the journey's lowercase kind is mapped to the universe's kind)."""
        self.prove("condition", "%s:%s=%s/%s"
                   % (_crd_kind(kind), ctype, status, reason))

    def covered_points(self) -> Dict[str, set]:
        return {k: set(v) for k, v in self._covered.items()}

    def restore_covered(self, points: Dict[str, set]) -> None:
        self._covered = points

    def prove(self, kind: str, surface: str) -> None:
        """An assertion checked this surface's result: cover it now.

        For 'rest'/'worker' the surface may be the concrete 'METHOD <path>'
        the case called; it is normalized to the registry's route pattern.
        A concrete path that matches no pattern is kept under 'unmatched'
        so the discrepancy stays visible.

        Proving an operator route marks the daemon routes that served it as
        applied, not as covered: the server and the controller reached the worker daemon through
        the mapped path (WORKER_MAP), so the answer the assertion checked
        came from the daemon's route.
        """
        if " " in kind:
            raise ValueError("%r is the label of a kind, not the kind: coverage.py KINDS would count nothing" % kind)
        if kind in ("rest", "worker"):
            method, _, path = surface.partition(" ")
            path = path.split("?", 1)[0]
            rec = _match_route(method, path, _route_tables_cached()[0 if kind == "rest" else 1])
            if rec is None:
                self._unmatched.add("%s %s" % (method, path))
                return
            surface = rec
            if kind == "rest":
                for worker_route in WORKER_MAP.get(rec, ()):
                    self._applied.setdefault("worker", set()).add(worker_route)
        self._covered.setdefault(kind, set()).add(surface)
        if kind == "rest" and self._role_provider is not None:
            try:
                role = self._role_provider()
            except Exception:
                role = ""
            if role:
                # The route answered under the role the run carried: the
                # 'route x role' point is proven by the same assertion.
                self._covered.setdefault(
                    "rest_role", set()).add("%s as %s" % (surface, role))

    # -- internal walkers ---------------------------------------------------

    def _walk(self, node: Any, path: str, kind: str, root: bool = False) -> None:
        if isinstance(node, dict):
            if not root:
                self._applied.setdefault(kind, set()).add(path)
            for key, value in node.items():
                self._walk(value, "%s.%s" % (path, key), kind)
        elif isinstance(node, list):
            if node and not root:
                self._applied.setdefault(kind, set()).add(path)
                self._applied.setdefault(kind, set()).add(path + "[]")
            for item in node:
                self._walk(item, path + "[]", kind)
        else:
            if not root:
                self._applied.setdefault(kind, set()).add(path)

    def _walk_kubeadp_io(self, node: Any) -> None:
        if isinstance(node, dict):
            for key, value in node.items():
                if str(key).startswith("kubeadp.io/"):
                    self._applied.setdefault("kubeadp_io", set()).add(str(key))
                self._walk_kubeadp_io(value)
        elif isinstance(node, list):
            for item in node:
                if isinstance(item, str) and item.startswith("kubeadp.io/"):
                    self._applied.setdefault("kubeadp_io", set()).add(item)
                else:
                    self._walk_kubeadp_io(item)

    # -- output --------------------------------------------------------------

    def dump(self) -> Dict[str, Any]:
        # A covered surface that was refused in this case and never got a
        # successful answer to it does not count as proven: the case proved
        # the refusal (its error content, its effect), not the surface's
        # work. It moves to 'refused', and the gate -- which reads only
        # 'covered' -- keeps it open. A surface with a successful call in
        # the same case stays covered.
        refused = {k: set(v) for k, v in self._refused.items()}
        covered: Dict[str, list] = {}
        for kind, values in self._covered.items():
            kept = {s for s in values
                    if s not in refused.get(kind, set())
                    or s in self._succeeded.get(kind, set())}
            moved = values - kept
            if kept:
                covered[kind] = sorted(kept)
            if moved:
                refused.setdefault(kind, set()).update(moved)
        # A surface that ALSO got a successful answer in this case is not
        # refusal-only, so it leaves the 'refused' view.
        for kind in list(refused):
            refused[kind] -= self._succeeded.get(kind, set())
            if not refused[kind]:
                del refused[kind]
        applied = {k: sorted(v) for k, v in self._applied.items()}
        if self._unmatched:
            covered["unmatched"] = sorted(self._unmatched)
        out = {
            "mode": self.mode,
            "case": self.case,
            "engine": self.engine,
            "covered": covered,
            "applied": applied,
        }
        if refused:
            out["refused"] = {k: sorted(v) for k, v in refused.items()}
        return out


_ROUTES_CACHE: Optional[tuple] = None


def _route_tables_cached() -> tuple:
    global _ROUTES_CACHE
    if _ROUTES_CACHE is None:
        _ROUTES_CACHE = _route_tables()
    return _ROUTES_CACHE


_KIND_CACHE: Optional[dict] = None


def _crd_kind(kind: str) -> str:
    """Map a case's lowercase kind to the CRD kind name the surface
    universe uses ('job' -> 'Job', 'agentsession' -> 'AgentSession')."""
    global _KIND_CACHE
    if _KIND_CACHE is None:
        from pathlib import Path

        import sys

        cov = str(Path(__file__).resolve().parents[2] / "coverage")
        if cov not in sys.path:
            sys.path.insert(0, cov)
        import surfaces as surfaces_mod

        crds = surfaces_mod.load_crds()
        if isinstance(crds, dict):
            crds = crds.values()
        _KIND_CACHE = {c["kind"].lower(): c["kind"] for c in crds}
    if kind in _KIND_CACHE:
        return _KIND_CACHE[kind]
    out = "".join(w.capitalize() for w in kind.split("-"))
    return {"A2apolicy": "A2APolicy"}.get(out, out)


def _model_path() -> str:
    from pathlib import Path

    return str(Path(__file__).resolve().parents[1] / "model")


def _dimensions_extract(obj: Dict[str, Any]) -> Dict[str, str]:
    """Dimension values of one accepted object (tests/system/model)."""
    import sys

    mp = _model_path()
    if mp not in sys.path:
        sys.path.insert(0, mp)
    import dimensions as _dimensions

    return _dimensions.extract(obj)


def _dimensions_merge_run(workload: Dict[str, Any], agent: Optional[Dict[str, Any]] = None,
                          project: Optional[Dict[str, Any]] = None) -> Dict[str, str]:
    """Merged dimension view of ONE run (workload + agent + project)."""
    import sys

    mp = _model_path()
    if mp not in sys.path:
        sys.path.insert(0, mp)
    import dimensions as _dimensions

    return _dimensions.merge_run(workload, agent, project)


def _dimensions_triples_of(dims: Dict[str, str]) -> list:
    """The core-setting triples the run carried (model dimensions)."""
    import sys

    mp = _model_path()
    if mp not in sys.path:
        sys.path.insert(0, mp)
    import dimensions as _dimensions

    return _dimensions.triples_of(dims)


def _transitions_module():
    import sys

    mp = _model_path()
    if mp not in sys.path:
        sys.path.insert(0, mp)
    import transitions as _transitions

    return _transitions


_TRANSITIONS_CACHE: Optional[frozenset] = None
_PAIRS_CACHE: Optional[frozenset] = None


def _model_transitions_cached() -> frozenset:
    import sys

    global _TRANSITIONS_CACHE
    if _TRANSITIONS_CACHE is None:
        mp = _model_path()
        if mp not in sys.path:
            sys.path.insert(0, mp)
        import transitions as _transitions

        _TRANSITIONS_CACHE = frozenset(_transitions.transitions())
    return _TRANSITIONS_CACHE


def _model_pairs_cached() -> frozenset:
    import sys

    global _PAIRS_CACHE
    if _PAIRS_CACHE is None:
        mp = _model_path()
        if mp not in sys.path:
            sys.path.insert(0, mp)
        import transitions as _transitions

        _PAIRS_CACHE = frozenset(_transitions.transition_pairs())
    return _PAIRS_CACHE


def empty_record() -> Dict[str, Any]:
    return {"mode": "", "case": "", "engine": "", "covered": {}, "applied": {}}


def merge(records) -> Dict[str, List[str]]:
    """Union of the 'covered' buckets of several records."""
    out: Dict[str, set] = {}
    for record in records:
        covered = (record or {}).get("covered") or {}
        for kind, items in covered.items():
            out.setdefault(kind, set()).update(items)
    return {k: sorted(v) for k, v in out.items()}
