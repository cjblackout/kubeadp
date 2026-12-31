"""Journey J275: the controller Deployment carries the controller.* values.

The chart renders the controller Deployment and the a2a-tokenrequest
ValidatingAdmissionPolicy from the ``controller.*`` values. This journey
renders the chart with distinctive values and proves each value by the
rendered object, never by reading values.yaml back: the resource
limits/requests, the pod-level securityContext (runAsNonRoot, seccompProfile)
and the container-level securityContext (allowPrivilegeEscalation,
capabilities, readOnlyRootFilesystem), and the ``controller.access.apiAudiences``
list, where each entry is OR'd into the tokenrequest ValidatingAdmissionPolicy's
allowed-audiences CEL. A second case proves ``controller.enabled`` by the
Deployment's presence (the default) and absence (disabled).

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
    ctx.assert_eq("j275.render", proc.returncode, 0)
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


def run_controller(ctx, engine) -> None:
    """The controller Deployment carries the controller.* resources, the
    pod- and container-level security contexts, and the a2a token audiences."""
    if ctx.env.mode == "stub":
        ctx.fail("j275.stub", "no helm chart in the self-proof stub")
        return
    rel, ns = "j275", "j275-ns"
    lcpu, lmem = "900m", "1Gi"
    rcpu, rmem = "111m", "222Mi"
    auds = ["j275-aud-1", "j275-aud-2"]
    psct = {"runAsNonRoot": False, "seccompProfile": {"type": "Localhost"}}
    csec = {"allowPrivilegeEscalation": True,
            "capabilities": {"drop": ["NET_ADMIN"]},
            "readOnlyRootFilesystem": False}
    docs = _docs(ctx, rel, ns, {
        "controller": {
            "resources": {"limits": {"cpu": lcpu, "memory": lmem},
                          "requests": {"cpu": rcpu, "memory": rmem}},
            "podSecurityContext": psct,
            "securityContext": csec,
            "access": {"apiAudiences": auds},
        },
    })
    dep = _idx(docs)[("Deployment", "%s-kubeadp-controller" % rel)]
    pod = dep["spec"]["template"]["spec"]["securityContext"]
    box = dep["spec"]["template"]["spec"]["containers"][0]
    limits, requests = box["resources"]["limits"], box["resources"]["requests"]
    csec_box = box["securityContext"]
    ctx.prove(P, "controller.resources.limits.cpu", limits["cpu"], lcpu)
    ctx.prove(P, "controller.resources.limits.memory", limits["memory"], lmem)
    ctx.prove(P, "controller.resources.requests.cpu", requests["cpu"], rcpu)
    ctx.prove(P, "controller.resources.requests.memory", requests["memory"], rmem)
    ctx.prove(P, "controller.podSecurityContext", pod, psct)
    ctx.prove(P, "controller.podSecurityContext.runAsNonRoot",
              pod["runAsNonRoot"], False)
    ctx.prove(P, "controller.podSecurityContext.seccompProfile",
              pod["seccompProfile"], {"type": "Localhost"})
    ctx.prove(P, "controller.podSecurityContext.seccompProfile.type",
              pod["seccompProfile"]["type"], "Localhost")
    ctx.prove(P, "controller.securityContext", csec_box, csec)
    ctx.prove(P, "controller.securityContext.allowPrivilegeEscalation",
              csec_box["allowPrivilegeEscalation"], True)
    ctx.prove(P, "controller.securityContext.capabilities",
              csec_box["capabilities"], {"drop": ["NET_ADMIN"]})
    ctx.prove(P, "controller.securityContext.capabilities.drop",
              csec_box["capabilities"]["drop"], ["NET_ADMIN"])
    ctx.prove(P, "controller.securityContext.readOnlyRootFilesystem",
              csec_box["readOnlyRootFilesystem"], False)
    vap = next((d for d in docs if d.get("kind") == "ValidatingAdmissionPolicy"
                and any("kubeadp-mesh" in (v.get("expression") or "")
                        for v in (d.get("spec", {}).get("validations") or []))),
               None)
    cel = " ".join(v.get("expression", "")
                   for v in (vap or {}).get("spec", {}).get("validations") or [])
    for a in auds:
        ctx.prove(P, "controller.access.apiAudiences",
                  'a == "%s"' % a in cel, True,
                  label="the %s audience is OR'd into the tokenrequest rule" % a)


def run_controller_enabled(ctx, engine) -> None:
    """controller.enabled renders the controller Deployment; disabled removes it."""
    if ctx.env.mode == "stub":
        ctx.fail("j275.stub", "no helm chart in the self-proof stub")
        return
    rel, ns = "j275e", "j275e-ns"
    key = ("Deployment", "%s-kubeadp-controller" % rel)
    idx = _idx(_docs(ctx, rel, ns))
    ctx.prove(P, "controller.enabled", key in idx, True,
              label="the default render carries the controller Deployment")
    off = _idx(_docs(ctx, rel, ns, {"controller": {"enabled": False}}))
    ctx.prove(P, "controller.enabled", key in off, False,
              label="controller.enabled=false removes the controller Deployment")


CASES = [
    CaseSpec(case_id="J275-01",
             title="the controller Deployment carries the controller.* values",
             journey="J275",
             description="the chart rendered with distinctive controller values "
                         "carries the resources (limits/requests cpu and memory), "
                         "the pod-level and container-level security contexts, and "
                         "the a2a tokenrequest audiences into the controller "
                         "Deployment and its ValidatingAdmissionPolicy",
             engines=("opencode",), capabilities=(), run=run_controller),
    CaseSpec(case_id="J275-02",
             title="controller.enabled toggles the controller Deployment",
             journey="J275",
             description="the default render carries the controller Deployment; "
                         "controller.enabled=false removes it",
             engines=("opencode",), capabilities=(), run=run_controller_enabled),
]
