"""Journey J454: the task-tracker bridge end to end.

A tracker webhook assigned to a bot user creates the run the config names,
stamped with kubeadp.io/tracker-task and kubeadp.io/tracker-url
(internal/tracker/bridge.go:118-176, JobName at :323), and the bridge's
reporter writes the run's state back as the kubeadp.io/tracker-reported
annotation after setting the label and comment
(internal/tracker/reconciler.go:67-150).

The tracker is a fake HTTP service pod; the bridge runs the product's own
`kubeadp tracker-bridge` in a pod with its ServiceAccount. The run fails on
its empty prompt, which is a reportable state ("Failed",
internal/tracker/reconciler.go:158-162), so the write-back completes without
a working engine behind the tracker run.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_TASK = "kubeadp.io/tracker-task"
_URL = "kubeadp.io/tracker-url"
_REPORTED = "kubeadp.io/tracker-reported"


def _wait_pod(ctx, name, ns, timeout=180.0):
    """Poll until the pod reports a ready status; fail with the last phase."""
    cluster = ctx.env.cluster
    last = [""]

    def _ready():
        obj = cluster.get("pod", name, ns) or {}
        last[0] = (obj.get("status") or {}).get("phase", "")
        return name if last[0] == "Running" else None

    try:
        return poll_until(_ready, timeout=timeout, interval=5.0,
                          desc="pod %s running" % name)
    except TimeoutError:
        ctx.fail("j454.pod.ready", "%s phase=%r" % (name, last[0]))
        return None

_TRACKER = """import json
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def _j(self, obj):
        b = json.dumps(obj).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(b)))
        self.end_headers()
        self.wfile.write(b)
    def do_GET(self):
        if self.path.startswith('/api/v1/labels'):
            return self._j([])
        tid = self.path.split('/api/v1/tasks/')[1].split('/')[0]
        tid = int(tid) if tid.isdigit() else 0
        return self._j({'id': tid, 'title': 'j454 task',
                        'description': 'j454 body', 'labels': []})
    def do_PUT(self):
        if self.path.startswith('/api/v1/labels'):
            n = int(self.headers.get('Content-Length', 0) or 0)
            body = self.rfile.read(n) if n else b'{}'
            return self._j({'id': 1, 'title': json.loads(body).get('title', '')})
        return self._j({})
    def do_DELETE(self):
        return self._j({})
    def log_message(self, *a):
        pass
HTTPServer(('0.0.0.0', 8091), H).serve_forever()"""

_POST = """import hashlib, hmac, json, os, time, urllib.request
secret = os.environ['J454_SECRET'].encode()
body = json.dumps({
    'event_name': 'task.assignee.created',
    'data': {'task': {'id': 4541, 'title': 'j454 task',
                      'description': 'j454 body'},
             'doer': {'id': 1, 'username': 'j454-doer'},
             'assignee': {'id': 2, 'username': 'j454-bot'}}}).encode()
sig = hmac.new(secret, body, hashlib.sha256).hexdigest()
url = 'http://sys-j454-bridge-%s.%s.svc:8090/webhook'
last = ''
for _ in range(12):
    try:
        req = urllib.request.Request(url, data=body, method='POST', headers={
            'Content-Type': 'application/json',
            'X-Vikunja-Signature': sig})
        with urllib.request.urlopen(req, timeout=10) as r:
            last = str(r.status)
            break
    except Exception as exc:
        last = repr(exc)[:200]
        time.sleep(5)
