"""Journey J276: the server Deployment carries the server.* values.

The chart renders the server Deployment from the ``server.*`` values. This
journey renders the chart with distinctive values and proves each value by the
rendered object, never by reading values.yaml back: the container's image
pullPolicy and the pod-level securityContext (runAsNonRoot, seccompProfile). A
second case proves ``server.enabled`` by the Deployment's presence (the
default) and absence (disabled).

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
    ctx.assert_eq("j276.render", proc.returncode, 0)
    if vpath:
        pathlib.Path(vpath).unlink(missing_ok=True)
    return [d for d in yaml.safe_load_all(proc.stdout.decode()) if d]


def _idx(docs):
    return {(d.get("kind"), d["metadata"]["name"]): d for d in docs}


def run_server(ctx, engine) -> None:
    """The server Deployment carries the server.* image and security values."""
    if ctx.env.mode == "stub":
        ctx.fail("j276.stub", "no helm chart in the self-proof stub")
        return
    rel, ns = "j276", "j276-ns"
    pull = "Never"
    psct = {"runAsNonRoot": False, "seccompProfile": {"type": "Localhost"}}
    dep = _idx(_docs(ctx, rel, ns, {
        "server": {
            "image": {"pullPolicy": pull},
            "podSecurityContext": psct,
        },
    }))[("Deployment", "%s-kubeadp-server" % rel)]
    box = dep["spec"]["template"]["spec"]["containers"][0]
    pod = dep["spec"]["template"]["spec"]["securityContext"]
    ctx.prove(P, "server.image.pullPolicy", box["imagePullPolicy"], pull)
    ctx.prove(P, "server.podSecurityContext", pod, psct)
    ctx.prove(P, "server.podSecurityContext.runAsNonRoot",
              pod["runAsNonRoot"], False)
    ctx.prove(P, "server.podSecurityContext.seccompProfile",
              pod["seccompProfile"], {"type": "Localhost"})


def run_server_enabled(ctx, engine) -> None:
    """server.enabled renders the server Deployment; disabled removes it."""
    if ctx.env.mode == "stub":
        ctx.fail("j276.stub", "no helm chart in the self-proof stub")
        return
    rel, ns = "j276e", "j276e-ns"
    key = ("Deployment", "%s-kubeadp-server" % rel)
    idx = _idx(_docs(ctx, rel, ns))
    ctx.prove(P, "server.enabled", key in idx, True,
              label="the default render carries the server Deployment")
    off = _idx(_docs(ctx, rel, ns, {"server": {"enabled": False}}))
    ctx.prove(P, "server.enabled", key in off, False,
              label="server.enabled=false removes the server Deployment")


CASES = [
    CaseSpec(case_id="J276-01",
             title="the server Deployment carries the server.* values",
             journey="J276",
             description="the chart rendered with distinctive server values "
                         "carries the container image pullPolicy and the "
                         "pod-level security context (runAsNonRoot, "
                         "seccompProfile) into the server Deployment",
             engines=("opencode",), capabilities=(), run=run_server),
    CaseSpec(case_id="J276-02",
             title="server.enabled toggles the server Deployment",
             journey="J276",
             description="the default render carries the server Deployment; "
                         "server.enabled=false removes it",
             engines=("opencode",), capabilities=(), run=run_server_enabled),
]
