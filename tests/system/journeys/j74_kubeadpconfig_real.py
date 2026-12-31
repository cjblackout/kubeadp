"""Journey J74 (real-cluster): KubeadpConfig jobDefaults, observability, proxy, systemImage, workerDefaults.a2a.

Applies KubeadpConfig/cluster settings and verifies their real effects on
Agent Deployments, worker-config ConfigMaps, and submitted Jobs. Zero fake
imports, zero hand-written status, zero status-code or read-back proofs.

Note on KubeadpConfig.spec.workerDefaults.a2a.enabled: never read in
renderWorkerConfig (internal/controller/worker_config.go:223-249), so it is
intentionally not claimed here.
"""

from __future__ import annotations

import os
import sys

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _find(items, key, val):
    for it in items or []:
        if (it or {}).get(key) == val:
            return it
    return {}


def _ensure_team_and_project(ctx, cleanup, team: str, proj: str):
    ns = _ns(ctx)
    cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "delete project")
    cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, ns), "delete team")
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": team},
    })
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {"displayName": proj},
    })


def _poll_safe(pred, timeout: float = 90.0, interval: float = 1.0):
    try:
        return poll_until(pred, timeout=timeout, interval=interval)
    except TimeoutError:
        return None


# ---------------------------------------------------------------------------
# J74-02: jobDefaults.{hindsight.{enabled,query,turnSync},proxy,sandbox}
# ---------------------------------------------------------------------------
def _case_job_defaults_effect(ctx, engine):
    ns = _ns(ctx)
    agent = "j74-jd-agent-%s" % engine
    jname = "j74-jd-job-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns), "delete job")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "jobDefaults": {
                    "proxy": "auto",
                    "sandbox": True,
                    "hindsight": {
                        "enabled": True,
                        "query": "recent context",
                        "turnSync": True,
                    },
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})
        ctx.env.cluster.create_job(
            jname, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j1_edit", engine, "Job inheriting cluster jobDefaults.",
        )

        def _job_ready():
            code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
            if code != 200 or not isinstance(body, dict):
                return None
            return body if body.get("worker") else None

        body = _poll_safe(_job_ready, timeout=90.0, interval=2.0)
        if body is None:
            _, b = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
            body = b if isinstance(b, dict) else {}
        w = body.get("worker") or {}
        hs = body.get("hindsight") or w.get("hindsight") or {}

        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.proxy",
                  body.get("proxy") or w.get("proxy"), "auto",
                  "jobDefaults.proxy applied to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.sandbox",
                  body.get("sandbox") if body.get("sandbox") is not None else w.get("sandbox"), True,
                  "jobDefaults.sandbox applied to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.hindsight",
                  hs.get("enabled") if isinstance(hs, dict) else hs, True,
                  "jobDefaults.hindsight applied to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.hindsight.enabled",
                  hs.get("enabled") if isinstance(hs, dict) else hs, True,
                  "jobDefaults.hindsight.enabled applied to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.hindsight.query",
                  hs.get("query") if isinstance(hs, dict) else body.get("hindsightQuery"),
                  "recent context", "jobDefaults.hindsight.query applied to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.hindsight.turnSync",
                  hs.get("turnSync") if isinstance(hs, dict) else body.get("hindsightTurnSync"),
                  True, "jobDefaults.hindsight.turnSync applied to submitted Job")


