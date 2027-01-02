# Copyright Contributors to the kubeadp project
"""J614 - the grouped live-field sweep: one case per object and effect.

The live area's field rows (model/rows/live.py) are proven WITHOUT the whole
planner, so that the cluster answers today: the rows are grouped by the object
they live on and the effect their change has, and every group is ONE case.

A case
  creates the objects of its group (the anchor at its base spec, plus the
  project and agent that carry the anchor's effect),
  changes ALL the fields of the group to their first value in ONE apply,
  waits once for the effect (the agent pod for a restart, one more run for a
  next run, the object for a now - no fixed sleep: it returns the moment the
  probes see the effect),
  then asks every probe of the group (each field is named by its point),
  repeats with the second value,
  and finally proves the way back: a removed field is gone at its place.

One case id per object and effect; the report names each field (its point is
the label of its crd_field proof).
"""
from __future__ import annotations

import sys
import time
from pathlib import Path

from lib.cleanup import CleanupStack

from framework import CaseError, CaseSpec

_mp = str(Path(__file__).resolve().parents[1] / "model")
if _mp not in sys.path:
    sys.path.insert(0, _mp)
import contract as c  # noqa: E402
from rows import support  # noqa: E402

_MODEL = "mock-model-a"
_TEAM = "journeys"
_LIVE_KINDS = ("Agent", "AgentTemplate", "KubeadpConfig", "Project",
               "Team", "Job", "A2APolicy", "AgentSession", "CronJob")
_CLEAR_GONE = ("live_env", "live_deployment", "live_mount", "live_config_file",
               "live_configmap", "live_secret")


def _c():
    c.load()
    return c


# The certificate a caBundle value's reference ConfigMap carries: the probe
# reads it back from the pod and compares it to the one shared, openssl-
# readable constant, so a no-op product (which leaves the pod file empty)
# cannot match. The same constant the live_ca_bundle probe compares against
# (support.CA_CERT), not a private copy.
CA_CERT = support.CA_CERT


def _url(w, kind):
    """The REST path of a kind; the cluster-scoped ones carry no namespace
    (the KubeadpConfig lives under its one fixed name, `cluster`)."""
    if kind == "KubeadpConfig":
        return "/api/v1/kubeadpconfigs/cluster"
    return w.url(kind)


def _reference_objects(ctx, kind, ns, rows):
    """Before the sweep: make the objects the group's values refer to (the
    ConfigMap a caBundle names, the Secret a credential names), so a value
    naming an existing object tests the field - a value naming nothing would
    test the refusal, which j615 covers. One table by the kind of object
    named."""
    cl = ctx.env.cluster
    seen = set()

    def make(kind_of, name):
        if kind_of in seen:
            return
        seen.add(kind_of)
        if kind_of == "ConfigMap":
            cl.apply({"apiVersion": "v1", "kind": "ConfigMap",
                      "metadata": {"name": name, "namespace": ns},
                      "data": {"ca-bundle.crt": CA_CERT, "config.json": "{}"}})
        elif kind_of == "Secret":
            cl.apply({"apiVersion": "v1", "kind": "Secret",
                      "metadata": {"name": name, "namespace": ns},
                      "type": "Opaque",
                      "data": {"token": "dGVzdC10b2tlbg==", "k": "a2V5"}})

    def refs(value):
        if isinstance(value, dict):
            for k, v in value.items():
                if k == "configMapRef" and isinstance(v, dict) and v.get("name"):
                    make("ConfigMap", v["name"])
                elif k == "secretRef" and isinstance(v, dict) and v.get("name"):
                    make("Secret", v["name"])
                else:
                    refs(v)
        elif isinstance(value, list):
            for v in value:
                refs(v)

    for r in rows:
        for value in r.good:
            refs(value)


_EXTRA_LIVE_POINTS = frozenset((
    "AgentSession.spec.displayName",
    "Team.spec.displayName",
    "Team.spec.a2a.enabled",
    "A2APolicy.spec.rules",
))


def _live_rows(c):
    """The live area's field rows: the with-place generated rows of the
    area's kinds plus the hand-written now-effect rows for AgentSession,
    Team and A2APolicy."""
    return [r for r in c.ROWS.values()
            if (r.probe.startswith("live_") or r.point in _EXTRA_LIVE_POINTS)
            and r.kind in _LIVE_KINDS]


def _conflicts(path_a, path_b):
    for left, right in _EXCLUSIVE_PAIRS:
        if (left in path_a and right in path_b) or (right in path_a and left in path_b):
            return True
    return False


