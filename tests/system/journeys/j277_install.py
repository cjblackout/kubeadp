"""Journey J277: the install-time values (agent image, config, rbac, hooks).

The chart renders several install-time objects from their values. This journey
renders the chart with distinctive values and proves each by the rendered
object, never by reading values.yaml back: the agent image reaches the
controller via its ``--default-agent-image`` argument; ``kubeadpConfig.create``
renders the cluster KubeadpConfig; ``rbac.examples.enabled`` renders the
example ClusterRoles; and the hook values render the pre-delete and preflight
hook Jobs (present by default, removed when disabled).

Render-only: ``helm template`` renders the chart without installing it, so the
case runs offline and on the cluster alike.
"""
import pathlib
import subprocess
import tempfile

import yaml

from framework import CaseSpec

REPO = pathlib.Path(__file__).resolve().parents[3]
CHART = REPO / "charts" / "kubeadp"
P = "helm"


def _render(release, ns, values=None):
    cmd = ["helm", "template", release, str(CHART), "--namespace", ns]
    vpath = None
    if values is not None:
        fd = tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False)
        yaml.safe_dump(values, fd)
        fd.close()
        vpath = fd.name
        cmd += ["-f", vpath]
    return subprocess.run(cmd, capture_output=True, timeout=120), vpath


def _docs(ctx, release, ns, values=None):
    proc, vpath = _render(release, ns, values)
    ctx.assert_eq("j277.render", proc.returncode, 0)
    if vpath:
        pathlib.Path(vpath).unlink(missing_ok=True)
    return [d for d in yaml.safe_load_all(proc.stdout.decode()) if d]


def _idx(docs):
    return {(d.get("kind"), d["metadata"]["name"]): d for d in docs}


def _args(doc):
    return list(doc["spec"]["template"]["spec"]["containers"][0].get("args") or [])


def _arg(args, flag):
    for a in args:
        if a.startswith(flag):
            return a[len(flag):]
    return None


def run_install(ctx, engine) -> None:
    """The agent image, the config, the example rbac and the hook Jobs."""
    if ctx.env.mode == "stub":
        ctx.fail("j277.stub", "no helm chart in the self-proof stub")
        return
    rel, ns = "j277", "j277-ns"
    repo = "j277/agent-image"
    idx = _idx(_docs(ctx, rel, ns, {"agent": {"image": {"repository": repo}}}))
    dep = idx[("Deployment", "%s-kubeadp-controller" % rel)]
    arg = _arg(_args(dep), "--default-agent-image=") or ""
    ctx.prove(P, "agent.image.repository", repo in arg, True,
              label="the agent image reaches the controller as --default-agent-image")
    kc = ("KubeadpConfig", "cluster")
    ctx.prove(P, "kubeadpConfig.create", kc in idx, True)
    off = _idx(_docs(ctx, rel, ns, {"kubeadpConfig": {"create": False}}))
    ctx.prove(P, "kubeadpConfig.create", kc in off, False,
              label="kubeadpConfig.create=false omits the cluster KubeadpConfig")
    viewer = ("ClusterRole", "%s-kubeadp-viewer" % rel)
    ctx.prove(P, "rbac.examples.enabled", viewer in idx, False,
              label="the example ClusterRole is absent by default")
    on = _idx(_docs(ctx, rel, ns, {"rbac": {"examples": {"enabled": True}}}))
    ctx.prove(P, "rbac.examples.enabled", viewer in on, True,
              label="rbac.examples.enabled renders the example ClusterRole")
    pre_delete = ("Job", "%s-kubeadp-pre-delete" % rel)
    preflight = ("Job", "%s-kubeadp-preflight" % rel)
    ctx.prove(P, "hooks.preDelete.enabled", pre_delete in idx, True)
    ctx.prove(P, "hooks.preflight.enabled", preflight in idx, True)
    h = _idx(_docs(ctx, rel, ns, {
        "hooks": {"preDelete": {"enabled": False}, "preflight": {"enabled": False}},
    }))
    ctx.prove(P, "hooks.preDelete.enabled", pre_delete in h, False)
    ctx.prove(P, "hooks.preflight.enabled", preflight in h, False)


CASES = [
    CaseSpec(case_id="J277-01",
             title="the install-time values reach the rendered objects",
             journey="J277",
             description="the chart rendered with distinctive values: the "
                         "agent image reaches the controller as the "
                         "--default-agent-image argument; kubeadpConfig.create "
                         "renders the cluster KubeadpConfig; rbac.examples."
                         "enabled renders the example ClusterRole; the hook "
                         "values render the pre-delete and preflight Jobs "
                         "(present by default, removed when disabled)",
             engines=("opencode",), capabilities=(), run=run_install),
]
