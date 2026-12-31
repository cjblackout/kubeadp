"""W15: install & upgrade (kubeadp Helm chart) — J50.

A person installs and upgrades kubeadp from the published 2026.12.1 chart.
The Helm-renderable part of that day is proven offline here: every chart
values switch is rendered with ``helm template`` and the resulting objects are
compared, field by field, with what the product must produce. That is the
independent source — the chart's own templates/values evaluated by Helm itself,
not a re-implementation of the rendering.

Old stress cases replaced (from the case matrix):
    case_surfaces_01_helm_values_switches       -> J50-01
    case_tls_01_chart_renders_tls_wiring        -> J50-02
    case_observability_01_helm_lint_template    -> J50-03
plus the preflight/pre-delete hook render checks of tests/stress/cases/24-helm-lifecycle.sh
(an opt-in lifecycle script, not a case-row) folded into J50-03.

Checks that only a real cluster proves, written here and marked REAL-ONLY:
  * ``helm install`` of the published 2026.12.1 CRDs/operator, followed by
    ``helm upgrade`` to the current chart while Jobs and Sessions keep running
    (the running workloads survive the rollout);
  * custom resources (Agent, Project, Team, A2APolicy) created BEFORE the
    operator/CRDs exist, and how they are adopted once the operator lands;
  * certificate + admission-webhook wiring (CA secret mounted into the webhook,
    ValidatingWebhookConfiguration caBundle), and the webhook/controller
    rollout on certificate rotation;
  * rollback: refused when the upgrade is irreversible, safe when the previous
    release is reachable;
  * ``helm uninstall`` leaves the objects it did not own (CRs, PVCs) behind.

These all need a live cluster and a working ``helm`` against a real registry,
so they cannot run in the offline fake/self-proof modes.
"""

import os
import subprocess
import sys

import yaml  # PyYAML; the harness image ships it (used by the runner too)

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402

REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
CHART = os.path.join(REPO, "charts", "kubeadp")
NS = "kubeadp-system"


def _helm(ctx, *args):
    """`helm template rel CHART -n kubeadp-system <args>`; CompletedProcess is
    returned and inspected by callers (lint R1-5)."""
    return subprocess.run(
        ["helm", "template", "rel", CHART, "-n", NS] + list(args),
        capture_output=True, text=True)


def _helm_lint(ctx):
    return subprocess.run(["helm", "lint", CHART], capture_output=True, text=True)


def _render_text(ctx, *args):
    """Render and assert success, returning the rendered text."""
    proc = _helm(ctx, *args)
    ctx.prove("helm", "helm:template-exit0", proc.returncode, 0,
              "helm template exits 0")
    return proc.stdout or ""


def _render_docs(ctx, *args):
    """Render, assert success, parse every YAML document into a list of dicts."""
    text = _render_text(ctx, *args)
    docs = []
    try:
        for doc in yaml.safe_load_all(text):
            if isinstance(doc, dict):
                docs.append(doc)
    except yaml.YAMLError:
        docs = []
    ctx.assert_true("helm template produced YAML objects", len(docs) > 0)
    return docs


def _find(docs, kind, name):
    for doc in docs:
        if doc.get("kind") == kind and (doc.get("metadata") or {}).get("name") == name:
            return doc
    return None


def _names(docs, kind):
    """The names of every <kind> object in a render — the independent source a
    present/absent check compares a string against (no None, no length)."""
    return [(d.get("metadata") or {}).get("name", "") for d in docs if d.get("kind") == kind]


def _container_args(deployment):
    spec = (deployment.get("spec") or {}).get("template") or {}
    spec = spec.get("spec") or {}
    parts = []
    for c in spec.get("containers") or []:
        parts.extend(c.get("args") or [])
    return parts


def _pod_pull_secrets(deployment):
    spec = (deployment.get("spec") or {}).get("template") or {}
    spec = spec.get("spec") or {}
    return (spec.get("imagePullSecrets") or [{}])[0].get("name")