def _named_group(row):
    """Assign each row to a small compatible group label (at most 12 fields),
    never placing mutually exclusive alternatives (configMapRef vs secretRef,
    config vs configRef) in the same group."""
    rel = row.path[len("spec."):] if row.path.startswith("spec.") else row.path
    if rel.startswith("caBundle.configMapRef"):
        return "cabundle-cm"
    if rel.startswith("caBundle.secretRef"):
        return "cabundle-sec"
    if rel.startswith("configRef.configMapRef"):
        return "configref-cm"
    if rel.startswith("configRef.secretRef"):
        return "configref-sec"
    if rel.startswith("persistence"):
        return "persistence"
    if rel == "port":
        return "port"
    if rel == "workspaceDir":
        return "workspace"
    if rel.startswith("podSpec."):
        return "podspec"
    if rel.startswith("orchestrator.supervisor"):
        return "supervisor"
    if rel.startswith("proxy"):
        return "proxy"
    if rel.startswith("credentials"):
        return "credentials"
    return rel.split(".", 1)[0].rstrip("[]")


def _groups(c):
    """Partition live rows into compatible groups of at most _MAX_GROUP_SIZE."""
    buckets = {}
    for r in _live_rows(c):
        gname = _named_group(r)
        buckets.setdefault((r.kind, r.effect, gname), []).append(r)
    out = {}
    for (kind, effect, gname), rows in sorted(buckets.items()):
        rows = sorted(rows, key=lambda x: x.path)
        chunks = []
        for r in rows:
            placed = False
            for ch in chunks:
                if len(ch) < _MAX_GROUP_SIZE and not any(_conflicts(r.path, x.path) for x in ch):
                    ch.append(r)
                    placed = True
                    break
            if not placed:
                chunks.append([r])
        if len(chunks) == 1:
            out[(kind, effect, gname)] = chunks[0]
        else:
            for i, ch in enumerate(chunks, 1):
                out[(kind, effect, "%s-%d" % (gname, i))] = ch
    return out


def _place_value(spec, path, value):
    """Set value at a dotted path in a spec. A `[]` part descends into the
    first element of a list; a `[]` at the end names the list itself (the
    row's value is the list's element value)."""
    node = spec
    parts = [p for p in path.split(".") if p]
    for i, part in enumerate(parts):
        last = i == len(parts) - 1
        arr = part.endswith("[]")
        name = part[:-2] if arr else part
        if last:
            node[name] = value
            return
        if arr:
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                node[name] = [{}]
            node = node[name][0]
        else:
            if not isinstance(node.get(name), dict):
                node[name] = {}
            node = node[name]


_MAX_GROUP_SIZE = 12

# Hand-crafted valid pairs (value 0, value 1) that exist on the cluster or are
# created by _reference_objects. No generated nonsense ("one", port 2, /a).
_VALID_PAIRS = {
    "port": (8002, 8012),
    "workspaceDir": ("/workspace", "/workspace-alt"),
    "hosts": (["jobs"], ["jobs", "sessions"]),
    "hosts[]": (["jobs"], ["jobs", "sessions"]),
    "proxy.http": ("http://proxy-a.invalid:3128", "http://proxy-b.invalid:3128"),
    "proxy.https": ("http://proxy-a.invalid:3128", "http://proxy-b.invalid:3128"),
    "proxy.noProxy": ("localhost,127.0.0.1", "localhost,127.0.0.1,.svc"),
    "podSpec.runtimeClassName": ("gvisor", "crun"),
    "podSpec.resources": (
        {"requests": {"cpu": "50m", "memory": "128Mi"}},
        {"requests": {"cpu": "100m", "memory": "256Mi"}},
    ),
    "podSpec.securityContext": (
        {"runAsUser": 1000, "runAsGroup": 1000},
        {"runAsUser": 1000, "runAsGroup": 2000},
    ),
    "persistence.sessions.size": ("1Gi", "2Gi"),
    "persistence.workspace.size": ("1Gi", "2Gi"),
    "caBundle.configMapRef": (
        {"name": "j614-ca-a", "key": "ca-bundle.crt"},
        {"name": "j614-ca-b", "key": "ca-bundle.crt"},
    ),
    "caBundle.configMapRef.name": ("j614-ca-a", "j614-ca-b"),
    "caBundle.configMapRef.key": ("ca-bundle.crt", "ca-bundle.crt"),
    "caBundle.secretRef": (
        {"name": "j614-ca-sec-a", "key": "ca-bundle.crt"},
        {"name": "j614-ca-sec-b", "key": "ca-bundle.crt"},
    ),
    "caBundle.secretRef.name": ("j614-ca-sec-a", "j614-ca-sec-b"),
    "caBundle.secretRef.key": ("ca-bundle.crt", "ca-bundle.crt"),
    "configRef.configMapRef": (
        {"name": "j614-cfg-a", "key": "config.json"},
        {"name": "j614-cfg-b", "key": "config.json"},
    ),
    "configRef.configMapRef.name": ("j614-cfg-a", "j614-cfg-b"),
    "configRef.configMapRef.key": ("config.json", "config.json"),
    "configRef.secretRef": (
        {"name": "j614-cfg-sec-a", "key": "config.json"},
        {"name": "j614-cfg-sec-b", "key": "config.json"},
    ),
    "configRef.secretRef.name": ("j614-cfg-sec-a", "j614-cfg-sec-b"),
    "configRef.secretRef.key": ("config.json", "config.json"),
    "credentials": (
        [{"name": "j614-cred-a", "secretRef": {"name": "j614-sec-a", "key": "token"}}],
        [{"name": "j614-cred-b", "secretRef": {"name": "j614-sec-b", "key": "token"}}],
    ),
    "orchestrator.supervisor.heartbeatIntervalSecs": (10, 15),
    "orchestrator.supervisor.staleHeartbeatSecs": (30, 45),
    "orchestrator.supervisor.shutdownGraceSecs": (15, 30),
    "orchestrator.supervisor.defaultSandbox": (True, False),
    "engineTerms.dataSharing": (False, True),
    "model": ("mock-model-a", "mock-model-b"),
    "effort": ("low", "high"),
    "addDirs": (["/tmp"], ["/var/tmp"]),
    "actionRequests": (
        [{"id": "j614-msg-1", "type": "message", "by": "j614", "prompt": "j614 note 1"}],
        [{"id": "j614-msg-2", "type": "message", "by": "j614", "prompt": "j614 note 2"}],
    ),
}