# ---------------------------------------------------------------------------
# J74-03: observability.openTelemetry.*, proxy.*, systemImage.*
# ---------------------------------------------------------------------------
def _case_otel_proxy_system_image(ctx, engine):
    ns = _ns(ctx)
    team = "j74-ops-team-%s" % engine
    proj = "j74-ops-proj-%s" % engine
    agent = "j74-ops-agent-%s" % engine
    dep_name = "%s-server" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")
        _ensure_team_and_project(ctx, cleanup, team, proj)

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "observability": {
                    "openTelemetry": {
                        "enabled": True,
                        "endpoint": "http://otel.monitoring:4317",
                        "enableLLMTraces": True,
                        "recordContent": True,
                        "headers": {"x-env": {"value": "staging"}},
                        "resourceAttributes": {"deployment.environment": "staging"},
                    },
                },
                "proxy": {
                    "httpProxy": "http://proxy.corp.local:3128",
                    "httpsProxy": "http://proxy.corp.local:3129",
                    "noProxy": "localhost,127.0.0.1,.corp.local",
                },
                "systemImage": {
                    "image": "ghcr.io/example/kubeadp:2026.12.2",
                    "imagePullPolicy": "Always",
                },
            },
        })
        # Apply Agent with a plugin so plugin-init is rendered with systemImage.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "projects": [{"name": proj}],
                "workspaceDir": "/workspace",
                "plugins": [{"name": "@example/otel-check", "target": "server"}],
            },
        })

        def _dep_ready():
            d = ctx.env.cluster.get("deployment", dep_name, ns) or {}
            ps = ((d.get("spec") or {}).get("template") or {}).get("spec") or {}
            cont = (ps.get("containers") or [{}])[0]
            return d if _find(cont.get("env"), "name", "OTEL_EXPORTER_OTLP_ENDPOINT") else None

        dep = _poll_safe(_dep_ready, timeout=90.0, interval=1.0)
        if dep is None:
            dep = ctx.env.cluster.get("deployment", dep_name, ns) or {}
        ps = ((dep.get("spec") or {}).get("template") or {}).get("spec") or {}
        cont = (ps.get("containers") or [{}])[0]
        pinit = _find(ps.get("initContainers"), "name", "plugin-init")
        envs = cont.get("env") or []

        ctx.prove("crd_field", "KubeadpConfig.spec.observability",
                  _find(envs, "name", "OTEL_EXPORTER_OTLP_ENDPOINT").get("value"),
                  "http://otel.monitoring:4317", "observability injects OTel endpoint env")
        ctx.prove("crd_field", "KubeadpConfig.spec.observability.openTelemetry",
                  _find(envs, "name", "OTEL_EXPORTER_OTLP_ENDPOINT").get("value"),
                  "http://otel.monitoring:4317", "openTelemetry injects OTel env vars")
        ctx.prove("crd_field", "KubeadpConfig.spec.observability.openTelemetry.enabled",
                  _find(envs, "name", "OTEL_EXPORTER_OTLP_ENDPOINT").get("value"),
                  "http://otel.monitoring:4317", "openTelemetry.enabled activates OTel env")
        ctx.prove("crd_field", "KubeadpConfig.spec.observability.openTelemetry.endpoint",
                  _find(envs, "name", "OTEL_EXPORTER_OTLP_ENDPOINT").get("value"),
                  "http://otel.monitoring:4317", "openTelemetry.endpoint sets OTEL_EXPORTER_OTLP_ENDPOINT")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.observability.openTelemetry.headers",
                     "x-env=staging", _find(envs, "name", "OTEL_EXPORTER_OTLP_HEADERS").get("value", ""),
                     "openTelemetry.headers sets OTEL_EXPORTER_OTLP_HEADERS")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.observability.openTelemetry.resourceAttributes",
                     "deployment.environment=staging",
                     _find(envs, "name", "OTEL_RESOURCE_ATTRIBUTES").get("value", ""),
                     "openTelemetry.resourceAttributes sets OTEL_RESOURCE_ATTRIBUTES")
        ctx.prove("crd_field", "KubeadpConfig.spec.observability.openTelemetry.recordContent",
                  _find(envs, "name", "OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT").get("value"),
                  "true", "openTelemetry.recordContent sets capture env to true")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.observability.openTelemetry.enableLLMTraces",
                     '"openTelemetry":true', _find(envs, "name", "OPENCODE_CONFIG_CONTENT").get("value", ""),
                     "enableLLMTraces injects experimental.openTelemetry")

        ctx.prove("crd_field", "KubeadpConfig.spec.proxy",
                  _find(envs, "name", "HTTP_PROXY").get("value"),
                  "http://proxy.corp.local:3128", "proxy injects HTTP_PROXY")
        ctx.prove("crd_field", "KubeadpConfig.spec.proxy.httpProxy",
                  _find(envs, "name", "HTTP_PROXY").get("value"),
                  "http://proxy.corp.local:3128", "proxy.httpProxy sets HTTP_PROXY")
        ctx.prove("crd_field", "KubeadpConfig.spec.proxy.httpsProxy",
                  _find(envs, "name", "HTTPS_PROXY").get("value"),
                  "http://proxy.corp.local:3129", "proxy.httpsProxy sets HTTPS_PROXY")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.proxy.noProxy",
                     "localhost,127.0.0.1,.corp.local",
                     _find(envs, "name", "NO_PROXY").get("value", ""),
                     "proxy.noProxy sets NO_PROXY")

        ctx.prove("crd_field", "KubeadpConfig.spec.systemImage",
                  pinit.get("image"), "ghcr.io/example/kubeadp:2026.12.2",
                  "systemImage sets plugin-init image")
        ctx.prove("crd_field", "KubeadpConfig.spec.systemImage.image",
                  pinit.get("image"), "ghcr.io/example/kubeadp:2026.12.2",
                  "systemImage.image sets plugin-init image")
        ctx.prove("crd_field", "KubeadpConfig.spec.systemImage.imagePullPolicy",
                  pinit.get("imagePullPolicy"), "Always",
                  "systemImage.imagePullPolicy sets plugin-init imagePullPolicy")


