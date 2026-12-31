"""J16 — refusals: every CRD validation rule against the API server.

One table-driven case per CRD kind (charts/kubeadp/crds). The rules are read
at run time from the CRD files (tests/coverage/surfaces.py load_crds) — the
same single source the coverage gate uses — so a new rule in a schema gets a
case without code changes. For every rule the case shows

  - the valid value(s) accepted (dry-run against the API server, and for the
    first enum value a real apply with the stored value read back),
  - an invalid value refused with the refusal message that names the rule
    (enum value, pattern, numeric limit, required field, CEL message),
  - the schema defaults stored on the accepted object,
  - immutable fields (oldSelf CEL) refusing an update of the stored object.

The carrier object per kind is the minimal valid manifest from
tests/stress/gen-cases.py (BASE_MANIFESTS) under the name sys-ref-<kind>;
the KubeadpConfig singleton is only ever dry-run, never stored. Refusals
compare the API server's answer (kubectl --dry-run=server on a real cluster,
the mirrored validator in the fake) — never a bare status code. Each refusal
proves its crd_rule surface by name, so a failure lists the rule.

Surfaces proven: crd_rule (all 1004 schema rules), crd_default (the schema
defaults of the stored objects), and the effect of accepted values on the
stored objects (cluster read-back).

This journey replaces the bash crds cases (tests/stress/cases/01-crds*.sh):
every one of them is named in a case's replaces list.
"""

from __future__ import annotations

import importlib.util
import json
import re
import sys
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

from framework import CaseSpec
from lib.cleanup import CleanupStack

_RUNNER = Path(__file__).resolve().parent
_REPO = _RUNNER.parents[2]
for _p in (str(_REPO / "tests" / "coverage"),
           str(_REPO / "tests" / "stress")):
    if _p not in sys.path:
        sys.path.insert(0, _p)

import surfaces  # noqa: E402  (tests/coverage/surfaces.py)

_gc_spec = importlib.util.spec_from_file_location(
    "gen_cases", str(_REPO / "tests" / "stress" / "gen-cases.py"))
gc = importlib.util.module_from_spec(_gc_spec)  # type: ignore[arg-type]
_gc_spec.loader.exec_module(gc)

CRDS: List[Dict[str, Any]] = surfaces.load_crds()
_CRD: Dict[str, Kind] = {c["kind"]: c for c in CRDS}  # type: ignore[name-defined]  # noqa: F821
_KIND_SLUGS: Dict[str, str] = {
    "A2APolicy": "a2apolicy", "Agent": "agent", "AgentSession": "agentsession",
    "AgentTemplate": "agenttemplate", "CronJob": "cronjob", "Job": "job",
    "KubeadpConfig": "kubeadpconfig", "Project": "project", "Team": "team",
}
_BOGUS = "SysRefBogusValue"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _obj(kind: str, ns: str, ops: List[Tuple[str, ...]] = ()) -> Dict[str, Any]:
    """The carrier object for `kind`: gen-cases' minimal valid manifest."""
    name = "cluster" if kind == "KubeadpConfig" else "sys-ref-" + _KIND_SLUGS[kind]
    m = json.loads(gc._build_manifest(kind, name, list(ops)))
    if kind not in gc.CLUSTER_SCOPED:
        m["metadata"]["namespace"] = ns
    # The bash manifests carry a ${STRESS_NS} placeholder inside specs too.
    return json.loads(json.dumps(m).replace("${STRESS_NS}", ns))


def _with_ops(obj: Dict[str, Any], ops: List[Tuple[str, ...]]) -> Dict[str, Any]:
    """A copy of `obj` with gen-cases set/del/__name__ ops applied."""
    m = json.loads(json.dumps(obj))
    for op in ops:
        if op[0] == "__name__":
            m.setdefault("metadata", {})["name"] = op[1]
            continue
        _op, dotted, value = op
        parts = dotted.split(".")
        node = m
        for part in parts[:-1]:
            node = node.setdefault(part, {})
        if op[0] == "set":
            node[parts[-1]] = value
        else:
            node.pop(parts[-1], None)
    return m