# Mutually exclusive path fragments: never place both sides in one group.
_EXCLUSIVE_PAIRS = (
    ("caBundle.configMapRef", "caBundle.secretRef"),
    ("configRef.configMapRef", "configRef.secretRef"),
    ("spec.config", "spec.configRef"),
)


def _pair_for(row, index):
    rel = row.path[len("spec."):] if row.path.startswith("spec.") else row.path
    if rel in _VALID_PAIRS:
        return _VALID_PAIRS[rel][index]
    return row.good[index]


def _deep_merge(dst, src):
    """Merge dict/list src into dst in place without overwriting unrelated keys."""
    if isinstance(dst, dict) and isinstance(src, dict):
        for k, v in src.items():
            if k in dst and isinstance(dst[k], (dict, list)) and isinstance(v, type(dst[k])):
                _deep_merge(dst[k], v)
            else:
                dst[k] = v
        return dst
    if isinstance(dst, list) and isinstance(src, list) and dst and src:
        if isinstance(dst[0], dict) and isinstance(src[0], dict):
            _deep_merge(dst[0], src[0])
            return dst
    return src


def _is_wrapped_list_value(rel, value):
    """live_values.py returns a full parent list `[item]` for child rows like
    `credentials[].name` or `plugins[].target`. Detect that so we merge into
    the parent list instead of nesting a list inside the child field."""
    if not isinstance(value, list) or not value or not isinstance(value[0], dict):
        return False
    parts = [p for p in rel.split(".") if p]
    if len(parts) < 2:
        return False
    last_key = parts[-1].rstrip("[]")
    # A genuine list-valued child would not carry the parent item's required keys
    # alongside or without a scalar at last_key.
    return "[]" in rel[:-len(parts[-1])] and not parts[-1].endswith("[]")


def _extract_item_at(rel, value):
    """Unwrap a live_values.py whole-item list into the scalar/object at `rel`."""
    parts = [p for p in rel.split(".") if p]
    cur = value
    for p in parts:
        arr = p.endswith("[]")
        name = p[:-2] if arr else p
        if isinstance(cur, list) and cur:
            cur = cur[0]
        if isinstance(cur, dict) and name in cur:
            cur = cur[name]
        else:
            break
    if isinstance(cur, list) and len(cur) == 1 and isinstance(cur[0], dict):
        return cur[0]
    return cur


def _merge_spec(base, patch):
    """Return a deep copy of base merged with patch (preserving nested required
    fields such as CronJob jobTemplate.spec.{agentRef,project,model})."""
    import copy
    out = copy.deepcopy(base)
    return _deep_merge(out, copy.deepcopy(patch))


def _unwrap_lv(obj):
    """Recursively unwrap live_values.py single-element parent-list wrappers
    so scalars and string lists match the CRD schema."""
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if isinstance(v, list) and v and isinstance(v[0], dict) and k in v[0]:
                out[k] = _unwrap_lv(v[0][k])
            else:
                out[k] = _unwrap_lv(v)
        return out
    if isinstance(obj, list):
        return [_unwrap_lv(x) for x in obj]
    return obj