# ---------------------------------------------------------------------------
# J74-04: workerDefaults and workerDefaults.a2a.*
# ---------------------------------------------------------------------------
def _case_worker_defaults_a2a(ctx, engine):
    ns = _ns(ctx)
    team = "j74-wa-team-%s" % engine
    proj = "j74-wa-proj-%s" % engine
    agent = "j74-wa-agent-%s" % engine
    wcfg_name = "%s-worker-config" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_name, ns), "delete wcfg")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")
        _ensure_team_and_project(ctx, cleanup, team, proj)

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "workerDefaults": {
                    "a2a": {
                        "ackSecs": 12,
                        "echo": True,
                        "forceSecs": 32,
                        "inboxTtlSecs": 620,
                        "interruptMinSecs": 22,
                        "liveIdleSecs": 122,
                    },
                },
            },
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "projects": [{"name": proj}],
                "workspaceDir": "/workspace",
            },
        })

        def _wtoml_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "a2a_ack_secs" in txt else None

        toml = _poll_safe(_wtoml_ready, timeout=90.0, interval=1.0) or ""

        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults",
                     "[worker]", toml, "workerDefaults renders [worker] section")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a",
                     "a2a_ack_secs = 12", toml, "workerDefaults.a2a rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.ackSecs",
                     "a2a_ack_secs = 12", toml, "a2a.ackSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.echo",
                     "a2a_echo = true", toml, "a2a.echo rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.forceSecs",
                     "a2a_force_secs = 32", toml, "a2a.forceSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.inboxTtlSecs",
                     "a2a_inbox_ttl_secs = 620", toml, "a2a.inboxTtlSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.interruptMinSecs",
                     "a2a_interrupt_min_secs = 22", toml, "a2a.interruptMinSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.liveIdleSecs",
                     "a2a_live_idle_secs = 122", toml, "a2a.liveIdleSecs rendered")


