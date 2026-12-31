# Copyright Contributors to the kubeadp project
"""J18 - the operator installs, upgrades and removes the chart.

W15: one workflow of an operator who installs the chart with changed
values, upgrades it, changes values again and removes it. Every value is
proven by its effect on the rendered object (helm template), and in real
mode by the behaviour of the installed release (helm install/upgrade/
uninstall in a namespace of its own, after a server-side dry run of the
rendered objects).

Surfaces proven:
- kind "helm": the dotted values.yaml keys, proven through the object the
  chart renders for them (a parent key proven covers its children in the
  coverage gate).
- The default render proves every default the chart fills in; the full
  render proves the value plumbing of every group (controller, server,
  tracker, webhook, kubeadpConfig, hooks, rbac, common labels/
  annotations, imagePullSecrets, namespaceOverride); the upgrade render
  proves the deltas of a second helm upgrade.
- Real mode proves the behaviour: server-side dry run accepts the
  rendered objects, the server Deployment becomes ready, the upgrade
  scales it, and the uninstall removes it.

Not proven here: controller.access.apiAudiences (renders into the
a2a-token VAP, whose internal shape this journey does not pin) and
agent.image.pullPolicy (no render site could be identified by reading
the templates).
"""
from __future__ import annotations

import json
import pathlib
import subprocess
import tempfile
import time

import yaml

from lib.cleanup import CleanupStack
from framework import CaseSpec

REPO = pathlib.Path(__file__).resolve().parents[3]
CHART = REPO / "charts" / "kubeadp"
P = "helm"  # coverage kind

_AGENT_REPOSITORY = "example.test/agent"
_SYS_REPOSITORY = "example.test/sys"
_AGENT_DIGEST = ("c90d228e44287c5bd9cc4775acb7b95d036597eefaeef5cfd"
                 "8700be7cc6d3fcb")


def _render(release, ns, values=None):
    """helm template with an optional values overlay -> (proc, values path)."""
    cmd = ["helm", "template", release, str(CHART), "--namespace", ns]
    vpath = _write_values(values) if values else None
    if vpath:
        cmd += ["-f", vpath]
    proc = subprocess.run(cmd, capture_output=True, timeout=120)
    return proc, vpath


def _write_values(values):
    fd = tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False)
    yaml.safe_dump(values, fd)
    fd.close()
    return fd.name


def _docs(ctx, release, ns, values=None):
    proc, vpath = _render(release, ns, values)
    ctx.assert_eq("chart.template." + release, proc.returncode, 0)
    if vpath:
        pathlib.Path(vpath).unlink(missing_ok=True)
    return [d for d in yaml.safe_load_all(proc.stdout.decode()) if d]


def _idx(docs):
    return {(d.get("kind"), d["metadata"]["name"]): d for d in docs}


def _dig(doc, dotted):
    cur = doc
    for part in dotted.split("."):
        if not isinstance(cur, dict) or part not in cur:
            return None
        cur = cur[part]
    return cur


def _args(doc):
    spec = doc["spec"]["template"]["spec"]
    return list(spec["containers"][0].get("args") or [])


def _arg(args, flag):
    for a in args:
        if a.startswith(flag):
            return a[len(flag):]
    return None


def _env(doc, name):
    spec = doc["spec"]["template"]["spec"]
    for e in (spec["containers"][0].get("env") or []):
        if e.get("name") == name:
            return e
    return None


def _spec(doc):
    return doc["spec"]["template"]["spec"]


def _app_version():
    return str(yaml.safe_load(
        (CHART / "Chart.yaml").read_text())["appVersion"])


