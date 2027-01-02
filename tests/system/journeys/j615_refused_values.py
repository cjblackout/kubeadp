# Copyright Contributors to the kubeadp project
"""J615 - the live area's CRD validation rules, against the API server.

surfaces lists every CRD validation rule - 1,004 of them across the eight
kinds (required, pattern, enum, minimum, maximum, cel). For each rule this
journey asks the API server, with a server dry run, two things: the base
object with a valid value at the rule's place is accepted, and the same object
with only this rule violated is refused - and the refusal names the field and
fits the keyword (model/rows/live_rules.py builds both objects and the
expected message). A rule that cannot be violated alone is named with its
reason and stays open. One case per kind, over every rule of the kind; the
dry runs run in a bounded pool so the sweep stays under a few minutes.

The same way for the 65 CRD defaults (kind crd_default): the object WITHOUT
the field is applied with a server dry run, and the object the API server
would create carries the default. The dry run is the API server's own
validation, the same for every engine, so one engine proves it. On the stub
(the broken product) the server accepts everything and fills no default, so
every check fails - the self-proof.
"""
from __future__ import annotations

import copy
import importlib.util
import sys
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path

from framework import CaseSpec

_MODEL = Path(__file__).resolve().parents[1] / "model" / "rows"
_lr_spec = importlib.util.spec_from_file_location(
    "live_rules_j615", str(_MODEL / "live_rules.py"))
lr = importlib.util.module_from_spec(_lr_spec)  # type: ignore[arg-type]
sys.path.insert(0, str(_MODEL))
_lr_spec.loader.exec_module(lr)
import shared  # noqa: E402

_POOL = 20


def _check_rule(cl, ns, kind, rule, resource_version=""):
    """The two dry runs for one rule: an open reason, a defaulted-required
    check (the server fills the default instead of refusing), or
    (valid accepted, violation refused, names the field, fits the keyword,
    the valid refusal text, the violation refusal text)."""
    schema = lr._spec_schema(kind)
    violated, reason = lr.violated_object(kind, rule, ns, schema)
    if violated == "transition":
        return ("transition", None)  # the immutable rule: the transition case
    if violated is None:
        return ("open", reason)
    has_def, def_val = lr.default_of_rule(kind, rule, schema)
    if has_def:
        if resource_version:
            violated.setdefault("metadata", {})["resourceVersion"] = resource_version
            rc, obj = cl.check_replace_object(violated)
            if rc != 0:
                _, err = cl.check_replace(violated)
                return ("defaulted", False,
                        "the object without the field is not accepted (rc %s): %s"
                        % (rc, err.strip()))
        else:
            rc, obj = cl.check_create_object(violated)
            if rc != 0:
                _, err = cl.check_create(violated)
                return ("defaulted", False,
                        "the object without the field is not accepted (rc %s): %s"
                        % (rc, err.strip()))
        if obj is None:
            return ("defaulted", False, "the dry run returned no object")
        got = lr._value_at(obj.get("spec", {}), lr.parts_of(rule))
        return ("defaulted", got == def_val,
                "the server returned %r, the default is %r" % (got, def_val))
    valid = lr.valid_object(kind, rule, ns, schema)
    if resource_version:
        # Singleton KubeadpConfig "cluster" already exists on the cluster:
        # replace --dry-run=server validates the full spec without touching it.
        valid.setdefault("metadata", {})["resourceVersion"] = resource_version
        violated.setdefault("metadata", {})["resourceVersion"] = resource_version
        vrc, vout = cl.check_replace(valid)
        orc, oout = cl.check_replace(violated)
    else:
        vrc, vout = cl.check(valid)
        orc, oout = cl.check(violated)
    return (vrc == 0, orc != 0,
            lr.field_name(rule) in oout, lr.expected_message(rule) in oout,
            vout.strip(), oout.strip())