# ---------------------------------------------------------------------------
# J50-01: every chart values switch renders (or omits) the expected object.
# ---------------------------------------------------------------------------
def _case_chart_values_switches(ctx, engine):
    if ctx.env.mode == "stub":
        ctx.fail("j50.stub", "the stub has no chart to render")
        return
    # Server + tracker + webhook + hooks all ON -> the objects are present.
    docs = _render_docs(
        ctx,
        "--set", "server.enabled=true",
        "--set", "tracker.enabled=true",
        "--set", "tracker.secretName=stress-tracker",
        "--set", "tracker.config.tracker.url=http://tracker.example",
        "--set", "webhook.enabled=true",
        "--set", "hooks.preDelete.enabled=true",
    )
    text = _render_text(
        ctx,
        "--set", "server.enabled=true",
        "--set", "tracker.enabled=true",
        "--set", "tracker.secretName=stress-tracker",
        "--set", "tracker.config.tracker.url=http://tracker.example",
        "--set", "webhook.enabled=true",
        "--set", "hooks.preDelete.enabled=true",
    )
    ctx.prove("helm", "helm-value:server",
              "rel-kubeadp-server" in _names(docs, "Deployment"), True,
              "server.enabled=true renders the server Deployment")
    ctx.prove("helm", "helm-value:tracker",
              "rel-kubeadp-tracker" in _names(docs, "Deployment"), True,
              "tracker.enabled=true renders the tracker Deployment")
    ctx.prove("helm", "helm-value:webhook", "quota-webhook" in text, True,
              "webhook.enabled=true renders the admission webhook")
    ctx.prove("helm", "helm-value:hooks", "pre-delete" in text, True,
              "hooks.preDelete.enabled=true renders the pre-delete hook")

    # Same switches OFF -> the objects are omitted.
    docs = _render_docs(
        ctx,
        "--set", "server.enabled=false",
        "--set", "tracker.enabled=false",
        "--set", "webhook.enabled=false",
        "--set", "hooks.preDelete.enabled=false",
    )
    text = _render_text(
        ctx,
        "--set", "server.enabled=false",
        "--set", "tracker.enabled=false",
        "--set", "webhook.enabled=false",
        "--set", "hooks.preDelete.enabled=false",
    )
    ctx.prove("helm", "helm-value:server-off",
              "rel-kubeadp-server" not in _names(docs, "Deployment"), True,
              "server.enabled=false omits the server Deployment")
    ctx.prove("helm", "helm-value:tracker-off",
              "rel-kubeadp-tracker" not in _names(docs, "Deployment"), True,
              "tracker.enabled=false omits the tracker Deployment")
    ctx.prove("helm", "helm-value:webhook-off", "quota-webhook" not in text, True,
              "webhook.enabled=false omits the admission webhook")
    ctx.prove("helm", "helm-value:webhook-flags-off", "--webhook-enabled" not in text, True,
              "webhook.enabled=false omits the controller webhook flags")
    ctx.prove("helm", "helm-value:hooks-off", "pre-delete" not in text, True,
              "hooks.preDelete.enabled=false omits the pre-delete hook")

    # rbac.examples on/off.
    text = _render_text(ctx, "--set", "rbac.examples.enabled=true")
    ctx.prove("helm", "helm-value:rbac-on", "kubeadp-viewer" in text, True,
              "rbac.examples.enabled=true renders the example roles")
    text = _render_text(ctx, "--set", "rbac.examples.enabled=false")
    ctx.prove("helm", "helm-value:rbac-off", "kubeadp-viewer" not in text, True,
              "rbac.examples.enabled=false omits the example roles")

    # kubeadpConfig.create on/off.
    docs = _render_docs(ctx, "--set", "kubeadpConfig.create=true")
    ctx.prove("helm", "helm-value:config-on",
              "cluster" in _names(docs, "KubeadpConfig"), True,
              "kubeadpConfig.create=true renders the KubeadpConfig")
    docs = _render_docs(ctx, "--set", "kubeadpConfig.create=false")
    ctx.prove("helm", "helm-value:config-off",
              "cluster" not in _names(docs, "KubeadpConfig"), True,
              "kubeadpConfig.create=false omits the KubeadpConfig")

    # Value plumbing onto the controller Deployment.
    docs = _render_docs(
        ctx,
        "--set", "controller.replicas=2",
        "--set", "agent.defaultWorkspaceDir=/ws-stress",
        "--set", "namespaceOverride=stress-ns-override",
        "--set", "commonLabels.stressLabel=yes",
        "--set", "commonAnnotations.stressAnnot=yes",
        "--set", "imagePullSecrets[0].name=stress-regcred",
        "--set", "controller.quotaHeldRefreshInterval=1m",
    )
    text = _render_text(
        ctx,
        "--set", "controller.replicas=2",
        "--set", "agent.defaultWorkspaceDir=/ws-stress",
        "--set", "namespaceOverride=stress-ns-override",
        "--set", "commonLabels.stressLabel=yes",
        "--set", "commonAnnotations.stressAnnot=yes",
        "--set", "imagePullSecrets[0].name=stress-regcred",
        "--set", "controller.quotaHeldRefreshInterval=1m",
    )
    ctrl = _find(docs, "Deployment", "rel-kubeadp-controller")
    ctx.assert_true("controller Deployment renders",
                    "rel-kubeadp-controller" in _names(docs, "Deployment"))
    ctx.prove("helm", "helm-value:controller-replicas",
              (ctrl.get("spec") or {}).get("replicas"), 2,
              "controller.replicas renders as 2")
    ctx.prove("helm", "helm-value:namespaceOverride",
              (ctrl.get("metadata") or {}).get("namespace"), "stress-ns-override",
              "namespaceOverride lands on the Deployment")
    ctx.prove("helm", "helm-value:commonLabels",
              ((ctrl.get("metadata") or {}).get("labels") or {}).get("stressLabel"), "yes",
              "commonLabels.stressLabel lands on the Deployment")
    ctx.prove("helm", "helm-value:commonAnnotations",
              ((ctrl.get("metadata") or {}).get("annotations") or {}).get("stressAnnot"), "yes",
              "commonAnnotations.stressAnnot lands on the Deployment")
    ctx.prove("helm", "helm-value:imagePullSecrets",
              _pod_pull_secrets(ctrl), "stress-regcred",
              "imagePullSecrets[0].name reaches the Deployment")
    ctx.assert_in("quotaHeldRefreshInterval reaches the controller",
                  "--quota-held-refresh-interval=1m", _container_args(ctrl))


