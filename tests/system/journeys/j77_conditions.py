"""Journey J77: A2APolicy and Agent status conditions from real user specs.

Every case creates its own Project (and Team where needed), performs only
actions a real user can perform (zero hand-written status), polls with
lib.wait.poll_until (60s), and cleans up after itself.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until
from observe import prove_outcome

ENGINES = ["opencode"]
WAIT_TIMEOUT = 60.0


def _ns(ctx) -> str:
    return ctx.env.namespace


def _ensure_project(cluster, project: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": project, "namespace": ns},
        "spec": {"displayName": project},
    })


def _ensure_team(cluster, team: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": team},
    })


def _base_agent(name: str, ns: str, team: str, project: str, spec: dict = None) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": project}],
            "teamRef": {"name": team},
            **(spec or {}),
        },
    }


def _wait_cond(cluster, kind: str, name: str, ns: str, ctype: str,
               status: str, reason: str, timeout: float = WAIT_TIMEOUT) -> dict:
    last = [{}]

    def _check():
        obj = cluster.get(kind, name, ns) or {}
        last[0] = obj
        for c in ((obj.get("status") or {}).get("conditions") or []):
            if (c.get("type") == ctype and c.get("status") == status
                    and c.get("reason") == reason):
                return obj
        return None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# J77-01: A2APolicy Ready=False/InvalidRule and Ready=True/Ready
# (a2apolicy_controller.go:54-79, a2a/policy_validate.go:20-55)
# ---------------------------------------------------------------------------
def _case_a2a_policy_ready(ctx, engine):
    ns = _ns(ctx)
    bad_name = "j77-pol-bad-%s" % engine
    good_name = "j77-pol-good-%s" % engine
    cluster = ctx.env.cluster

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "A2APolicy",
        "metadata": {"name": bad_name, "namespace": ns},
        "spec": {
            "rules": [{
                "name": "bad-when",
                "effect": "Allow",
                "when": "((unbalanced",
                "actions": ["send"],
            }],
        },
    })
    bad_obj = _wait_cond(cluster, "a2apolicy", bad_name, ns, "Ready", "False", "InvalidRule")
    ctx.assert_in("j77.a2a_policy.invalid.error", "invalid when",
                  ((bad_obj.get("status") or {}).get("error") or ""))
    prove_outcome(
        ctx, "A2APolicy", bad_name,
        conditions=(("Ready", "False", "InvalidRule"),),
        label="j77.a2a_policy.invalid",
    )

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "A2APolicy",
        "metadata": {"name": good_name, "namespace": ns},
        "spec": {
            "rules": [{
                "name": "allow-send",
                "effect": "Allow",
                "actions": ["send"],
            }],
        },
    })
    good_obj = _wait_cond(cluster, "a2apolicy", good_name, ns, "Ready", "True", "Ready")
    # status.error has json:",omitempty" (api/v1alpha1/a2apolicy_types.go:139),
    # so the real API server omits it (None) when cleared.
    ctx.prove("crd", "A2APolicy.status.error",
              ((good_obj.get("status") or {}).get("error") or ""), "",
              "j77.a2a_policy.valid.error")
    prove_outcome(
        ctx, "A2APolicy", good_name,
        conditions=(("Ready", "True", "Ready"),),
        label="j77.a2a_policy.valid",
    )
    cluster.delete_kind("a2apolicy", bad_name, ns)
    cluster.delete_kind("a2apolicy", good_name, ns)


# ---------------------------------------------------------------------------
# J77-03: Agent CompactionPartlySupported=True/CompactionPartlySupported
# (agent_controller.go:1011-1017, worker_config.go:664-718)
# ---------------------------------------------------------------------------
def _case_compaction_partly_supported(ctx, engine):
    ns = _ns(ctx)
    proj = "j77-proj-cmp-%s" % engine
    team = "j77-team-cmp-%s" % engine
    name = "j77-cmp-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(name, ns, team, proj, spec={
        "engine": "opencode",
        "compaction": {"thresholdTokens": 80000},
    }))
    _wait_cond(cluster, "agent", name, ns, "CompactionPartlySupported",
               "True", "CompactionPartlySupported")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("CompactionPartlySupported", "True", "CompactionPartlySupported"),),
        label="j77.compaction_partly_supported",
    )
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J77-04: Agent DeprecatedOrchestrator=True/DeprecatedField
# (agent_controller.go:437-441)
# ---------------------------------------------------------------------------
def _case_deprecated_orchestrator(ctx, engine):
    ns = _ns(ctx)
    proj = "j77-proj-dep-%s" % engine
    team = "j77-team-dep-%s" % engine
    name = "j77-dep-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(name, ns, team, proj, spec={
        "orchestrator": {"supervisor": {}},
    }))
    _wait_cond(cluster, "agent", name, ns, "DeprecatedOrchestrator", "True", "DeprecatedField")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("DeprecatedOrchestrator", "True", "DeprecatedField"),),
        label="j77.deprecated_orchestrator",
    )
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J77-07: Agent MountsVisible=False/Invisible and True/Visible
# (worker_sync.go:701-728, mount_visibility.go:70-115,199-227)
# ---------------------------------------------------------------------------
def _case_mounts_visible(ctx, engine):
    ns = _ns(ctx)
    proj = "j77-proj-mnt-%s" % engine
    team = "j77-team-mnt-%s" % engine
    name = "j77-mnt-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(name, ns, team, proj, spec={
        "podSpec": {
            "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/hidden-cfg"}],
        },
    }))
    _wait_cond(cluster, "agent", name, ns, "MountsVisible", "False", "Invisible")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("MountsVisible", "False", "Invisible"),),
        label="j77.mounts_visible.invisible",
    )

    cluster.apply(_base_agent(name, ns, team, proj, spec={
        "podSpec": {
            "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/hidden-cfg"}],
            "extraEnv": [{"name": "KUBEADP_SANDBOX_RO_PATHS", "value": "/tmp/hidden-cfg"}],
        },
    }))
    _wait_cond(cluster, "agent", name, ns, "MountsVisible", "True", "Visible")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("MountsVisible", "True", "Visible"),),
        label="j77.mounts_visible.visible",
    )
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        case_id="J77-01",
        title="A2APolicy Ready reflects valid and invalid rules",
        journey="J77",
        description="Proves A2APolicy Ready=False/InvalidRule and Ready=True/Ready.",
        run=_case_a2a_policy_ready,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J77-03",
        title="Agent CompactionPartlySupported flags unsupported engine fields",
        journey="J77",
        description="Proves Agent CompactionPartlySupported=True/CompactionPartlySupported.",
        run=_case_compaction_partly_supported,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J77-04",
        title="Agent DeprecatedOrchestrator flags deprecated spec.orchestrator",
        journey="J77",
        description="Proves Agent DeprecatedOrchestrator=True/DeprecatedField.",
        run=_case_deprecated_orchestrator,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J77-07",
        title="Agent MountsVisible flags /tmp mounts without roPaths",
        journey="J77",
        description="Proves Agent MountsVisible=False/Invisible and True/Visible.",
        run=_case_mounts_visible,
        engines=ENGINES,
    ),
]