def _group_spec(rows, index):
    """The one apply for a group: every field of the group at its index-th
    valid value, merged under spec. Wrapped list-item values from live_values
    are merged into the parent list so child fields are never nested twice."""
    spec = {}
    for r in rows:
        rel = r.path[len("spec."):] if r.path.startswith("spec.") else r.path
        val = _pair_for(r, index)
        if _is_wrapped_list_value(rel, val):
            parts = [p for p in rel.split(".") if p]
            # Find the first list segment (e.g. `jobTemplate.spec.skills` -> `spec["jobTemplate"]["spec"]["skills"]`).
            node = spec
            for p in parts:
                arr = p.endswith("[]")
                name = p[:-2] if arr else p
                if arr:
                    target = node.setdefault(name, [{}])
                    _deep_merge(target, _unwrap_lv(val))
                    break
                if not isinstance(node.get(name), dict):
                    node[name] = {}
                node = node[name]
        else:
            _place_value(spec, rel, _unwrap_lv(val))
    # Apply minimal paired/required companion fields required by CRD CEL rules.
    if isinstance(spec.get("configRef"), dict):
        cr = spec["configRef"]
        if isinstance(cr.get("configMapRef"), dict) and not cr["configMapRef"].get("name"):
            cr["configMapRef"]["name"] = "j614-cfg-a" if index == 0 else "j614-cfg-b"
        if isinstance(cr.get("secretRef"), dict) and not cr["secretRef"].get("name"):
            cr["secretRef"]["name"] = "j614-cfg-sec-a" if index == 0 else "j614-cfg-sec-b"
    if isinstance(spec.get("quota"), dict):
        q = spec["quota"]
        if ("maxJobStarts" in q) != ("windowSeconds" in q):
            q.setdefault("maxJobStarts", 2 if index == 0 else 4)
            q.setdefault("windowSeconds", 60 if index == 0 else 120)
    for holder in (spec.get("worker"), spec.get("workerDefaults")):
        if isinstance(holder, dict) and isinstance(holder.get("proxy"), dict):
            wp = holder["proxy"]
            for k in ("http", "https", "noProxy"):
                if k in wp:
                    wp[k] = {"value": "localhost,127.0.0.1" if k == "noProxy" else "http://proxy-a.invalid:3128"}
    if isinstance(spec.get("repo"), dict) and not spec["repo"].get("url"):
        spec["repo"]["url"] = "https://git.example/mock/repo-a.git"
    if isinstance(spec.get("access"), list):
        spec["access"] = {"roles": spec["access"]}
    if "grants" in spec and rows and rows[0].kind == "AgentSession":
        spec.setdefault("sandbox", True)
    for es in (spec.get("externalSecrets") or []):
        if isinstance(es, dict):
            es.setdefault("name", "j614-es")
            es.setdefault("storeRef", {"name": "j614-store", "kind": "ClusterSecretStore"})
            if isinstance(es.get("dataFrom"), list):
                es["dataFrom"] = [{"key": d.get("key") or "one"} for d in es["dataFrom"] if isinstance(d, dict)]
            if isinstance(es.get("data"), list):
                for d in es["data"]:
                    if isinstance(d, dict):
                        d.setdefault("secretKey", "tok")
                        d.setdefault("key", "tok")
    # Strip invalid nested type wrappers inside list items produced by live_values.
    for container in (spec, (spec.get("jobTemplate") or {}).get("spec") or {}):
        if isinstance(container.get("fromPatch"), dict):
            fp = container["fromPatch"]
            if bool(fp.get("configMapKeyRef")) == bool(fp.get("text")):
                container["fromPatch"] = {"text": "diff --git a/x b/x\n"}
        for sk in (container.get("skills") or []):
            if isinstance(sk, dict):
                if not isinstance(sk.get("git"), dict):
                    sk["git"] = {"repository": "https://git.example/mock/repo-a.git"}
                elif not sk["git"].get("repository"):
                    sk["git"]["repository"] = "https://git.example/mock/repo-a.git"
        for ctx_item in (container.get("contexts") or []):
            if isinstance(ctx_item, dict):
                ctx_item.setdefault("name", "ctx-0")
                if isinstance(ctx_item.get("url"), dict) and not ctx_item["url"].get("source"):
                    ctx_item["url"]["source"] = "https://git.example/mock/repo-a/raw/main/README.md"
                if isinstance(ctx_item.get("git"), dict) and not ctx_item["git"].get("repository"):
                    ctx_item["git"]["repository"] = "https://git.example/mock/repo-a.git"
                if isinstance(ctx_item.get("skill"), dict):
                    names = ctx_item["skill"].get("names")
                    if isinstance(names, list):
                        ctx_item["skill"]["names"] = [x for x in names if isinstance(x, str)]
        for sk in (container.get("skills") or []):
            if isinstance(sk, dict) and isinstance(sk.get("git"), dict):
                names = sk["git"].get("names")
                if isinstance(names, list):
                    sk["git"]["names"] = [x for x in names if isinstance(x, str)]
        for ms in (container.get("mcpServers") or []):
            if isinstance(ms, dict) and isinstance(ms.get("args"), list):
                ms["args"] = [x for x in ms["args"] if isinstance(x, str)]
        for ar in (container.get("actionRequests") or []):
            if isinstance(ar, dict):
                ar.setdefault("id", "j614-act-1")
                if ar.get("type") in (None, "", "retry"):
                    ar["type"] = "message"
                    ar.setdefault("prompt", "j614 live message")
                for lk in ("exclude", "files", "only"):
                    if isinstance(ar.get(lk), list):
                        ar[lk] = [x for x in ar[lk] if isinstance(x, str)]
        acc = container.get("access")
        if isinstance(acc, dict):
            for role in (acc.get("roles") or []):
                if isinstance(role, dict):
                    role.setdefault("kind", "Role")
                    role.setdefault("name", "j614-role")
                    if role.get("kind") == "Role":
                        role.setdefault("namespace", "ns")
            for rule in (acc.get("rules") or []):
                if isinstance(rule, dict):
                    for lk in ("apiGroups", "resources", "resourceNames", "verbs"):
                        if isinstance(rule.get(lk), list):
                            rule[lk] = [x for x in rule[lk] if isinstance(x, str)]
    return spec