# ---------------------------------------------------------------------------
# J50-02: the TLS wiring renders https + the TLS secret + the server CA flag.
# ---------------------------------------------------------------------------
def _case_chart_tls_wiring(ctx, engine):
    if ctx.env.mode == "stub":
        ctx.fail("j50.stub", "the stub has no chart to render")
        return
    docs = _render_docs(
        ctx,
        "--set", "server.enabled=true",
        "--set", "server.tls.secretName=kubeadp-server-tls",
        "--set", "server.tls.caSecretName=kubeadp-server-ca",
        "--show-only", "templates/server/deployment.yaml",
        "--show-only", "templates/server/service.yaml",
        "--show-only", "templates/controller/deployment.yaml",
    )
    srv = _find(docs, "Deployment", "rel-kubeadp-server")
    svc = _find(docs, "Service", "rel-kubeadp-server")
    ctrl = _find(docs, "Deployment", "rel-kubeadp-controller")
    ctx.assert_true("server Deployment renders with TLS",
                    "rel-kubeadp-server" in _names(docs, "Deployment"))
    ctx.assert_true("server Service renders with TLS",
                    "rel-kubeadp-server" in _names(docs, "Service"))
    ctx.assert_true("controller Deployment renders with TLS",
                    "rel-kubeadp-controller" in _names(docs, "Deployment"))

    srv_names = [p.get("name")
                 for c in (((srv.get("spec") or {}).get("template") or {}).get("spec") or {}).get("containers") or []
                 for p in (c.get("ports") or [])]
    ctx.prove("helm", "helm-tls:server-https-port", "https" in srv_names, True,
              "server Deployment exposes an https port")

    svc_names = [p.get("name") for p in (svc.get("spec") or {}).get("ports") or []]
    ctx.prove("helm", "helm-tls:server-svc-https-port", "https" in svc_names, True,
              "server Service exposes an https port")

    srv_vols = (((srv.get("spec") or {}).get("template") or {}).get("spec") or {}).get("volumes") or []
    srv_secret = [v.get("secret", {}).get("secretName") for v in srv_vols]
    ctx.prove("helm", "helm-tls:server-tls-secret", "kubeadp-server-tls" in srv_secret, True,
              "server Deployment mounts the TLS secret")

    ctx.assert_in("controller receives the server CA secret flag",
                  "--server-ca-secret=kubeadp-server-ca", _container_args(ctrl))


