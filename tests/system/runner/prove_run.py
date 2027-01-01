"""prove_run: assert a run's settings and mark its pairs covered.

A case calls ctx.prove_run(workload, effects) with the run it just
exercised and the values it read back from the product (the engine the
run answered with, the model, the sandbox state, the memory, the quota
state, the caller the answer names, ...). The helper rebuilds the run's
dimension view the same way the recorder does (the run object plus its
Agent and the Agent's Project, model merge_run), asserts every effect
against that view with the case's own assertions (a proof can fail),
and only then marks the pairs - and the triples of core settings - of
these dimensions as covered.

This file exists so framework.py stays untouched: the hook is

    from prove_run import prove_run as _prove_run_method
    Context.prove_run = _prove_run_method
"""
from __future__ import annotations

import json
import sys
from pathlib import Path
from typing import Any, Dict, Optional

_MODEL_DIR = Path(__file__).resolve().parents[1] / "model"
if str(_MODEL_DIR) not in sys.path:
    # Append, never insert at 0: the journeys import the mock scenario
    # catalog as plain `scenarios`, and tests/system/mocks/scenarios.py must
    # keep winning over tests/system/model/scenario_lines.py (different module,
    # same name).
    sys.path.append(str(_MODEL_DIR))

import dimensions as _dims  # noqa: E402  (tests/system/model)


def _run_view(ctx, kind: str, name: str) -> Dict[str, Any]:
    """The dimension view of one run: the run object plus its Agent and
    the Agent's Project (record.py _record_pairs builds the same view
    when it records the manifest)."""
    env = ctx.env
    ns = env.namespace
    obj = env.cluster.get(kind.lower(), name, ns)
    if not obj:
        ctx.fail("run.%s.found" % name, "no %s %s in %s" % (kind, name, ns))
        return {}
    spec = obj.get("spec") or {}
    ref = (spec.get("agentRef") or {}).get("name")
    if not ref and kind == "CronJob":
        ref = (((spec.get("jobTemplate") or {}).get("spec") or {})
               .get("agentRef") or {}).get("name")
    agent_obj = env.cluster.get("agent", ref, ns) if ref else None
    proj_name = None
    if agent_obj:
        projects = (agent_obj.get("spec") or {}).get("projects") or []
        proj_name = projects[0].get("name") if projects else None
    if not proj_name and isinstance(spec.get("project"), str):
        proj_name = spec.get("project")
    project_obj = env.cluster.get("project", proj_name, ns) if proj_name else None
    dims = _dims.merge_run(obj, agent_obj, project_obj)
    if kind == "CronJob":
        # The template's values are the child runs' effective settings
        # and outrank the run-level defaults (cronjob_controller.go
        # buildJobFromTemplate).
        jt = ((spec.get("jobTemplate") or {}).get("spec")) or {}
        if jt:
            for k, v in _dims.extract({"kind": "Job", "spec": jt}).items():
                dims[k] = v
    # The caller plane of the case (the recorder merges the same
    # context into every run of this case; the role is read at the
    # moment of the proof, the way the recorder reads it at manifest
    # time).
    for k, v in (getattr(ctx.surfaces, "_run_context", None) or {}).items():
        dims.setdefault(k, v)
    provider = getattr(ctx.surfaces, "_role_provider", None)
    if provider is not None:
        try:
            role = provider() or "admin"
            uni = getattr(ctx.surfaces, "_universe_role", None)
            if uni is not None:
                role = uni(role)
            dims.setdefault("caller-role", role)
        except Exception:
            pass
    return {k: v for k, v in dims.items() if v}


def run_view(ctx, kind: str, name: str) -> Dict[str, Any]:
    """The dimension view of one stored run object: what the run carried
    (settings + caller plane), the way the recorder computes it. A case
    reads this back after a terminal run and proves it with prove_run."""
    return _run_view(ctx, kind, name)


def prove_run(ctx, workload: Dict[str, str],
              effects: Optional[Dict[str, Any]] = None) -> None:
    """Assert the run's settings against the values the case read back
    from the product, then mark the pairs of these dimensions covered.

    workload: {"kind": "Job" | "AgentSession" | "CronJob", "name": ...}
    effects:  {dimension: value} read back from the product (an answer
              body, the worker info, the stored condition); every entry
              is asserted against the run's settings.
    """
    kind = workload.get("kind", "")
    name = workload.get("name", "")
    dims = _run_view(ctx, kind, name)
    if not dims:
        return
    for dim in sorted(effects or {}):
        expected = effects[dim]
        observed = dims.get(dim)
        ctx.assert_eq("run.%s.%s" % (name, dim), observed, expected,
                      detail="the product reports %r for %s, the run "
                             "carries %r" % (expected, dim, observed))
    # Only settings the case read back count; the others were merely set.
    named = {k: v for k, v in dims.items() if k in (effects or {})}
    if len(named) < 2:
        ctx.fail("run.%s.effects" % name, "names %d settings, a pair needs two" % len(named))
        return
    vals = sorted(named.items())
    for i, (da, va) in enumerate(vals):
        for db, vb in vals[i + 1:]:
            if da == db:
                continue
            a, b = sorted(("%s=%s" % (da, va), "%s=%s" % (db, vb)))
            ctx.surfaces.prove("pair", "%s+%s" % (a, b))
    # The triples of core settings the case read back are shown by the same
    # run (triples_of keeps the core dimensions only).
    for t in _dims.triples_of(named):
        ctx.surfaces.prove("triple", t)
