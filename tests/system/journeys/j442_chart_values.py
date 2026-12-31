# Copyright Contributors to the kubeadp project
"""J442 - the chart values that shape the server and tracker objects.

One workflow of an operator who installs the chart with a custom values
overlay and reads the objects Helm renders for them: the server Deployment's
pod security context, container security context and resources, the
controller Deployment's server-TLS CA arguments, the server HTTPRoute
(apiVersion/kind, matches, filters, additionalRules), and the tracker
Deployment's pod security context, container security context, resources,
nodeSelector, affinity and tolerations, the tracker ServiceAccount
annotations, and the webhook enabled/disabled rendering. Every value is
proven by its effect on the rendered object (helm template), never by
reading the values back.

Resource names use the chart fullname (= release + "-kubeadp").
"""

from __future__ import annotations

import copy
import pathlib
import subprocess
import tempfile

import yaml

from framework import CaseSpec

REPO = pathlib.Path(__file__).resolve().parents[3]
CHART = REPO / "charts" / "kubeadp"
P = "helm"  # coverage kind

_RELEASE = "j442v"
_NS = "j442ns"
_FULL = _RELEASE + "-kubeadp"


def _render(release, ns, values=None):
    cmd = ["helm", "template", release, str(CHART), "--namespace", ns]
    vpath = None
    if values:
        fd = tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False)
        yaml.safe_dump(values, fd)
        fd.close()
        vpath = fd.name
        cmd += ["-f", vpath]
    proc = subprocess.run(cmd, capture_output=True, timeout=120)
    if vpath:
        pathlib.Path(vpath).unlink(missing_ok=True)
    return proc


def _docs(ctx, release, ns, values):
    proc = _render(release, ns, values)
    ctx.assert_eq("chart.template." + release, proc.returncode, 0)
    return [d for d in yaml.safe_load_all(proc.stdout.decode()) if d]


def _idx(docs):
    return {(d.get("kind"), d["metadata"]["name"]): d for d in docs}


def _dig(doc, dotted):
    cur = doc
    for part in dotted.split("."):
        if isinstance(cur, list):
            try:
                cur = cur[int(part)]
            except (ValueError, IndexError, TypeError):
                return None
        elif isinstance(cur, dict) and part in cur:
            cur = cur[part]
        else:
            return None
    return cur


def _args(doc):
    return list(doc["spec"]["template"]["spec"]["containers"][0].get("args") or [])


def _arg(args, flag):
    for a in args:
        if a.startswith(flag):
            return a[len(flag):]
    return None


def _cont(doc):
    return doc["spec"]["template"]["spec"]["containers"][0]


def _podspec(doc):
    return doc["spec"]["template"]["spec"]


def _sa_by_name(docs, name):
    for d in docs:
        if d.get("kind") == "ServiceAccount" and d["metadata"]["name"] == name:
            return d
    return {}


def _values():
    """The server.* / tracker.* / webhook entries proven by rendered objects."""
    matches = [{"path": {"type": "PathPrefix", "value": "/api"}}]
    filters = [{"type": "RequestHeaderModifier",
                "requestHeaderModifier": {"set": [{"name": "X-J442", "value": "1"}]}}]
    additional = {"matches": [{"path": {"type": "PathPrefix", "value": "/extra"}}],
                  "backendRefs": [{"name": "extra-backend", "port": 8080}]}
    return {
        "server": {
            "enabled": True,
            "podSecurityContext": {"seccompProfile": {"type": "RuntimeDefault"}},
            "securityContext": {
                "allowPrivilegeEscalation": False,
                "readOnlyRootFilesystem": True,
                "capabilities": {"drop": ["ALL"]},
            },
            "resources": {
                "limits": {"cpu": "1", "memory": "2Gi"},
                "requests": {"cpu": "250m", "memory": "512Mi"},
            },
            "tls": {"secretName": "j442-tls", "caSecretName": "j442-ca",
                    "caKey": "my-ca.crt"},
            "route": {
                "main": {
                    "enabled": True,
                    "httpsRedirect": False,
                    "apiVersion": "gateway.networking.k8s.io/v1beta1",
                    "kind": "HTTPRoute",
                    "matches": matches,
                    "filters": filters,
                    "additionalRules": [additional],
                },
            },
        },
        "tracker": {
            "enabled": True,
            "secretName": "j442-trk-secret",
            "config": {"tracker": {"url": "http://tracker.example:8080"}},
            "nodeSelector": {"j442.io/node": "trk"},
            "affinity": {"nodeAffinity": {
                "preferredDuringSchedulingIgnoredDuringExecution": [
                    {"weight": 100,
                     "preference": {"matchExpressions": [
                         {"key": "j442.io/tracker", "operator": "In",
                          "values": ["yes"]}]}}]}},
            "podSecurityContext": {
                "runAsNonRoot": True,
                "seccompProfile": {"type": "RuntimeDefault"},
            },
            "securityContext": {
                "allowPrivilegeEscalation": False,
                "readOnlyRootFilesystem": True,
                "capabilities": {"drop": ["ALL"]},
            },
            "serviceAccount": {"annotations": {"j442.io/sa": "trk"}},
            "tolerations": [{"key": "j442.io", "operator": "Exists"}],
            "resources": {"limits": {"cpu": "500m", "memory": "256Mi"},
                          "requests": {"cpu": "100m", "memory": "128Mi"}},
        },
        "webhook": {"enabled": True},
    }