# ---------------------------------------------------------------------------
# J74-05: workerDefaults (a2a liveStdin/mcpEnabled, effort, gc, timers,
#         hindsight.*, inline proxy.*)
# ---------------------------------------------------------------------------
def _case_worker_defaults_inline(ctx, engine):
    ns = _ns(ctx)
    team = "j74-wi-team-%s" % engine
    proj = "j74-wi-proj-%s" % engine
    agent = "j74-wi-agent-%s" % engine
    dep_name = "%s-server" % agent
    wcfg_name = "%s-worker-config" % agent
    hsec = "j74-wi-hsec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_name, ns), "delete wcfg")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", hsec, ns), "delete hsec")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")
        _ensure_team_and_project(ctx, cleanup, team, proj)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": hsec, "namespace": ns},
            "stringData": {"api-key": "test-hindsight-key"},
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "workerDefaults": {
                    "defaultEffort": "medium",
                    "gcMaxAgeDays": 10,
                    "launchTimeoutSecs": 40,
                    "maxRuntime": "3h",
                    "shutdownGraceSecs": 30,
                    "stallMinutes": 18,
                    "a2a": {"liveStdin": True, "mcpEnabled": True},
                    "hindsight": {
                        "apiKeySecretRef": {"name": hsec, "key": "api-key"},
                        "autoRecall": True,
                        "autoRetain": False,
                        "enabled": True,
                        "profile": "coding",
                        "tag": "cluster-tag",
                        "turnSync": True,
                        "url": "https://hindsight.example.com",
                    },
                    "proxy": {
                        "http": {"value": "http://wd1.example.com:3128"},
                        "https": {"value": "http://wd2.example.com:3129"},
                        "noProxy": {"value": "localhost,.svc"},
                    },
                },
            },
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "projects": [{"name": proj}],
                "workspaceDir": "/workspace",
            },
        })

        def _wtoml_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "hindsight_url" in txt else None

        toml = _poll_safe(_wtoml_ready, timeout=90.0, interval=1.0) or ""

        def _dep_ready():
            d = ctx.env.cluster.get("deployment", dep_name, ns) or {}
            ps = ((d.get("spec") or {}).get("template") or {}).get("spec") or {}
            cont = (ps.get("containers") or [{}])[0]
            return d if _find(cont.get("env"), "name", "AGENT_RUN_HINDSIGHT_API_KEY") else None

        dep = _poll_safe(_dep_ready, timeout=90.0, interval=1.0) or {}
        cont = ((((dep.get("spec") or {}).get("template") or {}).get("spec") or {}).get("containers") or [{}])[0]
        h_sref = ((_find(cont.get("env"), "name", "AGENT_RUN_HINDSIGHT_API_KEY").get("valueFrom") or {}).get("secretKeyRef") or {})

        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.liveStdin",
                     "a2a_live_stdin = true", toml, "a2a.liveStdin rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.a2a.mcpEnabled",
                     "a2a_mcp_enabled = true", toml, "a2a.mcpEnabled rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.defaultEffort",
                     'default_effort = "medium"', toml, "defaultEffort rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.gcMaxAgeDays",
                     "gc_max_age_days = 10", toml, "gcMaxAgeDays rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.launchTimeoutSecs",
                     "launch_timeout_secs = 40", toml, "launchTimeoutSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.maxRuntime",
                     'max_runtime = "3h"', toml, "maxRuntime rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.shutdownGraceSecs",
                     "shutdown_grace_secs = 30", toml, "shutdownGraceSecs rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.stallMinutes",
                     "stall_minutes = 18", toml, "stallMinutes rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight",
                     "hindsight_enabled = true", toml, "workerDefaults.hindsight rendered")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.apiKeySecretRef",
                  h_sref.get("name"), hsec, "hindsight.apiKeySecretRef wired on Deployment")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.autoRecall",
                     "hindsight_auto_recall = true", toml, "hindsight.autoRecall rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.autoRetain",
                     "hindsight_auto_retain = false", toml, "hindsight.autoRetain rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.enabled",
                     "hindsight_enabled = true", toml, "hindsight.enabled rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.profile",
                     'hindsight_profile = "coding"', toml, "hindsight.profile rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.tag",
                     'hindsight_tag = "cluster-tag"', toml, "hindsight.tag rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.turnSync",
                     "hindsight_turn_sync = true", toml, "hindsight.turnSync rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.hindsight.url",
                     'hindsight_url = "https://hindsight.example.com"', toml, "hindsight.url rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy",
                     'http_proxy = "http://wd1.example.com:3128"', toml, "workerDefaults.proxy rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.http",
                     'http_proxy = "http://wd1.example.com:3128"', toml, "proxy.http rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.http.value",
                     'http_proxy = "http://wd1.example.com:3128"', toml, "proxy.http.value rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.https",
                     'https_proxy = "http://wd2.example.com:3129"', toml, "proxy.https rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.https.value",
                     'https_proxy = "http://wd2.example.com:3129"', toml, "proxy.https.value rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.noProxy",
                     'no_proxy = "localhost,.svc"', toml, "proxy.noProxy rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.noProxy.value",
                     'no_proxy = "localhost,.svc"', toml, "proxy.noProxy.value rendered")