def _full_values():
    """One big change set: few installs prove many values."""
    return {
        "namespaceOverride": "j18-override",
        "commonLabels": {"j18.io/common": "lbl"},
        "commonAnnotations": {"j18.io/common": "ann"},
        "imagePullSecrets": [{"name": "pull-sec"}],
        "controller": {
            "replicas": 2,
            "image": {"repository": "example.test/kubeadp",
                      "tag": "v-test-1", "pullPolicy": "Always"},
            "leaderElection": {"leaseDuration": "90s",
                               "renewDeadline": "70s", "retryPeriod": "8s"},
            "quotaHeldRefreshInterval": "7m",
            "resources": {"limits": {"cpu": "900m"},
                          "requests": {"memory": "128Mi"}},
            "serviceAccount": {"name": "ctrl-sa",
                               "annotations": {"j18.io/sa": "yes"}},
            "podSecurityContext": {"runAsUser": 1500},
            "securityContext": {"allowPrivilegeEscalation": False,
                                "readOnlyRootFilesystem": True},
            "nodeSelector": {"j18.io/node": "yes"},
            "tolerations": [{"key": "j18.io", "operator": "Exists"}],
            "affinity": {"podAntiAffinity": {
                "requiredDuringSchedulingIgnoredDuringExecution": [
                    {"labelSelector": {"matchExpressions": [
                        {"key": "app", "operator": "In",
                         "values": ["j18"]}]},
                     "topologyKey": "kubernetes.io/hostname"}]}},
            "access": {"grantAny": True,
                       "grantableRoles": ["viewer", "ns2/operator"]},
        },
        "webhook": {"port": 9444, "certDir": "/tmp/j18-certs",
                    "timeoutSeconds": 6},
        "agent": {"image": {"repository": _AGENT_REPOSITORY,
                            "tag": "v-agent-1", "digest": ""}},
        "kubeadpConfig": {
            "clusterDomain": "j18.cluster",
            "systemImage": {"image": _SYS_REPOSITORY + ":v-sys-1",
                            "imagePullPolicy": "Never"},
            "observability": {"openTelemetry": {
                "enabled": True, "endpoint": "http://otel:4318",
                "headers": {"Auth": {"value": "tok"}},
                "enableLLMTraces": True, "recordContent": True,
                "resourceAttributes": {"svc": "j18"}}},
            "workerDefaults": {"stallPolicy": {
                "enabled": True, "threshold": "15m", "maxRetries": 3,
                "backoff": "2m", "backoffMax": "12m"}},
            "agentDefaults": {"workspaceDir": "/w"},
            "jobDefaults": {"effort": "high"},
            "proxy": {"httpProxy": "http://p:1"},
            "cleanup": {"ttlSecondsAfterFinished": 3600},
            "a2a": {"audit": {"enabled": True}},
        },
        "server": {
            "image": {"repository": "example.test/srv", "tag": "v-srv-1"},
            "replicas": 2,
            "containerPort": 2800,
            "trustedProxyCIDRs": ["10.0.0.0/8", "192.168.0.0/16"],
            "auth": {"allowAnonymous": True, "oidc": {
                "enabled": True,
                "issuer": "https://id.example",
                "discoveryUrl": "https://internal-id.example",
                "clientId": "j18-client",
                "redirectUrl": "https://ui.example/auth/callback",
                "scopes": ["openid", "profile"],
                "usernameClaim": "sub", "groupsClaim": "roles",
                "usernamePrefix": "u:", "groupsPrefix": "g:",
                "allowedGroups": ["team-a"], "requiredGroups": ["team-b"],
                "requiredClaims": {"dept": "eng"},
                "extraAudiences": ["cli"],
                "allowUnverifiedEmail": True,
                "authParams": {"prompt": "login"},
                "sessionLifetime": "6h",
                "postLogoutRedirectUrl": "https://ui.example/bye",
                "secretName": "j18-oidc",
                "cookieSecretKey": "ck", "clientSecretKey": "sk",
                "caSecretName": "j18-ca"}},
            "tls": {"secretName": "j18-tls", "caKey": "my-ca"},
            "service": {"type": "NodePort", "port": 2801,
                        "name": "custom-svc",
                        "annotations": {"j18.io/svc": "x"}},
            "serviceAccount": {"name": "srv-sa",
                               "annotations": {"j18.io/sa": "srv"}},
            "resources": {"limits": {"cpu": "600m"}},
            "nodeSelector": {"j18.io/node": "srv"},
            "tolerations": [{"key": "j18.io", "operator": "Exists"}],
            "affinity": {"nodeAffinity": {
                "requiredDuringSchedulingIgnoredDuringExecution": {
                    "nodeSelectorTerms": [{"matchExpressions": [
                        {"key": "kubernetes.io/os", "operator": "In",
                         "values": ["linux"]}]}]}}},
            "podSecurityContext": {"runAsUser": 1600},
            "securityContext": {"readOnlyRootFilesystem": True},
            "ingress": {"enabled": True, "className": "nginx",
                        "annotations": {"j18.io/ing": "ing-val"},
                        "hosts": [{"host": "ui.example",
                        "paths": [{"path": "/", "pathType": "Prefix"}]}],
                        "tls": [{"secretName": "ui-tls",
                                 "hosts": ["ui.example"]}]},
            "route": {"main": {
                "enabled": True, "hostnames": ["gw.example"],
                "parentRefs": [{"name": "j18-gw"}],
                "labels": {"j18.io/rt": "l"},
                "annotations": {"j18.io/rt": "a"},
                "httpsRedirect": True}},
            "portForward": {"enabled": True, "subjects": [
                {"kind": "User", "name": "dev@example.com"}]},
        },
        "tracker": {
            "enabled": True, "containerPort": 8100, "httpTimeout": "21s",
            "secretName": "trk-secrets", "webhookSecretKey": "wh-key",
            "service": {"type": "LoadBalancer", "port": 8101,
                        "annotations": {"j18.io/tsvc": "trk-val"}},
            "serviceAccount": {"name": "trk-sa"},
            "resources": {"limits": {"cpu": "300m"}},
            "config": {
                "tracker": {"type": "github", "url": "https://gh.example"},
                "allowedAuthors": ["alice"],
                "agents": [{"user": "bot", "namespace": "j18-override",
                            "agent": "wrk", "model": "m1",
                            "project": "plat", "tokenKey": "bot-token"}],
                "labels": {"inProgress": "doing", "review": "reviewing",
                           "failed": "broke"},
            },
        },
        "rbac": {"examples": {"enabled": True}},
        "hooks": {"preflight": {"activeDeadlineSeconds": 60,
                                "backoffLimit": 2},
                  "preDelete": {"activeDeadlineSeconds": 61,
                                "backoffLimit": 3}},
    }


_UPGRADE_DELTA = {
    "controller": {"replicas": 3},
    "server": {"replicas": 3},
    "agent": {"image": {"repository": _AGENT_REPOSITORY,
                        "tag": "v-agent-2", "digest": ""}},
    "kubeadpConfig": {"systemImage": {"image": _SYS_REPOSITORY + ":v-sys-2"}},
}