def _base(kind, engine, names):
    if kind == "Agent":
        return {"engine": engine,
                "projects": [{"name": names["Project"]}],
                "teamRef": {"name": _TEAM},
                "workspaceDir": "/workspace"}
    if kind == "AgentTemplate":
        return {"workspaceDir": "/workspace"}
    if kind == "Job":
        return {"agentRef": {"name": names["Agent"]},
                "project": names["Project"],
                "model": _MODEL}
    if kind == "AgentSession":
        return {"agentRef": {"name": names["Agent"]},
                "project": names["Project"],
                "acceptTerms": True,
                "model": _MODEL}
    if kind == "CronJob":
        return {"schedule": "0 0 1 1 *",
                "suspend": False,
                "jobTemplate": {"spec": {
                    "agentRef": {"name": names["Agent"]},
                    "project": names["Project"],
                    "model": _MODEL,
                    "description": "cron live sweep",
                }}}
    if kind == "Team":
        return {"displayName": "team live sweep"}
    if kind == "A2APolicy":
        return {"rules": [{
            "name": "base", "effect": "Allow",
            "from": {"team": _TEAM},
            "to": {"team": _TEAM},
            "actions": ["send"],
        }]}
    if kind == "Project":
        return {"displayName": "live sweep"}
    return {}


def _obj(kind, name, ns, spec):
    meta = {"name": name}
    if ns is not None:  # the cluster-scoped kinds carry no namespace
        meta["namespace"] = ns
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": kind,
            "metadata": meta, "spec": spec}


def _setup(ctx, kind, engine, names, ns):
    """Create the group's objects (the anchor at its base spec, plus the
    project and agent that carry the anchor's effect). Returns the World."""
    c = _c()
    cl = ctx.env.cluster
    if kind in ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Job",
                "AgentSession", "CronJob"):
        cl.create_project(names["Project"], ns,
                          {"displayName": "live sweep"})
    if kind == "AgentTemplate":
        cl.apply(_obj("AgentTemplate", names["AgentTemplate"], ns,
                      _base("AgentTemplate", engine, names)))
    if kind == "KubeadpConfig":
        # cluster-scoped, under its one fixed name (no namespace)
        cl.apply(_obj("KubeadpConfig", names["KubeadpConfig"], None,
                      _base("KubeadpConfig", engine, names)))
    if kind == "Team":
        cl.apply(_obj("Team", names["Team"], ns,
                      _base("Team", engine, names)))
    if kind == "A2APolicy":
        cl.apply(_obj("A2APolicy", names["A2APolicy"], ns,
                      _base("A2APolicy", engine, names)))
    if kind in ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Job",
                "AgentSession", "CronJob"):
        aspec = _base("Agent", engine, names)
        if kind == "AgentTemplate":
            aspec["templateRef"] = {"name": names["AgentTemplate"]}
        if kind == "AgentSession":
            aspec["hosts"] = ["sessions"]
        cl.create_agent(names["Agent"], ns, aspec)
    if kind == "AgentSession":
        cl.apply(_obj("AgentSession", names["AgentSession"], ns,
                      _base("AgentSession", engine, names)))
    if kind == "CronJob":
        cl.apply(_obj("CronJob", names["CronJob"], ns,
                      _base("CronJob", engine, names)))
    wnames = {"Project": names["Project"]}
    if kind == "Agent":
        wnames["Agent"] = names["Agent"]
    elif kind == "AgentTemplate":
        wnames.update(Agent=names["Agent"],
                      AgentTemplate=names["AgentTemplate"])
    elif kind == "KubeadpConfig":
        wnames.update(Agent=names["Agent"],
                      KubeadpConfig=names["KubeadpConfig"])
    elif kind == "Project":
        wnames["Agent"] = names["Agent"]
    elif kind == "Job":
        wnames["Agent"] = names["Agent"]
    elif kind == "AgentSession":
        wnames.update(Agent=names["Agent"],
                      AgentSession=names["AgentSession"])
    elif kind == "CronJob":
        wnames.update(Agent=names["Agent"],
                      CronJob=names["CronJob"])
    elif kind == "Team":
        wnames["Team"] = names["Team"]
    elif kind == "A2APolicy":
        wnames["A2APolicy"] = names["A2APolicy"]
    return c.World(ctx=ctx, settings={}, names=wnames)