def _make(kind):
    def _run(ctx, engine):
        ns = ctx.env.namespace
        cl = ctx.env.cluster
        rv = ""
        if kind == "KubeadpConfig":
            existing = cl.get("kubeadpconfig", "cluster", "") or {}
            rv = (existing.get("metadata") or {}).get("resourceVersion") or ""
        rules = lr.rules_of(kind)
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(_check_rule, cl, ns, kind, r, rv): r["id"]
                    for r in rules}
            for fut in as_completed(futs):
                results[futs[fut]] = fut.result()
        open_ = []
        for rule in rules:
            res = results[rule["id"]]
            if res[0] == "transition":
                continue  # proven by the transition case (J615T)
            if res[0] == "open":
                open_.append("%s (%s)" % (rule["id"], res[1]))
                continue
            rid = rule["id"]
            if res[0] == "defaulted":
                ok, detail = res[1], res[2]
                with ctx.part(rid):
                    ctx.assert_true(
                        "J615 %s: required field with default is filled by the server"
                        % rid, ok, detail)
                    ctx.prove("crd_rule", rid, ok, True, "J615 %s" % rid)
                continue
            valid_ok, refused, named, fit, vdetail, odetail = res
            with ctx.part(rid):
                ctx.assert_true("J615 %s: the valid value is accepted" % rid,
                                valid_ok, vdetail)
                ctx.assert_true("J615 %s: the violation is refused" % rid,
                                refused, odetail)
                ctx.assert_true("J615 %s: the refusal names the field" % rid,
                                named,
                                "field %r: %s" % (lr.field_name(rule), odetail))
                ctx.assert_true("J615 %s: the refusal fits the keyword" % rid,
                                fit,
                                "keyword %r: %s"
                                % (lr.expected_message(rule), odetail))
                ctx.prove("crd_rule", rid,
                          valid_ok and refused and named and fit,
                          True, "J615 %s" % rid)
        ctx.summary = ("%s: %d rules enforced on an accepted base; %d open, "
                       "named: %s"
                       % (kind, len(rules) - len(open_), len(open_),
                          "; ".join(open_)[:400] if open_ else "none"))
    return _run


def _check_default(cl, ns, kind, d, resource_version=""):
    """The default dry run for one field: the object without the field is
    accepted, and the object the API server would create carries the default."""
    schema = lr._spec_schema(kind)
    base = lr.default_base(kind, ns, schema, d["path"])
    if resource_version:
        # Singleton KubeadpConfig "cluster" already exists on the cluster:
        # replace --dry-run=server checks defaults without touching it.
        base.setdefault("metadata", {})["resourceVersion"] = resource_version
        rc, obj = cl.check_replace_object(base)
        if rc != 0:
            _, err = cl.check_replace(base)
            return (False, "the object without the field is not accepted (rc %s): %s"
                    % (rc, err.strip()))
    else:
        rc, obj = cl.check_create_object(base)
        if rc != 0:
            _, err = cl.check_create(base)
            return (False, "the object without the field is not accepted (rc %s): %s"
                    % (rc, err.strip()))
    if obj is None:
        return (False, "the dry run returned no object")
    got = lr._value_at(obj.get("spec", {}), lr.lv._parts(d["path"]))
    return (got == d["value"],
            "the server returned %r, the default is %r" % (got, d["value"]))


def _make_default(kind):
    def _run(ctx, engine):
        ns = ctx.env.namespace
        cl = ctx.env.cluster
        rv = ""
        if kind == "KubeadpConfig":
            existing = cl.get("kubeadpconfig", "cluster", "") or {}
            rv = (existing.get("metadata") or {}).get("resourceVersion") or ""
        ds = lr.defaults_of(kind)
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(_check_default, cl, ns, kind, d, rv):
                    kind + "." + d["path"] for d in ds}
            for fut in as_completed(futs):
                results[futs[fut]] = fut.result()
        for d in ds:
            did = kind + "." + d["path"]
            ok, detail = results[did]
            with ctx.part(did):
                ctx.assert_true("J615d %s: the server fills the default" % did,
                                ok, detail)
                ctx.prove("crd_default", did, ok, True, "J615d %s" % did)
        ctx.summary = "%s: %d defaults filled by the server" % (kind, len(ds))
    return _run