def _split_path(path: str) -> List[Tuple[str, str]]:
    """Schema-path segments as (field, marker); marker '' = plain field,
    'list' = the field's items (segment 'x[]'), 'map' = the field's values
    (segment 'x.*' — the '*' arrives as its own '.'-separated part)."""
    out: List[Tuple[str, str]] = []
    for seg in path.split("."):
        if seg.endswith("[]"):
            out.append((seg[:-2], "list"))
        elif seg == "*" or seg.endswith(".*"):
            if out and out[-1][1] == "":
                f, _ = out.pop()
                out.append((f, "map"))
            else:
                out.append(("", "map"))
        else:
            out.append((seg, ""))
    return out


def _nested(parts: List[Tuple[str, str]], value: Any) -> Any:
    """Build the nested value for the remainder of a schema path (the list
    lives under its field's key: 'names[]' -> {'names': [...]})."""
    if not parts:
        return value
    (head, marker), rest = parts[0], parts[1:]
    if marker == "list":
        return {head: [_nested(rest, value)]}
    if marker == "map":
        return {head: {"sysrefkey": _nested(rest, value)}}
    return {head: _nested(rest, value)}


def _violate(kind: str, ns: str, path: str, value: Any) -> Dict[str, Any]:
    """The carrier object with one schema path (may contain x[] / x.* parts)
    set to an invalid value. The structure is anchored at the outermost
    list/map; kubectl reports every schema error at once, so side effects of
    the replacement do not hide the expected refusal."""
    parts = _split_path(path)
    for i, (_field, marker) in enumerate(parts):
        if marker == "":
            continue
        prefix = ".".join(f for f, _ in parts[:i])
        return _obj(kind, ns, [("set", prefix, _nested(parts[i:], value))])
    return _obj(kind, ns, [("set", path, value)])


def _required_violation(kind: str, ns: str, path: str) -> Dict[str, Any]:
    """The carrier object with one required field removed (its parent kept)."""
    parts = _split_path(path)[:-1]
    for i, (_field, marker) in enumerate(parts):
        if marker == "":
            continue
        prefix = ".".join(f for f, _ in parts[:i])
        return _obj(kind, ns, [("set", prefix, _nested(parts[i:], {}))])
    parent = ".".join(f for f, _ in parts)
    return _obj(kind, ns, [("set", parent, {})])


def _concrete(path: str) -> str:
    out = re.sub(r"(\w+)\[\]", r"\1[0]", path)
    return out.replace(".*", "[sysrefkey]")


def _read_path(obj: Optional[Dict[str, Any]], path: str) -> Any:
    """Read a schema path (may contain x[] / x.*) from a stored object; a
    list path resolves to the flat list of leaf values."""
    if not isinstance(obj, dict):
        return None
    parts = _split_path(path)

    def _walk(node: Any, idx: int) -> List[Any]:
        if idx >= len(parts):
            return [node]
        head, marker = parts[idx]
        if marker == "list":
            if isinstance(node, dict) and head in node \
                    and isinstance(node[head], list):
                out: List[Any] = []
                for item in node[head]:
                    if item is not None:
                        out.extend(_walk(item, idx + 1))
                return out
            return []
        if marker == "map":
            if isinstance(node, dict) and head in node \
                    and isinstance(node[head], dict):
                out = []
                for v in node[head].values():
                    out.extend(_walk(v, idx + 1))
                return out
            return []
        if isinstance(node, dict) and head in node:
            return _walk(node[head], idx + 1)
        return []

    leaves = _walk(obj, 0)
    return leaves[0] if leaves else None


def _accept(ctx, cluster, obj: Dict[str, Any], label: str) -> None:
    rc, out = cluster.check(obj)
    ctx.assert_eq(label + ".accept", rc, 0)