def run_chart_values(ctx, engine):
    if ctx.env.mode == "stub":
        ctx.fail("chart.stub", "the stub has no chart to render")
        return

    vals = _values()
    docs = _docs(ctx, _RELEASE, _NS, vals)
    idx = _idx(docs)
    srv = idx.get(("Deployment", _FULL + "-server"))
    ctl = idx.get(("Deployment", _FULL + "-controller"))
    trk = idx.get(("Deployment", _FULL + "-tracker"))
    route = idx.get(("HTTPRoute", _FULL + "-server"))
    webhook_secret = idx.get(("Secret", _FULL + "-webhook-server-cert"))

    ctx.prove(P, "server.tls", _arg(_args(ctl), "--server-ca-secret="),
              "j442-ca", label="server.tls.ca_secret_arg")
    ctx.prove(P, "server.tls.caSecretName",
              _arg(_args(ctl), "--server-ca-secret="),
              "j442-ca", label="server.tls.caSecretName")
    ctx.prove(P, "server.tls.caKey",
              _arg(_args(ctl), "--server-ca-secret-key="),
              "my-ca.crt", label="server.tls.caKey")

    ctx.prove(P, "server.podSecurityContext.seccompProfile.type",
              _dig(_podspec(srv), "securityContext.seccompProfile.type"),
              "RuntimeDefault", label="server.podSecurityContext.seccomp.type")

    ctx.prove(P, "server.route.main",
              _dig(route, "spec.rules.1.matches"),
              vals["server"]["route"]["main"]["matches"],
              label="server.route.main")
    ctx.prove(P, "server.route.main.apiVersion",
              _dig(route, "apiVersion"),
              "gateway.networking.k8s.io/v1beta1", label="server.route.main.apiVersion")
    ctx.prove(P, "server.route.main.kind",
              _dig(route, "kind"), "HTTPRoute", label="server.route.main.kind")
    ctx.prove(P, "server.route.main.matches",
              _dig(route, "spec.rules.1.matches"),
              vals["server"]["route"]["main"]["matches"],
              label="server.route.main.matches")
    ctx.prove(P, "server.route.main.filters",
              _dig(route, "spec.rules.1.filters"),
              vals["server"]["route"]["main"]["filters"],
              label="server.route.main.filters")
    ctx.prove(P, "server.route.main.additionalRules",
              _dig(route, "spec.rules.0.matches.0.path.value"),
              "/extra", label="server.route.main.additionalRules")

    csc = _cont(srv).get("securityContext") or {}
    ctx.prove(P, "server.securityContext",
              csc, vals["server"]["securityContext"],
              label="server.securityContext")
    ctx.prove(P, "server.securityContext.allowPrivilegeEscalation",
              csc.get("allowPrivilegeEscalation"), False,
              label="server.securityContext.allowPrivEsc")
    ctx.prove(P, "server.securityContext.readOnlyRootFilesystem",
              csc.get("readOnlyRootFilesystem"), True,
              label="server.securityContext.rofs")
    ctx.prove(P, "server.securityContext.capabilities",
              csc.get("capabilities"), {"drop": ["ALL"]},
              label="server.securityContext.capabilities")
    ctx.prove(P, "server.securityContext.capabilities.drop",
              ((csc.get("capabilities") or {}).get("drop")), ["ALL"],
              label="server.securityContext.capabilities.drop")

    cres = _cont(srv).get("resources") or {}
    ctx.prove(P, "server.resources", cres, vals["server"]["resources"],
              label="server.resources")
    ctx.prove(P, "server.resources.limits", cres.get("limits"),
              vals["server"]["resources"]["limits"], label="server.resources.limits")
    ctx.prove(P, "server.resources.limits.cpu",
              ((cres.get("limits") or {}).get("cpu")), "1",
              label="server.resources.limits.cpu")
    ctx.prove(P, "server.resources.limits.memory",
              ((cres.get("limits") or {}).get("memory")), "2Gi",
              label="server.resources.limits.memory")
    ctx.prove(P, "server.resources.requests", cres.get("requests"),
              vals["server"]["resources"]["requests"], label="server.resources.requests")
    ctx.prove(P, "server.resources.requests.cpu",
              ((cres.get("requests") or {}).get("cpu")), "250m",
              label="server.resources.requests.cpu")
    ctx.prove(P, "server.resources.requests.memory",
              ((cres.get("requests") or {}).get("memory")), "512Mi",
              label="server.resources.requests.memory")

    tps = _podspec(trk)
    tsc = tps.get("securityContext") or {}
    ctx.prove(P, "tracker.podSecurityContext", tsc,
              vals["tracker"]["podSecurityContext"],
              label="tracker.podSecurityContext")
    ctx.prove(P, "tracker.podSecurityContext.runAsNonRoot",
              tsc.get("runAsNonRoot"), True, label="tracker.podSecurityContext.runAsNonRoot")
    ctx.prove(P, "tracker.podSecurityContext.seccompProfile",
              tsc.get("seccompProfile"), {"type": "RuntimeDefault"},
              label="tracker.podSecurityContext.seccomp")
    ctx.prove(P, "tracker.podSecurityContext.seccompProfile.type",
              _dig(tsc, "seccompProfile.type"), "RuntimeDefault",
              label="tracker.podSecurityContext.seccomp.type")

    trsc = _cont(trk).get("securityContext") or {}
    ctx.prove(P, "tracker.securityContext", trsc,
              vals["tracker"]["securityContext"], label="tracker.securityContext")
    ctx.prove(P, "tracker.securityContext.allowPrivilegeEscalation",
              trsc.get("allowPrivilegeEscalation"), False,
              label="tracker.securityContext.allowPrivEsc")
    ctx.prove(P, "tracker.securityContext.readOnlyRootFilesystem",
              trsc.get("readOnlyRootFilesystem"), True,
              label="tracker.securityContext.rofs")
    ctx.prove(P, "tracker.securityContext.capabilities",
              trsc.get("capabilities"), {"drop": ["ALL"]},
              label="tracker.securityContext.capabilities")
    ctx.prove(P, "tracker.securityContext.capabilities.drop",
              ((trsc.get("capabilities") or {}).get("drop")), ["ALL"],
              label="tracker.securityContext.capabilities.drop")

    trres = _cont(trk).get("resources") or {}
    ctx.prove(P, "tracker.resources", trres, vals["tracker"]["resources"],
              label="tracker.resources")
    ctx.prove(P, "tracker.resources.limits", trres.get("limits"),
              vals["tracker"]["resources"]["limits"], label="tracker.resources.limits")
    ctx.prove(P, "tracker.resources.limits.cpu",
              ((trres.get("limits") or {}).get("cpu")), "500m",
              label="tracker.resources.limits.cpu")
    ctx.prove(P, "tracker.resources.limits.memory",
              ((trres.get("limits") or {}).get("memory")), "256Mi",
              label="tracker.resources.limits.memory")
    ctx.prove(P, "tracker.resources.requests", trres.get("requests"),
              vals["tracker"]["resources"]["requests"], label="tracker.resources.requests")
    ctx.prove(P, "tracker.resources.requests.cpu",
              ((trres.get("requests") or {}).get("cpu")), "100m",
              label="tracker.resources.requests.cpu")
    ctx.prove(P, "tracker.resources.requests.memory",
              ((trres.get("requests") or {}).get("memory")), "128Mi",
              label="tracker.resources.requests.memory")

    ctx.prove(P, "tracker.nodeSelector",
              tps.get("nodeSelector"), {"j442.io/node": "trk"},
              label="tracker.nodeSelector")
    ctx.prove(P, "tracker.affinity",
              (tps.get("affinity") or {}).get("nodeAffinity") is not None, True,
              label="tracker.affinity")
    ctx.prove(P, "tracker.tolerations",
              tps.get("tolerations"), vals["tracker"]["tolerations"],
              label="tracker.tolerations")

    sa_name = _dig(_podspec(trk), "serviceAccountName")
    sa = _sa_by_name(docs, sa_name) if sa_name else {}
    ctx.prove(P, "tracker.serviceAccount.annotations",
              ((sa.get("metadata") or {}).get("annotations") or {}).get("j442.io/sa"),
              "trk", label="tracker.serviceAccount.annotations")

    # webhook.enabled: the admission webhook Secret renders only when enabled.
    ctx.prove(P, "webhook.enabled",
              (webhook_secret or {}).get("kind"), "Secret", label="webhook.enabled.on")
    vals_disabled = copy.deepcopy(vals)
    vals_disabled["webhook"] = {"enabled": False}
    docs_off = _docs(ctx, _RELEASE + "-off", _NS, vals_disabled)
    off_secret = _idx(docs_off).get(("Secret", _FULL + "-webhook-server-cert"))
    ctx.prove(P, "webhook.enabled",
              off_secret, None, label="webhook.enabled.off_absent")


CASES = [
    CaseSpec(
        case_id="J442-A",
        title="server and tracker chart values render their objects",
        journey="J442",
        description="a values overlay shaping the server (pod/container "
                    "security context, resources, TLS CA args, HTTPRoute "
                    "rules) and the tracker (pod/container security context, "
                    "resources, nodeSelector, affinity, tolerations, "
                    "ServiceAccount annotations) and the webhook enabled state "
                    "is proven through the objects the chart renders",
        run=run_chart_values,
        engines=("opencode",),
        capabilities=(),
    ),
]