def _changed(value):
    """A different value of the same shape (the change that breaks an
    immutable rule, keeping every other constraint satisfied)."""
    if isinstance(value, dict):
        return {k: (v + "-b") if isinstance(v, str) else v
                for k, v in value.items()}
    return value + "-b"


def _check_transition(ctx, kind, rule):
    """The immutable rule, proven by a change to a stored object: create the
    object, attempt the change (the API server refuses it), read the object
    back (still unchanged), and delete it (in a finally, so the object is
    gone even when the change check raises)."""
    cl = ctx.env.cluster
    ns = ctx.env.namespace
    schema = lr._spec_schema(kind)
    field = lr.transition_field(rule)
    obj = lr._base(kind, ns, schema)
    name = obj["metadata"]["name"]
    try:
        cl.apply(obj)  # store it, so the change has an oldSelf to compare with
        mod = copy.deepcopy(obj)
        if lr.transition_remove(rule):
            # has(oldSelf.X) == has(self.X): removing the field violates it
            lr.remove_field(mod, rule)
        else:
            mod.setdefault("spec", {})[field] = _changed(
                obj.get("spec", {}).get(field))
        rc, out = cl.check(mod)
        after = cl.get(kind, name, ns) or {}
    finally:
        shared.gone(ctx, kind, name, ns)
    before = (obj.get("spec", {}) or {}).get(field)
    after_field = (after.get("spec", {}) or {}).get(field)
    return (rc != 0, field in out,
            lr.expected_message(rule) in out, after_field == before, out[:240])


def _make_transition(kind):
    def _run(ctx, engine):
        rules = lr.transition_rules_of(kind)
        for rule in rules:
            rid = rule["id"]
            with ctx.part(rid):
                refused, named, fit, unchanged, detail = _check_transition(
                    ctx, kind, rule)
                ctx.assert_true("J615T %s: the change is refused" % rid,
                                refused, detail)
                ctx.assert_true("J615T %s: the refusal names the field" % rid,
                                named,
                                "field %r: %s"
                                % (lr.transition_field(rule), detail))
                ctx.assert_true("J615T %s: the refusal fits the rule" % rid, fit,
                                "rule %r: %s"
                                % (lr.expected_message(rule), detail))
                ctx.assert_true("J615T %s: the object is unchanged" % rid,
                                unchanged,
                                "the change to %r stuck on the stored object"
                                % lr.transition_field(rule))
                ctx.prove("crd_rule", rid,
                          refused and named and fit and unchanged,
                          True, "J615T %s" % rid)
        ctx.summary = ("%s: %d immutable rules refuse the change to a stored "
                       "object" % (kind, len(rules)))
    return _run


def _cases():
    out = []
    for kind in lr.KINDS:
        out.append(CaseSpec(
            case_id="J615-%s" % kind,
            title="%s CRD validation rules (%d)" % (kind, len(lr.rules_of(kind))),
            journey="J615",
            description=("Every %s validation rule, with a server dry run: the "
                         "valid value is accepted, the violation is refused, "
                         "and the refusal names the field and fits the keyword."
                         % kind),
            run=_make(kind),
            engines=("opencode",)))
        if lr.defaults_of(kind):
            out.append(CaseSpec(
                case_id="J615D-%s" % kind,
                title="%s CRD defaults (%d)" % (kind, len(lr.defaults_of(kind))),
                journey="J615",
                description=("Every %s default: the object without the field is "
                             "accepted, and the object the API server would "
                             "create carries the default." % kind),
                run=_make_default(kind),
                engines=("opencode",)))
        if lr.transition_rules_of(kind):
            out.append(CaseSpec(
                case_id="J615T-%s" % kind,
                title="%s immutable CRD rules (%d)"
                % (kind, len(lr.transition_rules_of(kind))),
                journey="J615",
                description=("Every %s immutable rule: the change to a stored "
                             "object is refused, and the object stays "
                             "unchanged." % kind),
                run=_make_transition(kind),
                engines=("opencode",)))
    return out


CASES = _cases()