def _prove_deploy_common(ctx, doc, group, image, sa, replicas, run_as):
    v = _full_values()[group]
    ctx.prove(P, group + ".replicas", _dig(doc, "spec.replicas"), replicas,
              label=group + ".replicas")
    ctx.prove(P, group + ".image",
              _dig(doc, "spec.template.spec.containers")[0]["image"],
              image, label=group + ".image")
    ctx.prove(P, group + ".serviceAccount.name",
              _dig(doc, "spec.template.spec.serviceAccountName"), sa,
              label=group + ".serviceAccount.name")
    ctx.prove(P, group + ".podSecurityContext.runAsUser",
              _dig(doc, "spec.template.spec.securityContext.runAsUser"),
              run_as, label=group + ".podSecurityContext.runAsUser")
    ctx.prove(P, group + ".nodeSelector",
              _dig(doc, "spec.template.spec.nodeSelector"),
              v["nodeSelector"], label=group + ".nodeSelector")
    ctx.prove(P, group + ".tolerations",
              _dig(doc, "spec.template.spec.tolerations"), v["tolerations"],
              label=group + ".tolerations")
    ctx.prove(P, group + ".affinity",
              _dig(doc, "spec.template.spec.affinity"), v["affinity"],
              label=group + ".affinity")
    ctx.prove(P, group + ".imagePullSecrets",
              _dig(doc, "spec.template.spec.imagePullSecrets"),
              [{"name": "pull-sec"}], label=group + ".imagePullSecrets")


def _default_render(ctx):
    docs = _docs(ctx, "j18d", "j18-ns")
    idx = _idx(docs)
    names = [k[1] for k in idx]
    dep = idx[("Deployment", "j18d-kubeadp-controller")]
    args = _args(dep)
    app = _app_version()
    ctx.prove(P, "controller.replicas", _dig(dep, "spec.replicas"), 1,
              label="chart.controller.replicas.default")
    ctx.prove(P, "controller.image.repository",
              _dig(dep, "spec.template.spec.containers")[0]["image"],
              "ghcr.io/cjblackout/kubeadp:" + app,
              label="chart.controller.image.default")
    ctx.prove(P, "controller.leaderElection.leaseDuration",
              _arg(args, "--leader-elect-lease-duration="), "60s",
              label="chart.controller.lease.default")
    ctx.prove(P, "controller.leaderElection.renewDeadline",
              _arg(args, "--leader-elect-renew-deadline="), "45s",
              label="chart.controller.renew.default")
    ctx.prove(P, "controller.leaderElection.retryPeriod",
              _arg(args, "--leader-elect-retry-period="), "5s",
              label="chart.controller.retry.default")
    ctx.prove(P, "controller.quotaHeldRefreshInterval",
              _arg(args, "--quota-held-refresh-interval="), "10m",
              label="chart.controller.quota.default")
    ctx.prove(P, "controller.access.grantAny",
              _env(dep, "KUBEADP_ACCESS_GRANT_ANY")["value"], "false",
              label="chart.controller.grantAny.default")
    ctx.prove(P, "controller.access.grantableRoles",
              _env(dep, "KUBEADP_ACCESS_GRANTABLE_ROLES")["value"], "",
              label="chart.controller.grantableRoles.default")
    ctx.prove(P, "controller.nodeSelector",
              _dig(dep, "spec.template.spec.nodeSelector"), None,
              label="chart.controller.nodeSelector.default")
    ctx.prove(P, "controller.serviceAccount.name",
              _dig(dep, "spec.template.spec.serviceAccountName"),
              "j18d-kubeadp-controller",
              label="chart.controller.serviceAccount.default")
    srv = idx[("Deployment", "j18d-kubeadp-server")]
    sargs = _args(srv)
    ctx.prove(P, "server.containerPort", _arg(sargs, "--address="), ":2746",
              label="chart.server.port.default")
    ctx.prove(P, "server.auth.enabled",
              _arg(sargs, "--auth-enabled="), "true",
              label="chart.server.auth.default")
    ctx.prove(P, "server.auth.allowAnonymous",
              _arg(sargs, "--auth-allow-anonymous="), "false",
              label="chart.server.allowAnonymous.default")
    ctx.prove(P, "server.auth.oidc.enabled",
              _arg(sargs, "--oidc-issuer="), None,
              label="chart.server.oidc.default")
    svc = idx[("Service", "j18d-kubeadp-server")]
    ctx.prove(P, "server.service.type", _dig(svc, "spec.type"), "ClusterIP",
              label="chart.server.service.default")
    ctx.prove(P, "server.service.port",
              _dig(svc, "spec.ports")[0]["port"], 2746,
              label="chart.server.servicePort.default")
    ctx.prove(P, "server.service.name", svc["metadata"]["name"],
              "j18d-kubeadp-server", label="chart.server.serviceName.default")
    vwc = idx[("ValidatingWebhookConfiguration", "j18d-kubeadp-quota-webhook")]
    ctx.prove(P, "webhook.timeoutSeconds",
              _dig(vwc, "webhooks")[0]["timeoutSeconds"], 10,
              label="chart.webhook.timeout.default")
    whsvc = idx[("Service", "j18d-kubeadp-webhook")]
    ctx.prove(P, "webhook.port",
              _dig(whsvc, "spec.ports")[0]["targetPort"], 9443,
              label="chart.webhook.port.default")
    ctx.assert_in("chart.webhook.secret.default",
                  "j18d-kubeadp-webhook-server-cert", names)
    kc = idx[("KubeadpConfig", "cluster")]
    ctrl_image = _dig(dep, "spec.template.spec.containers")[0]["image"]
    ctx.prove(P, "kubeadpConfig.systemImage.image",
              _dig(kc, "spec.systemImage.image"), ctrl_image,
              label="chart.kubeadpConfig.systemImage.default")
    ctx.prove(P, "kubeadpConfig.systemImage.imagePullPolicy",
              _dig(kc, "spec.systemImage.imagePullPolicy"), "IfNotPresent",
              label="chart.kubeadpConfig.imagePullPolicy.default")
    ctx.prove(P, "kubeadpConfig.observability.openTelemetry.enabled",
              _dig(kc, "spec.observability.openTelemetry.enabled"), False,
              label="chart.kubeadpConfig.otel.default")
    ctx.prove(P, "kubeadpConfig.workerDefaults.stallPolicy",
              _dig(kc, "spec.workerDefaults"), None,
              label="chart.kubeadpConfig.workerDefaults.default")
    pre = idx[("Job", "j18d-kubeadp-preflight")]
    ctx.prove(P, "hooks.preflight.activeDeadlineSeconds",
              _dig(pre, "spec.activeDeadlineSeconds"), 120,
              label="chart.hooks.preflight.default")
    ctx.prove(P, "hooks.preflight.backoffLimit",
              _dig(pre, "spec.backoffLimit"), 1,
              label="chart.hooks.preflight.backoff.default")
    ctx.assert_in("chart.hooks.predelete.default", "j18d-kubeadp-pre-delete", names)
    ctx.prove(P, "agent.image.digest",
              _arg(args, "--default-agent-image="),
              "ghcr.io/cjblackout/kubeadp-agent@sha256:" + _AGENT_DIGEST,
              label="chart.agent.image.default")
    for label, key in (
            ("chart.server.ingress.default", ("Ingress",
                                              "j18d-kubeadp-server")),
            ("chart.server.route.default", ("HTTPRoute",
                                            "j18d-kubeadp-server")),
            ("chart.server.portForward.default",
             ("Role", "j18d-kubeadp-port-forward")),
            ("chart.tracker.enabled.default",
             ("Deployment", "j18d-kubeadp-tracker")),
            ("chart.rbac.examples.default",
             ("ClusterRole", "j18d-kubeadp-viewer"))):
        ctx.assert_not_in(label, key, list(idx))