def _budget(effect, mode):
    if mode != "real":
        return 3.0
    if effect == "next run":
        return 180.0
    if effect == "restart":
        return 240.0
    return 60.0


_TERMINAL_PHASES = frozenset(("Completed", "Failed", "Stopped"))


def _wait_job_terminal(ctx, ns, job, fake):
    cl = ctx.env.cluster
    last_summary = [""]

    def _terminal():
        obj = cl.get("job", job, ns) or {}
        st = obj.get("status") or {}
        phase = st.get("phase") or ""
        conds = "; ".join(
            "%s=%s/%s(%s)" % (c.get("type"), c.get("status"), c.get("reason"), c.get("message", ""))
            for c in (st.get("conditions") or [])
        )
        last_summary[0] = "phase=%r conditions=[%s]" % (phase, conds)
        return phase in _TERMINAL_PHASES

    deadline = time.monotonic() + (5.0 if fake else 180.0)
    while time.monotonic() < deadline and not _terminal():
        time.sleep(0.5 if fake else 2.0)
    if not fake and not _terminal():
        return last_summary[0]
    return ""


def _all_match(w, rows, values):
    for r in rows:
        seen, wanted = c.PROBES[r.probe](w, r, values[r.point])
        if seen != wanted:
            return False
    return True


def _ask_all(w, rows, values):
    """Ask every probe of the group once. Return (proven, wrong): proven are
    the rows whose place carries the value, wrong are (point, expected, found)
    for each that does not - one wrong field does not hide the other 106, they
    are all reported."""
    proven, wrong = [], []
    for r in rows:
        try:
            seen, wanted = c.PROBES[r.probe](w, r, values[r.point])
        except Exception as e:
            wrong.append((r.point, "the probe raised %r" % (e,), ""))
            continue
        if seen == wanted:
            proven.append(r)
        else:
            wrong.append((r.point, wanted, seen))
    return proven, wrong


def _report(ctx, w, rows, values, tag):
    """Prove every field of the group at once and, if any is wrong, fail at the
    end with the complete list of them (point, expected, found)."""
    proven, wrong = _ask_all(w, rows, values)
    for r in proven:
        c.prove_row(w, r, values[r.point], live=True)
    if wrong:
        detail = "; ".join("%s: expected %r found %r" % (p, e, f)
                           for (p, e, f) in wrong)
        ctx.fail("%s: %d of %d fields wrong" % (tag, len(wrong), len(rows)),
                 detail)


def _values(rows, index):
    return {r.point: _pair_for(r, index) for r in rows}


def _repo_url(ctx=None):
    """Return a reachable repo-a git URL in real mode, placeholder offline."""
    if ctx is not None and getattr(ctx.env, "mode", "") == "real":
        from gitea import ensure_gitea  # noqa: E402
        base, _creds = ensure_gitea()
        return "%s/mock/repo-a.git" % base
    return "https://git.example/mock/repo-a.git"


def _rewrite_repo_urls(obj, repo_url):
    """Replace placeholder git.example repo-a URLs with the cluster gitea URL."""
    if isinstance(obj, dict):
        return {k: (v.replace("https://git.example/mock/repo-a", repo_url[:-4])
                    if isinstance(v, str) and "git.example/mock/repo-a" in v
                    else _rewrite_repo_urls(v, repo_url))
                for k, v in obj.items()}
    if isinstance(obj, list):
        return [_rewrite_repo_urls(x, repo_url) for x in obj]
    return obj


def _apply(ctx, w, kind, index, rows, engine, names, ns, fake):
    """One apply of the whole group at its index-th value: a PATCH of the
    anchor for the persisted objects, a fresh run for the job (whose fields
    ride on the run)."""
    patch_spec = _group_spec(rows, index)
    if not fake:
        patch_spec = _rewrite_repo_urls(patch_spec, _repo_url(ctx))
    if kind == "Job":
        job = "%s-v%d" % (names["Job"], index)
        spec = _merge_spec(_base("Job", engine, names), patch_spec)
        # Never overwrite Job.spec.agentRef or project with generic placeholder "one".
        if (spec.get("agentRef") or {}).get("name") in ("", "one"):
            spec["agentRef"] = {"name": names["Agent"]}
        if spec.get("project") in ("", "one"):
            spec["project"] = names["Project"]
        ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                   "live sweep", wait_terminal=False)
        w.names["Job"] = job
        stuck = _wait_job_terminal(ctx, ns, job, fake)
        if stuck:
            ctx.fail("%s did not reach terminal phase in 180s" % job, stuck)
    else:
        code, _h, _raw = ctx.env.rest.request(
            "PATCH", _url(w, kind), {"spec": patch_spec})
        # recorded, not asserted: the stub answers 501 for these routes, and
        # the proof is the probe (the value at its place), which the cluster
        # answers with the delivered value and the stub with absence.
        ctx.recorder.record("apply%d" % index, True, "PATCH returned %s" % code)