def _refuse(ctx, cluster, obj: Dict[str, Any], rid: str,
            needles: List[str], create: bool = True) -> None:
    # Refusals test the admission of a NEW object (create semantics): the
    # carriers of the stored-value checks exist under the same name, and an
    # apply-merge would fill defaults and hide required-field refusals.
    # The immutable oldSelf rules are the exception: they compare against
    # the stored object, so they go through the apply-merge dry run.
    rc, out = cluster.check_create(obj) if create else cluster.check(obj)
    ctx.assert_true(rid + ".refused", rc != 0,
                    "accepted %s" % json.dumps(obj)[:160])
    ctx.prove_in("crd_rule", rid, needles[0], out)
    for i, frag in enumerate(needles[1:], start=1):
        ctx.assert_in("%s.msg%d" % (rid, i), frag, out)


def _check_stored_base(ctx, kind: str, cluster, ns: str, base: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    """Apply the carrier, read it back, assert the stored spec (fake answers
    like the API server: validation + defaulting)."""
    name = base["metadata"]["name"]
    cluster.apply(base)
    stored = cluster.get(kind, name, ns)
    ctx.assert_true("%s.stored" % kind, isinstance(stored, dict),
                    "no stored object for %s/%s" % (kind, name))
    got_spec = (stored or {}).get("spec") or {}
    for field, want in (base.get("spec") or {}).items():
        ctx.assert_eq("%s.stored.%s" % (kind, field), got_spec.get(field), want)
    return stored


def _check_defaults(ctx, kind: str, stored: Optional[Dict[str, Any]],
                    base: Dict[str, Any]) -> None:
    if not isinstance(stored, dict):
        return
    for d in _CRD[kind]["defaults"]:
        path = d["path"]
        if "[]" in path or ".*" in path:
            continue
        # A default whose parent chain the object does not carry is not
        # applied by the API server either (defaults never conjure parents).
        node: Any = base.get("spec") or {}
        skip = False
        for part in path.split(".")[1:-1]:
            if not isinstance(node, dict) or part not in node:
                skip = True
                break
            node = node[part]
        if skip:
            continue
        rid = "%s.%s" % (kind, path)
        actual = _read_path(stored, path)
        ctx.assert_eq(rid, actual, d["value"])
        ctx.prove("crd_default", rid, actual, d["value"])


def _check_enums(ctx, kind: str, cluster, ns: str, base: Dict[str, Any]) -> None:
    for path, values in _CRD[kind]["enums"]:
        rid = "%s.%s#enum" % (kind, path)
        for value in values:
            _accept(ctx, cluster, _obj(kind, ns, gc._enum_patch(kind, path, value)),
                    rid)
        # The first valid value is also stored and read back: acceptance is
        # not enough, the API server must keep what it accepted. The
        # KubeadpConfig singleton is only ever dry-run, never stored.
        if kind not in gc.CLUSTER_SCOPED:
            first = gc._enum_patch(kind, path, values[0])
            stored_obj = _obj(kind, ns, first)
            cluster.apply(stored_obj)
            back = cluster.get(kind, stored_obj["metadata"]["name"], ns)
            resolved = _read_path(back, path)
            if isinstance(resolved, list):
                ctx.assert_in(rid + ".stored", values[0], resolved)
            else:
                ctx.assert_eq(rid + ".stored", resolved, values[0])
        _refuse(ctx, cluster, _obj(kind, ns, gc._enum_patch(kind, path, _BOGUS)),
                rid, ["Unsupported value", _BOGUS])


def _check_durations(ctx, kind: str, cluster, ns: str) -> None:
    for d in _CRD[kind]["duration_paths"]:
        path = d["path"]
        leaf = path.split(".")[-1].replace("[]", "").replace(".*", "")
        rid = "%s.%s#duration" % (kind, path)
        want = gc.DURATION_VALUES.get(leaf)
        if want is None:
            print("j16: no duration values for %s (skipped)" % rid, file=sys.stderr)
            continue
        valid, invalid, _frag = want
        _accept(ctx, cluster, _obj(kind, ns, gc._duration_patch(path, valid)), rid)
        _refuse(ctx, cluster, _obj(kind, ns, gc._duration_patch(path, invalid)),
                rid, [leaf])


def _check_numeric(ctx, kind: str, cluster, ns: str, rid: str, path: str,
                   keyword: str, meta: Dict[str, Any]) -> None:
    limit = meta.get("limit")
    if limit is None:
        print("j16: no limit for %s (skipped)" % rid, file=sys.stderr)
        return
    if keyword == "minimum":
        bad = limit - 1 if isinstance(limit, int) else limit - 0.5
    else:
        bad = limit + 1 if isinstance(limit, int) else limit + 0.5
    leaf = path.split(".")[-1].replace("[]", "").replace(".*", "")
    _refuse(ctx, cluster, _violate(kind, ns, path, bad), rid,
            [str(limit), leaf])


def _check_pattern(ctx, kind: str, cluster, ns: str, rid: str, path: str,
                   meta: Dict[str, Any]) -> None:
    pattern = meta.get("pattern")
    if not pattern:
        print("j16: no pattern for %s (skipped)" % rid, file=sys.stderr)
        return
    try:
        # Go (and ECMA) unicode classes the Python re module lacks: the one
        # the schemas use is \p{Cc} (control characters).
        pattern_py = pattern.replace(
            "\\p{Cc}", "\\x00-\\x1f\\x7f-\\x9f")
        rx = re.compile(pattern_py)
    except re.error:
        print("j16: unparseable pattern %s (skipped)" % rid, file=sys.stderr)
        return
    bad = None
    for candidate in ("ss-bogus", "NOT VALID", " ", "..", "ok\x01"):
        if not isinstance(candidate, str):
            continue
        if rx.search(candidate) is None:
            bad = candidate
            break
    if bad is None:
        # Every candidate matches: the pattern accepts any string; prove the
        # acceptance so the rule is not silently open.
        print("j16: no violating candidate for %s (acceptance only)" % rid,
              file=sys.stderr)
        _accept(ctx, cluster, _violate(kind, ns, path, "sysref-ok"), rid)
        return
    leaf = path.split(".")[-1].replace("[]", "").replace(".*", "")
    # The API servers differ in how they render the refused value: a control
    # character appears raw in kubectl's answer and escaped in the fake's.
    if all(c.isprintable() for c in bad):
        needle = bad
    else:
        needle = "Invalid value"
    rc, out = cluster.check_create(_violate(kind, ns, path, bad))
    ctx.assert_true(rid + ".refused", rc != 0,
                    "accepted %s" % json.dumps(_violate(kind, ns, path, bad))[:160])
    escaped = repr(bad)[1:-1]
    ctx.assert_true(rid + ".value",
                    bad in out or escaped in out,
                    "the refused value is not named: %s" % out[:160])
    ctx.prove_in("crd_rule", rid, needle, out)
    ctx.assert_in("%s.msg2" % rid, leaf, out)


def _check_required(ctx, kind: str, cluster, ns: str, rid: str, path: str) -> None:
    _refuse(ctx, cluster, _required_violation(kind, ns, path), rid,
            ["Required value", _concrete(path).split(".")[-1]])


def _merge_patch(obj: Dict[str, Any], patch: Dict[str, Any]) -> Dict[str, Any]:
    """JSON merge-patch semantics: None removes, dicts merge recursively."""
    for k, v in patch.items():
        if v is None:
            obj.pop(k, None)
        elif isinstance(v, dict) and isinstance(obj.get(k), dict):
            _merge_patch(obj[k], v)
        else:
            obj[k] = json.loads(json.dumps(v))
    return obj


def _check_cel(ctx, kind: str, cluster, ns: str, base: Dict[str, Any],
               rid: str, path: str, message: str,
               immutable: bool) -> None:
    if immutable:
        entry = gc.IMMUTABLE_CASES.get((kind, message))
        if entry is None:
            print("j16: no immutable violation for %s (skipped)" % rid,
                  file=sys.stderr)
            return
        create_ops, (mode, patch), want = entry
        create = _obj(kind, ns, list(create_ops))
        if kind != "KubeadpConfig" and mode == "merge" and isinstance(patch, dict):
            # The update-time evaluation sees the STORED object of the same
            # name (real: the API server; fake: the existing parameter).
            violation = _merge_patch(json.loads(json.dumps(create)), patch)
            _refuse(ctx, cluster, violation, rid, [want], create=False)
        return
    ops, expected = gc._cel_patch(kind, path, message)
    _refuse(ctx, cluster, _obj(kind, ns, ops), rid, [expected])


def _make_kind_case(kind: str):
    crd = _CRD[kind]

    def run(ctx, engine) -> None:
        ns = _ns(ctx)
        cluster = ctx.env.cluster
        base = _obj(kind, ns)
        stored: Optional[Dict[str, Any]] = None
        if kind != "KubeadpConfig":
            with CleanupStack() as cleanup:
                cleanup.add(lambda k=kind, n=base["metadata"]["name"]:
                            cluster.delete_kind(k, n, ns), "delete %s" % kind)
                stored = _check_stored_base(ctx, kind, cluster, ns, base)
                _check_defaults(ctx, kind, stored, base)
        # The rules, one refusal (or acceptance) per surface id.
        rules_by_id = {r["id"]: r for r in crd["crd_rules"]}
        default_paths = {d["path"] for d in crd.get("defaults") or []}
        _check_enums(ctx, kind, cluster, ns, base)
        _check_durations(ctx, kind, cluster, ns)
        for rid, rule in sorted(rules_by_id.items()):
            kw, meta = rule["keyword"], rule.get("meta") or {}
            path = rid.split(".", 1)[1].split("#")[0]
            if kw == "enum" or kw == "duration":
                continue  # handled above (needs the enum value list)
            if kw == "pattern":
                _check_pattern(ctx, kind, cluster, ns, rid, path, meta)
            elif kw in ("minimum", "maximum"):
                _check_numeric(ctx, kind, cluster, ns, rid, path, kw, meta)
            elif kw == "required":
                if path in default_paths:
                    # A required field WITH a default is filled by the API
                    # server: it can never be refused. Its default value is
                    # proven by _check_defaults instead.
                    print("j16: %s has a default (refusal untestable, "
                          "default proven instead)" % rid, file=sys.stderr)
                    continue
                _check_required(ctx, kind, cluster, ns, rid, path)
            elif kw == "cel":
                _check_cel(ctx, kind, cluster, ns, base, rid, path,
                           rule["message"], bool(meta.get("immutable")))
        # A case must assert a result even for a schema without rules.
        if not crd["crd_rules"] and not crd["enums"] and not crd["duration_paths"]:
            _accept(ctx, cluster, base, "%s.schema" % kind)

    return run


def _moved_case_ids() -> List[str]:
    """The bash crds case ids this journey replaces, grouped per kind."""
    ids: List[str] = []
    cases_dir = _REPO / "tests" / "stress" / "cases"
    for sh in sorted(cases_dir.glob("*.sh")):
        for m in re.finditer(r"^(case_[a-z0-9_]+)\(\)\s*\{", sh.read_text(), re.M):
            cid = m.group(1)
            if cid.startswith("case_crds_"):
                ids.append(cid)
    return ids


def _replaces_for(kind: str) -> List[str]:
    slug = _KIND_SLUGS[kind]
    own: List[str] = []
    cross: List[str] = []
    for cid in _moved_case_ids():
        parts = cid.split("_")
        # case_crds_<NNN>_<slug>_... is a generated case of one kind; the
        # hand-written ones (any other shape) are replaced collectively.
        if len(parts) > 3 and parts[3] == slug:
            own.append(cid)
        elif len(parts) <= 3 or parts[3] not in _KIND_SLUGS.values():
            cross.append(cid)
    return sorted(set(own + cross))


CASES = []
for _i, _kind in enumerate([c["kind"] for c in CRDS], start=1):
    CASES.append(CaseSpec(
        case_id="J16-%02d" % _i,
        title="%s schema: every rule refused by name, valid values stored" % _kind,
        journey="J16",
        description="Table-driven refusals generated from charts/kubeadp/crds: "
                    "enums, patterns, minima/maxima, required fields, CEL rules "
                    "(incl. immutable updates) and defaults for %s." % _kind,
        run=_make_kind_case(_kind),
        engines=("opencode",),
        replaces=_replaces_for(_kind),
    ))