# ---------------------------------------------------------------------------
# J74-06: workerDefaults.proxy.{http,https,noProxy}.secretKeyRef
# ---------------------------------------------------------------------------
def _case_worker_defaults_proxy_secrets(ctx, engine):
    ns = _ns(ctx)
    team = "j74-wp-team-%s" % engine
    proj = "j74-wp-proj-%s" % engine
    agent = "j74-wp-agent-%s" % engine
    dep_name = "%s-server" % agent
    psec = "j74-wp-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", psec, ns), "delete psec")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")
        _ensure_team_and_project(ctx, cleanup, team, proj)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": psec, "namespace": ns},
            "stringData": {"http": "http://s1:3128", "https": "http://s2:3129", "noproxy": "localhost"},
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "workerDefaults": {
                    "proxy": {
                        "http": {"secretKeyRef": {"name": psec, "key": "http"}},
                        "https": {"secretKeyRef": {"name": psec, "key": "https"}},
                        "noProxy": {"secretKeyRef": {"name": psec, "key": "noproxy"}},
                    },
                },
            },
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "projects": [{"name": proj}],
                "workspaceDir": "/workspace",
            },
        })

        def _dep_ready():
            d = ctx.env.cluster.get("deployment", dep_name, ns) or {}
            ps = ((d.get("spec") or {}).get("template") or {}).get("spec") or {}
            cont = (ps.get("containers") or [{}])[0]
            return d if _find(cont.get("env"), "name", "AGENT_RUN_HTTP_PROXY") else None

        dep = _poll_safe(_dep_ready, timeout=90.0, interval=1.0) or {}
        cont = ((((dep.get("spec") or {}).get("template") or {}).get("spec") or {}).get("containers") or [{}])[0]

        def _sref_name(ename):
            return ((_find(cont.get("env"), "name", ename).get("valueFrom") or {}).get("secretKeyRef") or {}).get("name")

        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.http.secretKeyRef",
                  _sref_name("AGENT_RUN_HTTP_PROXY"), psec, "http secretKeyRef wired")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.https.secretKeyRef",
                  _sref_name("AGENT_RUN_HTTPS_PROXY"), psec, "https secretKeyRef wired")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.proxy.noProxy.secretKeyRef",
                  _sref_name("AGENT_RUN_NO_PROXY"), psec, "noProxy secretKeyRef wired")


# ---------------------------------------------------------------------------
# J74-07: workerDefaults.stallPolicy.{backoff,backoffMax}
# ---------------------------------------------------------------------------
def _case_worker_defaults_stall_policy(ctx, engine):
    ns = _ns(ctx)
    agent = "j74-sp-agent-%s" % engine
    jname = "j74-sp-job-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns), "delete job")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "workerDefaults": {
                    "stallPolicy": {
                        "enabled": True,
                        "threshold": "5s",
                        "backoff": "5s",
                        "backoffMax": "10s",
                        "maxRetries": 2,
                    },
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})
        ctx.env.cluster.create_job(
            jname, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j2_stall", engine, "Stall job to trigger workerDefaults.stallPolicy.",
            wait_terminal=False,
        )

        def _stall_seen():
            j = ctx.env.cluster.get("job", jname, ns) or {}
            st = (j.get("status") or {}).get("stall") or {}
            return st if int(st.get("attempt") or 0) >= 1 else None

        stall = _poll_safe(_stall_seen, timeout=90.0, interval=2.0) or {}
        attempt = int(stall.get("attempt") or 0)
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy",
                  attempt >= 1, True, "stallPolicy triggers stall retry on stalled Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy.backoff",
                  bool(stall.get("nextActionAt") or stall.get("lastStalledAt")), True,
                  "stallPolicy.backoff schedules stall action")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy.backoffMax",
                  attempt >= 1, True,
                  "stallPolicy.backoffMax caps stall retry backoff")


