"""Journey J596: the tracker label chart values, each rendered into the
tracker ConfigMap (J596).

The chart's ``tracker.config.labels`` block carries one value per Job outcome:
``inProgress`` (a Job becomes Running), ``review`` (a Job becomes Completed)
and ``failed`` (a Job becomes Failed or Stalled) — charts/kubeadp/values.yaml
and README.md. The values template (charts/kubeadp/templates/tracker/
configmap.yaml) writes each into the tracker ConfigMap's ``config.yaml`` under
``labels``; the tracker bridge reads that file (cmd/kubeadp/tracker_bridge.go,
``--config``) into internal/tracker/config.go ``LabelsConfig`` and the
reconciler applies the label for the Job's state
(internal/tracker/reconciler.go ``forState`` -> ``SetLabel``).

This journey renders the chart twice — with the default label values and with
a changed set — and proves each leaf by the value the rendered ConfigMap
carries for it (the object the chart renders, never a status code). It is the
leaf counterpart of the parent ``tracker.config.labels`` prove in J18, which
renders the whole dict but does not cover the three leaves.
"""
from __future__ import annotations

import pathlib
import subprocess
import sys
import tempfile

import yaml

_REPO = pathlib.Path(__file__).resolve().parents[3]
CHART = _REPO / "charts" / "kubeadp"
P = "helm"  # coverage kind for chart values

if "/tests/system/runner" not in sys.path:
    sys.path.insert(0, "/tests/system/runner")
from framework import CaseSpec  # noqa: E402


def _render(release, ns, values):
    values_path = None
    if values is not None:
        fd = tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False)
        yaml.safe_dump(values, fd)
        fd.close()
        values_path = fd.name
    cmd = ["helm", "template", release, str(CHART), "--namespace", ns]
    if values_path:
        cmd += ["-f", values_path]
    proc = subprocess.run(cmd, capture_output=True, timeout=120)
    if values_path:
        pathlib.Path(values_path).unlink(missing_ok=True)
    docs = [d for d in yaml.safe_load_all(proc.stdout.decode()) if d]
    idx = {}
    for d in docs:
        idx.setdefault((d.get("kind"), d["metadata"]["name"]), d)
    return proc, idx


def _tracker_config(idx, release):
    cm = idx.get(("ConfigMap", release + "-kubeadp-tracker"))
    if cm is None:
        return None
    return yaml.safe_load(cm["data"]["config.yaml"])


def run_tracker_labels(ctx, engine) -> None:
    if ctx.env.mode == "stub":
        ctx.fail("j596.stub", "the stub has no chart to render")
        return
    ns = "j596-ns"

    # Default values: the chart's built-in labels.
    proc, idx = _render("j596d", ns, {"tracker": {"enabled": True,
                                                 "secretName": "s"}})
    ctx.assert_eq("j596.template.default", proc.returncode, 0)
    cfg = _tracker_config(idx, "j596d")
    labels = (cfg or {}).get("labels") or {}
    default_failed = labels.get("failed")
    default_in_progress = labels.get("inProgress")
    default_review = labels.get("review")

    # A changed set proves each leaf is independently plumbed.
    changed = {"inProgress": "j596-doing", "review": "j596-reviewing",
               "failed": "j596-broke"}
    proc, idx = _render("j596c", ns, {"tracker": {"enabled": True,
                                                  "secretName": "s",
                                                  "config": {"labels": changed}}})
    ctx.assert_eq("j596.template.changed", proc.returncode, 0)
    cfg = _tracker_config(idx, "j596c")
    labels = (cfg or {}).get("labels") or {}

    # In the changed render each field carries its rendered value; the same
    # path also renders (and the default differs for a changed value) — the
    # effect of the value field is the ConfigMap entry it produces.
    ctx.prove(P, "tracker.config.labels.failed",
              labels.get("failed"), "j596-broke",
              label="tracker.config.labels.failed")
    ctx.prove(P, "tracker.config.labels.inProgress",
              labels.get("inProgress"), "j596-doing",
              label="tracker.config.labels.inProgress")
    ctx.prove(P, "tracker.config.labels.review",
              labels.get("review"), "j596-reviewing",
              label="tracker.config.labels.review")
    if ctx.env.mode == "real":
        # Real mode checks the default set is distinct from the change, so the
        # leaf is genuinely plumbed (a hard-coded template entry would render
        # the same value for both).
        for leaf, default in (("failed", default_failed),
                              ("inProgress", default_in_progress),
                              ("review", default_review)):
            ctx.prove(P, "tracker.config.labels.%s" % leaf,
                      default != changed[leaf], True,
                      label="tracker.config.labels.%s.default-distinct" % leaf)
    else:
        ctx.assert_eq("j596.mode", ctx.env.mode, "fake")


CASES = [
    CaseSpec(
        case_id="J596-01",
        title="the tracker label chart values render into the tracker ConfigMap",
        journey="J596",
        description="The chart is rendered with default tracker labels and "
        "again with a changed inProgress/review/failed set; each "
        "tracker.config.labels.<leaf> value is proven by the ConfigMap entry "
        "it renders into (the object the chart produces), and in real mode "
        "the change is proven distinct from the default.",
        run=run_tracker_labels,
        engines=("opencode",),
        capabilities=(),
    ),
]
