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

_POOL = 20


def _check_rule(cl, ns, kind, rule):
    """The two dry runs for one rule: an open reason, or
    (valid accepted, violation refused, names the field, fits the keyword,
    the refusal text)."""
    schema = lr._spec_schema(kind)
    vrc, _vout = cl.check(lr.valid_object(kind, rule, ns, schema))
    violated, reason = lr.violated_object(kind, rule, ns, schema)
    if violated is None:
        return ("open", reason)
    orc, oout = cl.check(violated)
    return (vrc == 0, orc != 0,
            lr.field_name(rule) in oout, lr.expected_message(rule) in oout,
            oout[:240])


def _make(kind):
    def _run(ctx, engine):
        ns = ctx.env.namespace
        cl = ctx.env.cluster
        rules = lr.rules_of(kind)
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(_check_rule, cl, ns, kind, r): r["id"]
                    for r in rules}
            for fut in as_completed(futs):
                results[futs[fut]] = fut.result()
        open_ = []
        for rule in rules:
            res = results[rule["id"]]
            if res[0] == "open":
                open_.append("%s (%s)" % (rule["id"], res[1]))
                continue
            valid_ok, refused, named, fit, detail = res
            rid = rule["id"]
            ctx.assert_true("J615 %s: the valid value is accepted" % rid,
                            valid_ok, detail)
            ctx.assert_true("J615 %s: the violation is refused" % rid,
                            refused, detail)
            ctx.assert_true("J615 %s: the refusal names the field" % rid,
                            named, "field %r: %s" % (lr.field_name(rule), detail))
            ctx.assert_true("J615 %s: the refusal fits the keyword" % rid,
                            fit, "keyword %r: %s" % (lr.expected_message(rule), detail))
            ctx.prove("crd_rule", rid, valid_ok and refused and named and fit,
                      True, "J615 %s" % rid)
        ctx.summary = ("%s: %d rules enforced on an accepted base; %d open, "
                       "named: %s"
                       % (kind, len(rules) - len(open_), len(open_),
                          "; ".join(open_)[:400] if open_ else "none"))
    return _run


def _check_default(cl, ns, kind, d):
    """The default dry run for one field: the object without the field is
    accepted, and the object the API server would create carries the default."""
    schema = lr._spec_schema(kind)
    base = lr.default_base(kind, ns, schema, d["path"])
    rc, obj = cl.check_create_object(base)
    if rc != 0:
        return (False, "the object without the field is not accepted (rc %s)" % rc)
    if obj is None:
        return (False, "the dry run returned no object")
    got = lr._value_at(obj.get("spec", {}), lr.lv._parts(d["path"]))
    return (got == d["value"],
            "the server returned %r, the default is %r" % (got, d["value"]))


def _make_default(kind):
    def _run(ctx, engine):
        ns = ctx.env.namespace
        cl = ctx.env.cluster
        ds = lr.defaults_of(kind)
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(_check_default, cl, ns, kind, d):
                    kind + "." + d["path"] for d in ds}
            for fut in as_completed(futs):
                results[futs[fut]] = fut.result()
        for d in ds:
            did = kind + "." + d["path"]
            ok, detail = results[did]
            ctx.assert_true("J615d %s: the server fills the default" % did,
                            ok, detail)
            ctx.prove("crd_default", did, ok, True, "J615d %s" % did)
        ctx.summary = "%s: %d defaults filled by the server" % (kind, len(ds))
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
    return out


CASES = _cases()