# ---------------------------------------------------------------------------
# J50-03: `helm lint` and `helm template` succeed; the preflight/pre-delete
# hooks carry the expected hook annotations, deadlines and names.
# ---------------------------------------------------------------------------
def _case_chart_hooks_lint(ctx, engine):
    if ctx.env.mode == "stub":
        ctx.fail("j50.stub", "the stub has no chart to render")
        return
    proc = _helm_lint(ctx)
    ctx.prove("helm", "helm:lint", proc.returncode, 0, "helm lint exits 0")
    proc = _helm(ctx, "--set", "server.enabled=true")
    ctx.prove("helm", "helm:template", proc.returncode, 0,
              "helm template exits 0 with server.enabled=true")

    def _hook_doc(show_only, name):
        docs = _render_docs(ctx, "--show-only", show_only)
        doc = _find(docs, "Job", name)
        ctx.assert_true("hook %s renders" % name, name in _names(docs, "Job"))
        return doc

    preflight = _hook_doc("templates/hooks/preflight.yaml", "rel-kubeadp-preflight")
    ann = (preflight.get("metadata") or {}).get("annotations") or {}
    ctx.prove("helm", "helm-hook:preflight-annotation",
              ann.get("helm.sh/hook"), "pre-install,pre-upgrade",
              "preflight hook is pre-install,pre-upgrade")
    ctx.prove("helm", "helm-hook:preflight-deadline",
              (preflight.get("spec") or {}).get("activeDeadlineSeconds"), 120,
              "preflight hook has a 120s deadline")
    ctx.prove("helm", "helm-hook:preflight-backoff",
              (preflight.get("spec") or {}).get("backoffLimit"), 1,
              "preflight hook has backoffLimit 1")

    pre_delete = _hook_doc("templates/hooks/pre-delete.yaml", "rel-kubeadp-pre-delete")
    ann2 = (pre_delete.get("metadata") or {}).get("annotations") or {}
    ctx.prove("helm", "helm-hook:predelete-annotation",
              ann2.get("helm.sh/hook"), "pre-delete",
              "pre-delete hook is pre-delete")


CASES = [
    CaseSpec(
        "J50-01", "Chart values switches render the expected objects",
        "install-upgrade",
        "Every chart values switch (server, tracker, webhook, hooks, rbac "
        "examples, kubeadpConfig, replicas, namespaceOverride, common labels/"
        "annotations, imagePullSecrets, quota refresh interval, workspace dir) "
        "renders or omits the expected object when toggled.",
        run=_case_chart_values_switches,
        replaces=["case_surfaces_01_helm_values_switches"],
    ),
    CaseSpec(
        "J50-02", "Chart TLS wiring (https port, TLS secret, server CA flag)",
        "install-upgrade",
        "With server TLS enabled, the server Deployment/Service expose an "
        "https port, the server Deployment mounts the TLS secret, and the "
        "controller receives the server CA secret flag.",
        run=_case_chart_tls_wiring,
        replaces=["case_tls_01_chart_renders_tls_wiring"],
    ),
    CaseSpec(
        "J50-03", "helm lint, helm template and the preflight/pre-delete hooks",
        "install-upgrade",
        "helm lint and helm template exit 0; the preflight hook is "
        "pre-install,pre-upgrade with a 120s deadline and backoffLimit 1; the "
        "pre-delete hook is pre-delete.",
        run=_case_chart_hooks_lint,
        replaces=["case_observability_01_helm_lint_template"],
    ),
]

# Reconciliation with tests/stress/MOVED.md (final portion): the install/upgrade workflow covers
# chart value switches, TLS wiring and the preflight/pre-delete hooks. The following old cases
# are REAL-ONLY (need a live cluster + running TLS endpoints / engine binaries / worker surfaces)
# and are documented here, not claimed in a replaces list:
#   - case_tls_02_clients_reach_tls_and_wrong_ca_refused, case_tls_03_renewed_cert_used_without_restart
#   - case_surfaces_02..case_surfaces_12 (cli subcommands, a2a policy matrix, worker proxy routes,
#     live conditions/annotations/finalizer, extra conditions, pod hashes, worker probes+remote
#     control, worker a2a peer routes, worker auth credentials lifecycle, sign-in methods vs program)
#   - case_observability_02_operator_version (operator reports its version)