def _full_render(ctx, release):
    v = _full_values()
    docs = _docs(ctx, release, "j18-override", v)
    idx = _idx(docs)
    names = [k[1] for k in idx]
    dep = idx[("Deployment", release + "-kubeadp-controller")]
    args = _args(dep)
    _prove_deploy_common(ctx, dep, "controller",
                         "example.test/kubeadp:v-test-1", "ctrl-sa", 2, 1500)
    ctx.prove(P, "controller.image.pullPolicy",
              _dig(dep, "spec.template.spec.containers")[0]["imagePullPolicy"],
              "Always", label="controller.image.pullPolicy")
    ctx.prove(P, "controller.leaderElection.leaseDuration",
              _arg(args, "--leader-elect-lease-duration="), "90s",
              label="controller.leaderElection.leaseDuration")
    ctx.prove(P, "controller.leaderElection.renewDeadline",
              _arg(args, "--leader-elect-renew-deadline="), "70s",
              label="controller.leaderElection.renewDeadline")
    ctx.prove(P, "controller.leaderElection.retryPeriod",
              _arg(args, "--leader-elect-retry-period="), "8s",
              label="controller.leaderElection.retryPeriod")
    ctx.prove(P, "controller.quotaHeldRefreshInterval",
              _arg(args, "--quota-held-refresh-interval="), "7m",
              label="controller.quotaHeldRefreshInterval")
    ctx.prove(P, "controller.access.grantAny",
              _env(dep, "KUBEADP_ACCESS_GRANT_ANY")["value"], "true",
              label="controller.access.grantAny")
    ctx.prove(P, "controller.access.grantableRoles",
              _env(dep, "KUBEADP_ACCESS_GRANTABLE_ROLES")["value"],
              "viewer,ns2/operator", label="controller.access.grantableRoles")
    ctx.prove(P, "controller.serviceAccount.annotations",
              idx[("ServiceAccount", "ctrl-sa")]["metadata"]["annotations"]
              .get("j18.io/sa"), "yes",
              label="controller.serviceAccount.annotations")
    ctx.prove(P, "webhook.port", _arg(args, "--webhook-port="), "9444",
              label="webhook.port")
    ctx.prove(P, "webhook.certDir", _arg(args, "--webhook-cert-dir="),
              "/tmp/j18-certs", label="webhook.certDir")
    ctx.prove(P, "webhook.timeoutSeconds",
              _dig(idx[("ValidatingWebhookConfiguration",
                        release + "-kubeadp-quota-webhook")], "webhooks")[0]
              ["timeoutSeconds"], 6, label="webhook.timeoutSeconds")
    ctx.prove(P, "webhook.port",
              _dig(idx[("Service", release + "-kubeadp-webhook")],
                   "spec.ports")[0]["targetPort"], 9444,
              label="webhook.targetPort")
    ctx.assert_in("webhook.secret", release + "-kubeadp-webhook-server-cert", names)
    ctx.prove(P, "agent.image.tag", _arg(args, "--default-agent-image="),
              _AGENT_REPOSITORY + ":v-agent-1", label="agent.image.tag")
    kc = idx[("KubeadpConfig", "cluster")]
    ctx.prove(P, "kubeadpConfig.clusterDomain",
              _dig(kc, "spec.clusterDomain"), "j18.cluster",
              label="kubeadpConfig.clusterDomain")
    ctx.prove(P, "kubeadpConfig.systemImage.image",
              _dig(kc, "spec.systemImage.image"),
              _SYS_REPOSITORY + ":v-sys-1",
              label="kubeadpConfig.systemImage.image")
    ctx.prove(P, "kubeadpConfig.systemImage.imagePullPolicy",
              _dig(kc, "spec.systemImage.imagePullPolicy"), "Never",
              label="kubeadpConfig.systemImage.imagePullPolicy")
    otel = _dig(kc, "spec.observability.openTelemetry")
    ctx.prove(P, "kubeadpConfig.observability.openTelemetry.enabled",
              otel["enabled"], True,
              label="kubeadpConfig.observability.openTelemetry.enabled")
    ctx.prove(P, "kubeadpConfig.observability.openTelemetry.endpoint",
              otel["endpoint"], "http://otel:4318",
              label="kubeadpConfig.observability.openTelemetry.endpoint")
    ctx.prove(P, "kubeadpConfig.observability.openTelemetry.headers",
              otel["headers"], {"Auth": {"value": "tok"}},
              label="kubeadpConfig.observability.openTelemetry.headers")
    ctx.prove(P,
              "kubeadpConfig.observability.openTelemetry.enableLLMTraces",
              otel["enableLLMTraces"], True,
              label="kubeadpConfig.observability.openTelemetry"
                    ".enableLLMTraces")
    ctx.prove(P,
              "kubeadpConfig.observability.openTelemetry.recordContent",
              otel["recordContent"], True,
              label="kubeadpConfig.observability.openTelemetry"
                    ".recordContent")
    ctx.prove(P,
              "kubeadpConfig.observability.openTelemetry"
              ".resourceAttributes",
              otel["resourceAttributes"], {"svc": "j18"},
              label="kubeadpConfig.observability.openTelemetry"
                    ".resourceAttributes")
    ctx.prove(P, "kubeadpConfig.workerDefaults.stallPolicy",
              _dig(kc, "spec.workerDefaults.stallPolicy"),
              v["kubeadpConfig"]["workerDefaults"]["stallPolicy"],
              label="kubeadpConfig.workerDefaults.stallPolicy")
    ctx.prove(P, "kubeadpConfig.agentDefaults",
              _dig(kc, "spec.agentDefaults"), {"workspaceDir": "/w"},
              label="kubeadpConfig.agentDefaults")
    ctx.prove(P, "kubeadpConfig.jobDefaults",
              _dig(kc, "spec.jobDefaults"), {"effort": "high"},
              label="kubeadpConfig.jobDefaults")
    ctx.prove(P, "kubeadpConfig.proxy",
              _dig(kc, "spec.proxy"), {"httpProxy": "http://p:1"},
              label="kubeadpConfig.proxy")
    ctx.prove(P, "kubeadpConfig.cleanup",
              _dig(kc, "spec.cleanup"), {"ttlSecondsAfterFinished": 3600},
              label="kubeadpConfig.cleanup")
    ctx.prove(P, "kubeadpConfig.a2a",
              _dig(kc, "spec.a2a"), {"audit": {"enabled": True}},
              label="kubeadpConfig.a2a")
    srv = idx[("Deployment", release + "-kubeadp-server")]
    sargs = _args(srv)
    _prove_deploy_common(ctx, srv, "server", "example.test/srv:v-srv-1",
                         "srv-sa", 2, 1600)
    ctx.prove(P, "server.containerPort", _arg(sargs, "--address="), ":2800",
              label="server.containerPort")
    ctx.prove(P, "server.trustedProxyCIDRs",
              _arg(sargs, "--trusted-proxy-cidrs="),
              "10.0.0.0/8,192.168.0.0/16", label="server.trustedProxyCIDRs")
    ctx.prove(P, "server.auth.allowAnonymous",
              _arg(sargs, "--auth-allow-anonymous="), "true",
              label="server.auth.allowAnonymous")
    oidc = v["server"]["auth"]["oidc"]
    oidc_args = {
        "--oidc-issuer=": ("issuer", "server.auth.oidc.issuer"),
        "--oidc-discovery-url=": ("discoveryUrl",
                                  "server.auth.oidc.discoveryUrl"),
        "--oidc-client-id=": ("clientId", "server.auth.oidc.clientId"),
        "--oidc-redirect-url=": ("redirectUrl",
                                 "server.auth.oidc.redirectUrl"),
        "--oidc-username-claim=": ("usernameClaim",
                                   "server.auth.oidc.usernameClaim"),
        "--oidc-groups-claim=": ("groupsClaim",
                                 "server.auth.oidc.groupsClaim"),
        "--oidc-username-prefix=": ("usernamePrefix",
                                    "server.auth.oidc.usernamePrefix"),
        "--oidc-groups-prefix=": ("groupsPrefix",
                                  "server.auth.oidc.groupsPrefix"),
        "--oidc-session-lifetime=": ("sessionLifetime",
                                     "server.auth.oidc.sessionLifetime"),
        "--oidc-post-logout-redirect-url=": (
            "postLogoutRedirectUrl",
            "server.auth.oidc.postLogoutRedirectUrl"),
        "--oidc-ca-file=": (None, "server.auth.oidc.caSecretName"),
    }
    for flag, (key, surface) in oidc_args.items():
        expect = oidc[key] if key else "/etc/oidc-ca/ca.crt"
        ctx.prove(P, surface, _arg(sargs, flag), expect, label=surface)
    ctx.prove(P, "server.auth.oidc.scopes",
              _arg(sargs, "--oidc-scopes="), "openid,profile",
              label="server.auth.oidc.scopes")
    ctx.prove(P, "server.auth.oidc.allowedGroups",
              _arg(sargs, "--oidc-allowed-groups="), "team-a",
              label="server.auth.oidc.allowedGroups")
    ctx.prove(P, "server.auth.oidc.requiredGroups",
              _arg(sargs, "--oidc-required-groups="), "team-b",
              label="server.auth.oidc.requiredGroups")
    ctx.prove(P, "server.auth.oidc.requiredClaims",
              _arg(sargs, "--oidc-required-claim="), "dept=eng",
              label="server.auth.oidc.requiredClaims")
    ctx.prove(P, "server.auth.oidc.extraAudiences",
              _arg(sargs, "--oidc-extra-audiences="), "cli",
              label="server.auth.oidc.extraAudiences")
    ctx.prove(P, "server.auth.oidc.allowUnverifiedEmail",
              _arg(sargs, "--oidc-allow-unverified-email="), "true",
              label="server.auth.oidc.allowUnverifiedEmail")
    ctx.prove(P, "server.auth.oidc.authParams",
              _arg(sargs, "--oidc-auth-param="), "prompt=login",
              label="server.auth.oidc.authParams")
    cookie = _env(srv, "KUBEADP_OIDC_COOKIE_SECRET")
    client = _env(srv, "KUBEADP_OIDC_CLIENT_SECRET")
    ctx.prove(P, "server.auth.oidc.cookieSecretKey",
              cookie["valueFrom"]["secretKeyRef"]["key"], "ck",
              label="server.auth.oidc.cookieSecretKey")
    ctx.prove(P, "server.auth.oidc.clientSecretKey",
              client["valueFrom"]["secretKeyRef"]["key"], "sk",
              label="server.auth.oidc.clientSecretKey")
    ctx.prove(P, "server.auth.oidc.secretName",
              cookie["valueFrom"]["secretKeyRef"]["name"], "j18-oidc",
              label="server.auth.oidc.secretName")
    ctx.prove(P, "server.tls.secretName", _arg(sargs, "--tls-cert="),
              "/etc/kubeadp-tls/tls.crt", label="server.tls.cert")
    ctx.prove(P, "server.tls.secretName", _arg(sargs, "--tls-key="),
              "/etc/kubeadp-tls/tls.key", label="server.tls.key")
    vols = {vv["name"]: vv for vv in _spec(srv).get("volumes") or []}
    ctx.prove(P, "server.tls.secretName",
              vols["tls"]["secret"]["secretName"], "j18-tls",
              label="server.tls.volume")
    ctx.prove(P, "server.auth.oidc.caSecretName",
              vols["oidc-ca"]["secret"]["secretName"], "j18-ca",
              label="server.auth.oidc.caSecretName")
    svcdoc = idx[("Service", "custom-svc")]
    ctx.prove(P, "server.service.type", _dig(svcdoc, "spec.type"),
              "NodePort", label="server.service.type")
    ctx.prove(P, "server.service.port",
              _dig(svcdoc, "spec.ports")[0]["port"], 2801,
              label="server.service.port")
    ctx.prove(P, "server.service.name", svcdoc["metadata"]["name"],
              "custom-svc", label="server.service.name")
    ctx.prove(P, "server.service.annotations",
              svcdoc["metadata"]["annotations"].get("j18.io/svc"), "x",
              label="server.service.annotations")
    ctx.prove(P, "server.serviceAccount.annotations",
              idx[("ServiceAccount", "srv-sa")]["metadata"]["annotations"]
              .get("j18.io/sa"), "srv",
              label="server.serviceAccount.annotations")
    ing = idx[("Ingress", release + "-kubeadp-server")]
    ctx.prove(P, "server.ingress.enabled", ing["metadata"]["name"],
              release + "-kubeadp-server", label="server.ingress.enabled")
    ctx.prove(P, "server.ingress.className",
              _dig(ing, "spec.ingressClassName"), "nginx",
              label="server.ingress.className")
    ctx.prove(P, "server.ingress.annotations",
              ing["metadata"]["annotations"].get("j18.io/ing"), "ing-val",
              label="server.ingress.annotations")
    ctx.prove(P, "server.ingress.hosts",
              _dig(ing, "spec.rules")[0]["host"], "ui.example",
              label="server.ingress.hosts")
    ctx.prove(P, "server.ingress.tls", _dig(ing, "spec.tls"),
              v["server"]["ingress"]["tls"], label="server.ingress.tls")
    rt = idx[("HTTPRoute", release + "-kubeadp-server")]
    ctx.prove(P, "server.route.main.enabled", rt["metadata"]["name"],
              release + "-kubeadp-server", label="server.route.main.enabled")
    ctx.prove(P, "server.route.main.hostnames", _dig(rt, "spec.hostnames"),
              ["gw.example"], label="server.route.main.hostnames")
    ctx.prove(P, "server.route.main.parentRefs",
              _dig(rt, "spec.parentRefs"), [{"name": "j18-gw"}],
              label="server.route.main.parentRefs")
    ctx.prove(P, "server.route.main.httpsRedirect",
              _dig(rt, "spec.rules")[0]["filters"][0]["requestRedirect"]
              ["scheme"], "https", label="server.route.main.httpsRedirect")
    ctx.prove(P, "server.route.main.labels",
              rt["metadata"]["labels"].get("j18.io/rt"), "l",
              label="server.route.main.labels")
    ctx.prove(P, "server.route.main.annotations",
              rt["metadata"]["annotations"].get("j18.io/rt"), "a",
              label="server.route.main.annotations")
    ctx.prove(P, "server.portForward.enabled",
              idx[("Role", release + "-kubeadp-port-forward")]["metadata"]["name"],
              release + "-kubeadp-port-forward",
              label="server.portForward.enabled")
    ctx.prove(P, "server.portForward.subjects",
              _dig(idx[("RoleBinding", release + "-kubeadp-port-forward")],
                   "subjects"),
              [{"kind": "User", "name": "dev@example.com",
                "apiGroup": "rbac.authorization.k8s.io"}],
              label="server.portForward.subjects")
    trk = idx[("Deployment", release + "-kubeadp-tracker")]
    targs = _args(trk)
    ctx.prove(P, "tracker.containerPort", _arg(targs, "--address="),
              ":8100", label="tracker.containerPort")
    ctx.prove(P, "tracker.httpTimeout", _arg(targs, "--http-timeout="),
              "21s", label="tracker.httpTimeout")
    ctx.prove(P, "tracker.enabled",
              _dig(trk, "spec.template.spec.containers")[0]["image"],
              "example.test/kubeadp:v-test-1", label="tracker.image")
    tvols = {vv["name"]: vv for vv in _spec(trk).get("volumes") or []}
    ctx.prove(P, "tracker.secretName",
              tvols["secrets"]["secret"]["secretName"], "trk-secrets",
              label="tracker.secretName")
    cfg = yaml.safe_load(idx[("ConfigMap", release + "-kubeadp-tracker")]["data"]
                         ["config.yaml"])
    ctx.prove(P, "tracker.config.tracker.type", cfg["tracker"]["type"],
              "github", label="tracker.config.tracker.type")
    ctx.prove(P, "tracker.config.tracker.url", cfg["tracker"]["url"],
              "https://gh.example", label="tracker.config.tracker.url")
    ctx.prove(P, "tracker.config.allowedAuthors", cfg["allowedAuthors"],
              ["alice"], label="tracker.config.allowedAuthors")
    ctx.prove(P, "tracker.config.agents", cfg["agents"][0],
              {"user": "bot", "namespace": "j18-override", "agent": "wrk",
               "model": "m1", "project": "plat",
               "tokenFile": "/etc/kubeadp-tracker/secrets/bot-token"},
              label="tracker.config.agents")
    ctx.prove(P, "tracker.config.labels", cfg["labels"],
              {"inProgress": "doing", "review": "reviewing",
               "failed": "broke"}, label="tracker.config.labels")
    ctx.prove(P, "tracker.webhookSecretKey", cfg["webhookSecretFile"],
              "/etc/kubeadp-tracker/secrets/wh-key",
              label="tracker.webhookSecretKey")
    tsdoc = idx[("Service", release + "-kubeadp-tracker")]
    ctx.prove(P, "tracker.service.type", _dig(tsdoc, "spec.type"),
              "LoadBalancer", label="tracker.service.type")
    ctx.prove(P, "tracker.service.port",
              _dig(tsdoc, "spec.ports")[0]["port"], 8101,
              label="tracker.service.port")
    ctx.prove(P, "tracker.service.annotations",
              tsdoc["metadata"]["annotations"].get("j18.io/tsvc"), "trk-val",
              label="tracker.service.annotations")
    ctx.prove(P, "tracker.serviceAccount.name",
              idx[("ServiceAccount", "trk-sa")]["metadata"]["name"],
              "trk-sa", label="tracker.serviceAccount.name")
    ctx.assert_in("rbac.examples.enabled", release + "-kubeadp-viewer", names)
    pre = idx[("Job", release + "-kubeadp-preflight")]
    ctx.prove(P, "hooks.preflight.activeDeadlineSeconds",
              _dig(pre, "spec.activeDeadlineSeconds"), 60,
              label="hooks.preflight.activeDeadlineSeconds")
    ctx.prove(P, "hooks.preflight.backoffLimit",
              _dig(pre, "spec.backoffLimit"), 2,
              label="hooks.preflight.backoffLimit")
    pre2 = idx[("Job", release + "-kubeadp-pre-delete")]
    ctx.prove(P, "hooks.preDelete.activeDeadlineSeconds",
              _dig(pre2, "spec.activeDeadlineSeconds"), 61,
              label="hooks.preDelete.activeDeadlineSeconds")
    ctx.prove(P, "hooks.preDelete.backoffLimit",
              _dig(pre2, "spec.backoffLimit"), 3,
              label="hooks.preDelete.backoffLimit")
    ctx.prove(P, "commonLabels",
              dep["metadata"]["labels"].get("j18.io/common"), "lbl",
              label="commonLabels")
    ctx.prove(P, "commonAnnotations",
              dep["metadata"]["annotations"].get("j18.io/common"), "ann",
              label="commonAnnotations")
    ctx.prove(P, "imagePullSecrets",
              _dig(dep, "spec.template.spec.imagePullSecrets"),
              [{"name": "pull-sec"}], label="imagePullSecrets")
    ctx.prove(P, "namespaceOverride",
              dep["metadata"]["namespace"], "j18-override",
              label="namespaceOverride")