def _way_back(ctx, w, kind, rows, timeout, engine, names, ns, fake):
    """A removed field is gone at its place: pick a plain field of a clear
    place, remove it (a PATCH null for the anchor, a fresh job without it for
    the run), wait for the place to lose it, and prove it is gone."""
    rep = None
    for r in rows:
        if r.probe in _CLEAR_GONE and "[]" not in r.path:
            rep = r
            break
    if rep is None:
        return
    if kind == "Job":
        job = names["Job"] + "-back"
        spec = _base("Job", engine, names)
        for r in rows:
            if r.point == rep.point:
                continue
            rel = r.path[len("spec."):] if r.path.startswith("spec.") else \
                r.path
            _place_value(spec, rel, r.good[0])
        ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                   "live sweep back", wait_terminal=False)
        w.names["Job"] = job
        stuck = _wait_job_terminal(ctx, ns, job, fake)
        if stuck:
            ctx.fail("%s did not reach terminal phase in 180s" % job, stuck)
    else:
        ctx.env.rest.request("PATCH", _url(w, kind), rep.patch(None))
    deadline = time.monotonic() + timeout
    gone = False
    while time.monotonic() < deadline:
        try:
            seen, _w = c.PROBES[rep.probe](w, rep, rep.good[0])
        except Exception:
            seen = "err"
        if seen in ("", None):
            gone = True
            break
        time.sleep(0.5)
    ctx.prove("crd_field", "%s: removed" % rep.point, gone, True,
              label="the field is gone at its place")


def _restore_cluster(ctx, original, ns):
    """Put the cluster's config back the way the case found it: re-apply the
    original when there was one, delete it when the case created it."""
    cl = ctx.env.cluster
    if original:
        cl.apply(original)
    else:
        cl.delete_kind("kubeadpconfig", "cluster", ns)


def _wait_agent_ready(ctx, ns, agent, min_gen, timeout):
    """Wait until the Agent reports Ready=True at observedGeneration >= min_gen.
    Returns (ok, condition_message)."""
    cl = ctx.env.cluster
    last_msg = ""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        obj = cl.get("agent", agent, ns) or {}
        st = obj.get("status") or {}
        obs = int(st.get("observedGeneration") or 0)
        conds = st.get("conditions") or []
        ready_cond = next((x for x in conds if x.get("type") == "Ready"), {})
        if ready_cond:
            last_msg = "status=%s reason=%s message=%s observedGen=%d/%d" % (
                ready_cond.get("status"), ready_cond.get("reason"),
                ready_cond.get("message"), obs, min_gen)
        if ready_cond.get("status") == "True" and obs >= min_gen:
            return True, last_msg
        time.sleep(2.0)
    return False, last_msg or "Ready condition not observed (min_gen=%d)" % min_gen


_IMMUTABLE_REFUSAL = {
    ("Job", "spec.agentRef"): "agentRef is immutable",
    ("Job", "spec.agentRef.name"): "agentRef is immutable",
    ("Job", "spec.project"): "project is immutable",
    ("AgentSession", "spec.agentRef"): "agentRef is immutable",
    ("AgentSession", "spec.agentRef.name"): "agentRef is immutable",
    ("AgentSession", "spec.project"): "project is immutable",
}


def _check_immutable(ctx, kind, names, ns, rows):
    """For CRD immutable fields, prove the API server refuses the change."""
    cl = ctx.env.cluster
    base = _base(kind, ctx.engine, names)
    name = names[kind]
    if kind == "Job":
        name = names["Job"] + "-immut"
    cr = _obj(kind, name, ns, base)
    try:
        cl.apply(cr)
        for r in rows:
            expected_msg = _IMMUTABLE_REFUSAL.get((kind, r.path))
            if not expected_msg:
                continue
            mod = _merge_spec(base, {})
            if "agentRef" in r.path:
                mod["agentRef"] = {"name": names["Agent"] + "-other"}
            elif r.path == "spec.project":
                mod["project"] = names["Project"] + "-other"
            rc, out = cl.check(_obj(kind, name, ns, mod))
            ctx.prove("crd_field", "%s: refusal" % r.point,
                      (rc != 0) and (expected_msg in out), True,
                      "expected refusal %r (rc=%s out=%s)" % (expected_msg, rc, out[:180]))
    finally:
        if kind == "Job":
            cl.delete_job(name, ns)