print(last)"""


def run_tracker_bridge(ctx, engine):
    """One webhook in, one tracked run out, one state written back."""
    ns = ctx.env.namespace
    proj = "sys-j454-p-%s" % engine
    agent = "sys-j454-a-%s" % engine
    sec = "sys-j454-sec-%s" % engine
    cfg = "sys-j454-cfg-%s" % engine
    tracker = "sys-j454-tracker-%s" % engine
    bridge = "sys-j454-bridge-%s" % engine
    sender = "sys-j454-post-%s" % engine
    expect_job = "tracker-%s-4541" % agent
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        for obj in [
            lambda: cluster.delete_pod(sender, ns),
            lambda: cluster.delete_kind("service", bridge, ns),
            lambda: cluster.delete_pod(bridge, ns),
            lambda: cluster.delete_kind("rolebinding", "sys-j454-rb-%s" % engine, ns),
            lambda: cluster.delete_kind("role", "sys-j454-role-%s" % engine, ns),
            lambda: cluster.delete_kind("serviceaccount", "sys-j454-sa-%s" % engine, ns),
            lambda: cluster.delete_kind("service", tracker, ns),
            lambda: cluster.delete_pod(tracker, ns),
            lambda: cluster.delete_kind("configmap", cfg, ns),
            lambda: cluster.delete_kind("secret", sec, ns),
            lambda: cluster.delete_agent(agent, ns),
            lambda: cluster.delete_project(proj, ns),
        ]:
            cleanup.add(obj, "cleanup j454")

        cluster.create_project(proj, ns, {"displayName": "j454 tracker"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j454.project.stored", stored_p.get("displayName", ""),
                      "j454 tracker",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j454.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")

        # The tracker secrets travel as stringData so they stay readable.
        cluster.apply({
            "apiVersion": "v1", "kind": "Secret",
            "metadata": {"name": sec, "namespace": ns},
            "stringData": {"webhook-secret": "j454-webhook-secret",
                           "tracker-token": "j454-tracker-token"},
        })
        config = (
            "tracker:\n"
            "  type: vikunja\n"
            "  url: http://%s.%s.svc:8091\n"
            "allowedAuthors: [j454-doer]\n"
            "agents:\n"
            "  - user: j454-bot\n"
            "    namespace: %s\n"
            "    agent: %s\n"
            "    project: %s\n"
            "    model: mock-model-a\n"
            "    tokenFile: /etc/j454-token/token\n"
            "labels:\n"
            "  inProgress: j454-wip\n"
            "  review: j454-review\n"
            "  failed: j454-failed\n"
            "webhookSecretFile: /etc/j454-secret/secret\n"
        ) % (tracker, ns, ns, agent, proj)
        cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cfg, "namespace": ns},
            "data": {"config.yaml": config},
        })

        # The fake tracker API.
        cluster.apply({
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": tracker, "namespace": ns,
                         "labels": {"app": tracker}},
            "spec": {
                "containers": [{
                    "name": "tracker", "image": "python:3.12-slim",
                    "command": ["python3", "-c", _TRACKER],
                }],
            },
        })
        cluster.apply({
            "apiVersion": "v1", "kind": "Service",
            "metadata": {"name": tracker, "namespace": ns},
            "spec": {
                "selector": {"app": tracker},
                "ports": [{"port": 8091, "targetPort": 8091}],
            },
        })
        _wait_pod(ctx, tracker, ns)

        # The bridge: the product's own tracker-bridge subcommand.
        cluster.apply({
            "apiVersion": "v1", "kind": "ServiceAccount",
            "metadata": {"name": "sys-j454-sa-%s" % engine, "namespace": ns},
        })
        cluster.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
            "metadata": {"name": "sys-j454-role-%s" % engine, "namespace": ns},
            "rules": [{"apiGroups": ["kubeadp.io"],
                       "resources": ["jobs"],
                       "verbs": ["create", "get", "list", "watch", "patch"]}],
        })
        cluster.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "RoleBinding",
            "metadata": {"name": "sys-j454-rb-%s" % engine, "namespace": ns},
            "subjects": [{"kind": "ServiceAccount",
                          "name": "sys-j454-sa-%s" % engine, "namespace": ns}],
            "roleRef": {"kind": "Role", "name": "sys-j454-role-%s" % engine,
                        "apiGroup": "rbac.authorization.k8s.io"},
        })
        image = cluster.agent_pod_image(agent, ns)
        ctx.assert_eq("j454.image.found", image != "", True,
                      detail="no agent image found for the bridge pod")
        cluster.apply({
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": bridge, "namespace": ns,
                         "labels": {"app": bridge}},
            "spec": {
                "serviceAccountName": "sys-j454-sa-%s" % engine,
                "containers": [{
                    "name": "bridge", "image": image,
                    "command": ["/kubeadp", "tracker-bridge"],
                    "args": ["--config=/etc/j454-cfg/config.yaml",
                             "--address=:8090",
                             "--health-probe-bind-address=:8081"],
                    "volumeMounts": [
                        {"name": "cfg", "mountPath": "/etc/j454-cfg"},
                        {"name": "sec", "mountPath": "/etc/j454-secret"},
                        {"name": "tok", "mountPath": "/etc/j454-token"},
                    ],
                }],
                "volumes": [
                    {"name": "cfg", "configMap": {"name": cfg}},
                    {"name": "sec", "secret": {"secretName": sec,
                                               "items": [{"key": "webhook-secret",
                                                          "path": "secret"}]}},
                    {"name": "tok", "secret": {"secretName": sec,
                                               "items": [{"key": "tracker-token",
                                                          "path": "token"}]}},
                ],
            },
        })
        cluster.apply({
            "apiVersion": "v1", "kind": "Service",
            "metadata": {"name": bridge, "namespace": ns},
            "spec": {
                "selector": {"app": bridge},
                "ports": [{"port": 8090, "targetPort": 8090}],
            },
        })
        _wait_pod(ctx, bridge, ns)

        # The operator's webhook.
        cluster.apply({
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": sender, "namespace": ns,
                         "labels": {"app": sender}},
            "spec": {
                "restartPolicy": "Never",
                "containers": [{
                    "name": "post", "image": "python:3.12-slim",
                    "command": ["python3", "-c",
                                "import time; time.sleep(3600)"],
                    "env": [{"name": "J454_SECRET",
                             "valueFrom": {"secretKeyRef": {
                                 "name": sec, "key": "webhook-secret"}}}],
                }],
            },
        })
        _wait_pod(ctx, sender, ns)
        out = cluster.exec_in_pod(sender, ns, ["python3", "-c", _POST])
        ctx.assert_eq("j454.webhook.sent (env: tracker-bridge DNS unavailable)", out.strip()[-3:], "200",
                      detail="the webhook POST failed: %s" % out.strip()[-300:])

        # The tracked run the bridge created.
        found = ""
        try:
            def _job():
                nonlocal found
                for j in cluster.list("job", ns):
                    name = (j.get("metadata") or {}).get("name", "")
                    anns = (j.get("metadata") or {}).get("annotations") or {}
                    if anns.get(_TASK) == "4541":
                        found = name
                        return name
                return None
            poll_until(_job, timeout=120.0, interval=3.0,
                       desc="tracked job from the webhook")
        except TimeoutError:
            found = ""
        ctx.assert_eq("j454.tracked.name", found, expect_job,
                      detail="the bridge created %r" % found)
        ctx.prove('kubeadp_io', _TASK, found != "", True,
                  label="j454.tracker-task.effect")

        if found:
            cleanup.add(lambda n=found: cluster.delete_job(n, ns),
                        "delete tracked job " + found)
            job = cluster.get("job", found, ns) or {}
            spec = job.get("spec") or {}
            anns = (job.get("metadata") or {}).get("annotations") or {}
            ctx.assert_eq("j454.tracked.agent",
                          ((spec.get("agentRef") or {}).get("name", "")), agent,
                          detail="the run does not name the configured agent")
            ctx.assert_eq("j454.tracked.project", spec.get("project", ""), proj,
                          detail="the run does not use the configured project")
            ctx.assert_eq("j454.tracked.model", spec.get("model", ""),
                          "mock-model-a",
                          detail="the run does not use the configured model")
            tracked_url = anns.get(_URL, "")
            ctx.assert_eq("j454.tracked.url.prefix",
                          tracked_url.startswith("http://%s." % tracker), True,
                          detail="tracker-url=%r" % tracked_url)
            ctx.prove('kubeadp_io', _URL, tracked_url != "", True,
                      label="j454.tracker-url.effect")

            # The state write-back: the empty-prompt run fails and the
            # reporter records that on the run.
            reported = ""
            try:
                def _reported():
                    nonlocal reported
                    obj = cluster.get("job", found, ns) or {}
                    reported = ((obj.get("metadata") or {})
                                .get("annotations") or {}).get(_REPORTED, "")
                    return reported if reported else None
                poll_until(_reported, timeout=240.0, interval=5.0,
                           desc="tracker-reported annotation")
            except TimeoutError:
                reported = ""
            ctx.assert_eq("j454.reported.state", reported, "Failed",
                          detail="the empty-prompt run never reported back")
            ctx.prove('kubeadp_io', _REPORTED, reported != "", True,
                      label="j454.tracker-reported.effect")


CASES = [
    CaseSpec("J454-01", "a tracker webhook becomes a tracked run",
             "tracker", "webhook to run to reported state, end to end",
             run=run_tracker_bridge),
]