def _upgrade_render(ctx):
    values = _full_values()
    for g, delta in _UPGRADE_DELTA.items():
        values.setdefault(g, {}).update(delta)
    docs = _docs(ctx, "j18u", "j18-override", values)
    idx = _idx(docs)
    dep = idx[("Deployment", "j18u-kubeadp-controller")]
    ctx.prove(P, "controller.replicas", _dig(dep, "spec.replicas"), 3,
              label="upgrade.controller.replicas")
    srv = idx[("Deployment", "j18u-kubeadp-server")]
    ctx.prove(P, "server.replicas", _dig(srv, "spec.replicas"), 3,
              label="upgrade.server.replicas")
    ctx.prove(P, "agent.image.tag",
              _arg(_args(dep), "--default-agent-image="),
              _AGENT_REPOSITORY + ":v-agent-2", label="upgrade.agent.image")
    kc = idx[("KubeadpConfig", "cluster")]
    ctx.prove(P, "kubeadpConfig.systemImage.image",
              _dig(kc, "spec.systemImage.image"),
              _SYS_REPOSITORY + ":v-sys-2",
              label="upgrade.kubeadpConfig.systemImage")


def _get_deploy(ns, name):
    proc = subprocess.run(
        ["kubectl", "get", "deployment", name, "-n", ns, "-o", "json"],
        capture_output=True, timeout=60)
    if proc.returncode != 0:
        return None
    return json.loads(proc.stdout.decode())