def _walk(ctx, engine, kind, effect, group_name, rows):
    c = _c()
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    # Truncate group slug cleanly so Kubernetes object names stay <= 63 chars.
    slug = ("%s-%s" % (kind.lower()[:8], group_name.replace("_", "-").lower()[:16])).strip("-")
    names = {k: "j614-%s-%s" % (slug, sfx)
             for k, sfx in (("Project", "p"), ("Agent", "a"),
                            ("AgentTemplate", "t"), ("KubeadpConfig", "k"),
                            ("Job", "j"), ("AgentSession", "s"),
                            ("CronJob", "c"), ("Team", "tm"),
                            ("A2APolicy", "ap"))}
    if kind == "KubeadpConfig":
        names["KubeadpConfig"] = "cluster"  # the one fixed name on a cluster
    cluster_original = None
    if kind == "KubeadpConfig":
        try:
            cluster_original = ctx.env.cluster.get(
                "kubeadpconfig", "cluster", ns)
        except Exception:  # noqa: BLE001 - a missing config is created by the case
            cluster_original = None
    with CleanupStack() as cleanup:
        for deleter, label in (
                (lambda: _restore_cluster(ctx, cluster_original, ns),
                 "restore the cluster config"),
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-back", ns),
                 "delete way-back run"),
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-v1", ns),
                 "delete value-1 run"),
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-v0", ns),
                 "delete value-0 run"),
                (lambda: ctx.env.cluster.delete_kind(
                    "agentsession", names["AgentSession"], ns),
                 "delete session"),
                (lambda: ctx.env.cluster.delete_kind(
                    "cronjob", names["CronJob"], ns),
                 "delete cronjob"),
                (lambda: ctx.env.cluster.delete_kind(
                    "a2apolicy", names["A2APolicy"], ns),
                 "delete policy"),
                (lambda: ctx.env.cluster.delete_kind(
                    "team", names["Team"], ns),
                 "delete team"),
                (lambda: ctx.env.cluster.delete_agent(names["Agent"], ns),
                 "delete agent"),
                (lambda: ctx.env.cluster.delete_kind(
                    "agenttemplate", names["AgentTemplate"], ns),
                 "delete template"),
                (lambda: ctx.env.cluster.delete_project(names["Project"], ns),
                 "delete project")):
            cleanup.add(deleter, label)

        w = _setup(ctx, kind, engine, names, ns)
        if rows and all((kind, r.path) in _IMMUTABLE_REFUSAL for r in rows):
            _check_immutable(ctx, kind, names, ns, rows)
            ctx.summary = "%s/%s immutable refusal proven" % (kind, group_name)
            return
        _reference_objects(ctx, kind, ns, rows)
        timeout = _budget(effect, ctx.env.mode)
        for index in (0, 1):
            before_gen = 0
            if kind == "Agent" and not fake:
                cur = ctx.env.cluster.get("agent", names["Agent"], ns) or {}
                before_gen = int((cur.get("metadata") or {}).get("generation") or 0)
            _apply(ctx, w, kind, index, rows, engine, names, ns, fake)
            if kind == "Agent" and not fake:
                ok, msg = _wait_agent_ready(ctx, ns, names["Agent"], before_gen + 1, timeout)
                if not ok:
                    ctx.fail("%s %s value %d: agent not Ready" % (kind, group_name, index), msg)
                    return
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline and not \
                    _all_match(w, rows, _values(rows, index)):
                time.sleep(0.5 if fake else 2.0)
            _report(ctx, w, rows, _values(rows, index),
                    "%s %s value %d" % (kind, group_name, index))
        _way_back(ctx, w, kind, rows, timeout, engine, names, ns, fake)
        ctx.summary = ("%s/%s fields, two valid values and the way back, effect=%s"
                       % (kind, group_name, effect))


def _make(kind, effect, group_name, rows):
    def _run(ctx, engine):
        _walk(ctx, engine, kind, effect, group_name, rows)
    return _run


def _cases():
    c = _c()
    desc = ("Small compatible group (<= 12 fields) of one object and effect "
            "using valid cluster values, waiting for Agent Ready at the new "
            "observedGeneration before asking the probes.")
    out = []
    for (kind, effect, group_name), rows in sorted(
            _groups(c).items(),
            key=lambda item: (item[0][0] != "Job", item[0][0], item[0][1], item[0][2])):
        out.append(CaseSpec(
            case_id="J614-%s-%s-%s" % (kind, effect.replace(" ", "-"), group_name),
            title="%s/%s fields, %s effect (%d fields)" % (kind, group_name, effect, len(rows)),
            journey="J614",
            description=desc,
            run=_make(kind, effect, group_name, rows),
            engines=("opencode", "claude-code", "antigravity"),
            shared=(kind == "KubeadpConfig")))
    return out


CASES = _cases()