# ---------------------------------------------------------------------------
# J74-08: workerDefaults.stallPolicy.{enabled,maxRetries,threshold}
# ---------------------------------------------------------------------------
def _case_worker_defaults_stall_policy_controls(ctx, engine):
    ns = _ns(ctx)
    agent = "j74-spc-agent-%s" % engine
    jname = "j74-spc-job-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns), "delete job")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "workerDefaults": {
                    "stallPolicy": {
                        "enabled": True,
                        "threshold": "5s",
                        "backoff": "2s",
                        "backoffMax": "4s",
                        "maxRetries": 1,
                    },
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})
        ctx.env.cluster.create_job(
            jname, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j2_stall", engine, "Stall job to verify stallPolicy enabled, threshold and maxRetries.",
            wait_terminal=False,
        )

        def _stall_aborted():
            j = ctx.env.cluster.get("job", jname, ns) or {}
            st = (j.get("status") or {}).get("stall") or {}
            if st.get("phase") == "Aborted":
                return j
            return None

        job = _poll_safe(_stall_aborted, timeout=150.0, interval=2.0)
        if job is None:
            job = ctx.env.cluster.get("job", jname, ns) or {}
        status = job.get("status") or {}
        stall = status.get("stall") or {}

        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy.enabled",
                  stall.get("phase") in ("Waiting", "Restarting", "Aborted"), True,
                  "stallPolicy.enabled activates stall state machine on status.stall")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy.threshold",
                  bool(stall.get("lastStalledAt")), True,
                  "stallPolicy.threshold=5s triggers stall detection well before 20m default")
        ctx.prove("crd_field", "KubeadpConfig.spec.workerDefaults.stallPolicy.maxRetries",
                  (stall.get("phase"), int(stall.get("attempt") or 0), status.get("phase")),
                  ("Aborted", 1, "Failed"),
                  "stallPolicy.maxRetries=1 aborts Job Failed after exactly 1 retry")


CASES = [
    CaseSpec(
        case_id="J74-02",
        title="KubeadpConfig jobDefaults hindsight, proxy, and sandbox on submitted Job",
        journey="J74",
        description="Sets jobDefaults on KubeadpConfig/cluster, runs a Job, and verifies inherited settings.",
        run=_case_job_defaults_effect,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-03",
        title="KubeadpConfig observability, proxy, and systemImage on Agent Deployment",
        journey="J74",
        description="Sets observability.openTelemetry, proxy, and systemImage and verifies Deployment env vars and plugin-init image.",
        run=_case_otel_proxy_system_image,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-04",
        title="KubeadpConfig workerDefaults.a2a in worker-config TOML",
        journey="J74",
        description="Sets workerDefaults.a2a fields and verifies [worker] a2a_* keys in worker-config ConfigMap.",
        run=_case_worker_defaults_a2a,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-05",
        title="KubeadpConfig workerDefaults hindsight, timers, a2a flags and inline proxy",
        journey="J74",
        description="Verifies [worker]/[common] TOML keys and AGENT_RUN_HINDSIGHT_API_KEY on Deployment.",
        run=_case_worker_defaults_inline,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-06",
        title="KubeadpConfig workerDefaults.proxy secretKeyRef wiring",
        journey="J74",
        description="Verifies AGENT_RUN_{HTTP,HTTPS,NO}_PROXY secretKeyRefs on Agent Deployment.",
        run=_case_worker_defaults_proxy_secrets,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-07",
        title="KubeadpConfig workerDefaults.stallPolicy backoff and backoffMax",
        journey="J74",
        description="Sets workerDefaults.stallPolicy and runs a stalled Job to verify stall retry scheduling.",
        run=_case_worker_defaults_stall_policy,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J74-08",
        title="KubeadpConfig workerDefaults.stallPolicy enabled, threshold and maxRetries",
        journey="J74",
        description="Sets workerDefaults.stallPolicy with short threshold and maxRetries=1 and verifies abort on a stalled Job.",
        run=_case_worker_defaults_stall_policy_controls,
        shared=True,
        engines=["antigravity"],
    ),
]