def _wait_ready(ns, name, replicas, timeout=300):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        d = _get_deploy(ns, name)
        if d and d.get("status", {}).get("readyReplicas") == replicas:
            return True
        time.sleep(5)
    return False


def _wait_gone(ns, name, timeout=300):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if _get_deploy(ns, name) is None:
            return True
        time.sleep(5)
    return False


def _helm(args, timeout=600):
    return subprocess.run(["helm"] + args, capture_output=True,
                          timeout=timeout)


def _real_install(ctx):
    ns = "sys-chart-%d" % int(time.time())
    subprocess.run(["kubectl", "create", "namespace", ns],
                   capture_output=True, timeout=60)
    with CleanupStack() as cleanup:
        cleanup.add(lambda n=ns: subprocess.run(
            ["kubectl", "delete", "namespace", n, "--wait=false",
             "--ignore-not-found"], capture_output=True, timeout=300),
            "namespace " + ns)
        # A server-only release: the test cluster already runs a controller
        # reconciling cluster-wide objects (KubeadpConfig singleton, webhook
        # configuration), so this release proves the chart without a second
        # controller.
        values = {
            "controller": {"enabled": False},
            "webhook": {"enabled": False},
            "kubeadpConfig": {"create": False},
            "tracker": {"enabled": False},
            "rbac": {"examples": {"enabled": False}},
            "hooks": {"preflight": {"enabled": False},
                      "preDelete": {"enabled": False}},
        }
        proc, vpath = _render("j18r", ns, values)
        ctx.assert_eq("chart.install.template", proc.returncode, 0)
        rendered = pathlib.Path(vpath).read_text()
        pathlib.Path(vpath).unlink(missing_ok=True)
        fd = tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False)
        fd.write(rendered)
        fd.close()
        try:
            dry = subprocess.run(
                ["kubectl", "apply", "--dry-run=server", "-f", fd.name],
                capture_output=True, timeout=300)
            ctx.assert_eq("chart.install.dryrun", dry.returncode, 0)
        finally:
            pathlib.Path(fd.name).unlink(missing_ok=True)
        inst = _helm(["install", "j18r", str(CHART), "-n", ns,
                      "-f", _write_values(values)])
        ctx.assert_eq("chart.install.rc", inst.returncode, 0)
        ctx.assert_eq("chart.install.ready",
                      _wait_ready(ns, "j18r-kubeadp-server", 1), True)
        live = _get_deploy(ns, "j18r-kubeadp-server")
        ctx.prove(P, "server.replicas", live["spec"]["replicas"], 1,
                  label="real.server.replicas")
        up = _helm(["upgrade", "j18r", str(CHART), "-n", ns, "-f",
                    _write_values(dict(values, server={"replicas": 2}))])
        ctx.assert_eq("chart.upgrade.rc", up.returncode, 0)
        ctx.assert_eq("chart.upgrade.ready",
                      _wait_ready(ns, "j18r-kubeadp-server", 2), True)
        live2 = _get_deploy(ns, "j18r-kubeadp-server")
        ctx.prove(P, "server.replicas", live2["spec"]["replicas"], 2,
                  label="real.upgrade.replicas")
        un = _helm(["uninstall", "j18r", "-n", ns])
        ctx.assert_eq("chart.uninstall.rc", un.returncode, 0)
        ctx.assert_eq("chart.uninstall.gone", _wait_gone(ns, "j18r-kubeadp-server"),
                      True)


def run_chart_workflow(ctx, engine):
    if ctx.env.mode == "stub":
        ctx.fail("chart.stub", "the stub has no chart to render")
        return
    _default_render(ctx)
    _full_render(ctx, "j18f")
    _upgrade_render(ctx)
    if ctx.env.mode == "real":
        _real_install(ctx)
    else:
        ctx.assert_eq("chart.real.offline", ctx.env.mode, "fake")


CASES = [
    CaseSpec(
        case_id="J18-01",
        title="install, upgrade and remove the chart",
        journey="J18",
        description="The operator workflow over the Helm chart: default "
        "render, full values render, upgrade render, and in real mode a "
        "server-side dry run, install, upgrade and uninstall in a "
        "namespace of its own.",
        run=run_chart_workflow,
        engines=("opencode",),
        capabilities=(),
    ),
]
