# Copyright Contributors to the kubeadp project
"""The live area's CRD validation rules: one violating value per rule.

surfaces.load_crds() lists every CRD validation rule (id, keyword, message,
meta) - one, thousand, and four of them across the eight kinds. This module
turns a rule into a value that violates it alone (and, for the required rules,
the removal of the field from a parent that is there). The journey then applies
with a server dry run the base object carrying a valid value at the rule's path
(accepted) and the same object with only this rule violated (refused, naming
the field and fitting the keyword). The knowledge of what a keyword refuses is
reused from crd_validate, not written a second time.
"""
from __future__ import annotations

import copy
import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(_REPO / "tests" / "coverage"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "runner"))
import crd_validate as cv  # noqa: E402
import surfaces  # noqa: E402
import live_values as lv  # noqa: E402

# The schema reader the journey needs, from the live area's value model.
_spec_schema = lv._spec_schema

# the kinds that carry rules, and their resource slugs (the dry-run name)
KINDS = ["A2APolicy", "Agent", "AgentSession", "AgentTemplate", "CronJob",
         "Job", "KubeadpConfig", "Project"]
_SLUGS = {"A2APolicy": "a2apolicy", "Agent": "agent",
          "AgentSession": "agentsession", "AgentTemplate": "agenttemplate",
          "CronJob": "cronjob", "Job": "job", "KubeadpConfig": "kubeadpconfig",
          "Project": "project"}
_CLUSTER_SCOPED = {"KubeadpConfig"}

# the substring of the API server's refusal that each keyword produces; the
# cel rules refuse with their own message (rule["message"]).
_KEYWORD_MSG = {
    "required": "Required value",
    "pattern": "match",
    "enum": "Unsupported value",
    "minimum": "greater than or equal to",
    "maximum": "less than or equal to",
}


def rules_of(kind):
    """The kind's validation rules (id, keyword, message, meta) from surfaces."""
    for d in surfaces.load_crds():
        if d["kind"] == kind:
            return list(d["crd_rules"])
    return []


def path_of(rule):
    """The rule's spec path: its id minus the kind prefix and the keyword tail."""
    head = rule["id"].split("#", 1)[0]
    return head.split(".", 1)[1]


def parts_of(rule):
    return lv._parts(path_of(rule))


def field_name(rule):
    """The last segment of the rule's path (what the refusal must name); a map
    rule is named after the key that carries its violating value."""
    last = parts_of(rule)[-1]
    if last == "*":
        return _MAP_KEY
    return last[:-2] if last.endswith("[]") else last


def keyword_of(rule):
    kw = rule["keyword"]
    return "cel" if kw.startswith("cel") else kw


def expected_message(rule):
    kw = keyword_of(rule)
    if kw == "cel":
        return rule["message"] or ""
    return _KEYWORD_MSG.get(kw, "")


def _enum_value(rule):
    vals = set(rule["meta"].get("values") or [])
    for cand in ("cov-not-an-enum", "cov-not-an-enum-2", "zzz", "!!!"):
        if cand not in vals:
            return cand
    return None


def _pattern_value(rule, valid):
    """A string that misses the rule's pattern, verified against it."""
    pat = rule["meta"].get("pattern") or ""
    if not pat:
        return None
    rx = cv._pattern_re(pat)
    cands = ["!", "-", "_", ".", "x y", "\x01", "!!", "cov!bad", "Z", "9" * 12, ""]
    if isinstance(valid, str) and valid:
        for i in range(len(valid)):
            cands.append(valid[:i] + "Z" + valid[i + 1:])
        cands += [valid + "Z", "Z" + valid]
    seen = set()
    for c in cands:
        if c in seen:
            continue
        seen.add(c)
        if rx is not None and rx.fullmatch(c) is None:
            return c
    return None


def _number_value(rule, above):
    limit = rule["meta"].get("limit")
    if limit is None:
        return None
    return limit + 1 if above else limit - 1


# CEL rules that a hand-written violating value covers (rule text -> value). A
# rule not listed here stays open, named with its reason.
_CEL = {}


def _cel_value(rule):
    key = (rule["meta"].get("rule") or "").strip()
    return _CEL.get(key)


def _open_reason(rule, kw):
    if kw == "cel":
        return ("CEL rule: hand-written violating value not provided (%s)"
                % (rule["meta"].get("rule") or ""))
    if kw == "pattern":
        return "no string misses the pattern %r" % (rule["meta"].get("pattern") or "")
    return "no value violates %s" % kw


def _violating_leaf(rule, kw, valid):
    """The violating value at the rule's leaf (a scalar, or a one-element list
    when the leaf is a list)."""
    if kw == "pattern":
        v = _pattern_value(rule, valid)
    elif kw == "enum":
        v = _enum_value(rule)
    elif kw == "minimum":
        v = _number_value(rule, above=False)
    elif kw == "maximum":
        v = _number_value(rule, above=True)
    elif kw == "cel":
        v = _cel_value(rule)
    else:
        return None
    if v is None:
        return None
    if parts_of(rule)[-1].endswith("[]"):
        return [v]
    return v


def _set_leaf(elem, sub, leaf):
    node = elem
    for p in sub[:-1]:
        name = p[:-2] if p.endswith("[]") else p
        if p.endswith("[]"):
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                lst = [{}]
                node[name] = lst
            node = lst[0]
        else:
            child = node.get(name)
            if not isinstance(child, dict):
                child = {}
                node[name] = child
            node = child
    if sub:
        node[sub[-1][:-2] if sub[-1].endswith("[]") else sub[-1]] = leaf


def violate(rule, valid):
    """(how, value) that violates only `rule`: how is 'set' (place value at the
    path, the anchor list with the leaf swapped for a rule under a list) or
    'remove' (a required rule: leave the field out of a parent that is there).
    (None, reason) names a rule that cannot be violated alone."""
    kw = keyword_of(rule)
    if kw == "required":
        return ("remove", None)
    leaf = _violating_leaf(rule, kw, valid)
    if leaf is None:
        return (None, _open_reason(rule, kw))
    parts = parts_of(rule)
    anchor, sub = lv._anchor_and_sub(parts)
    if anchor is None or not sub:
        # a plain field, or a bare list whose elements are the leaf (the value
        # is the list with the violating element)
        return ("set", leaf)
    if not (isinstance(valid, list) and valid and all(isinstance(e, dict) for e in valid)):
        return (None, "cannot build the violated list from the base value")
    newlist = copy.deepcopy(valid)
    for elem in newlist:
        _set_leaf(elem, sub, copy.deepcopy(leaf))
    return ("set", newlist)


# a map (additionalProperties) rule carries its keyword on the values; the
# violation is a key whose value breaks it, named here so the refusal matches
_MAP_KEY = "covbad"


def _map_parent(spec, parts, create):
    """The dict that holds the map of a `.*` rule (parts ends in '*'); None
    when it is absent and not to be created."""
    node = spec
    for p in parts[:-2]:
        name = p[:-2] if p.endswith("[]") else p
        if p.endswith("[]"):
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                if not create:
                    return None
                lst = [{}]
                node[name] = lst
            node = lst[0]
        else:
            child = node.get(name)
            if not isinstance(child, dict):
                if not create:
                    return None
                child = {}
                node[name] = child
            node = child
    return node


def _map_set(spec, parts, m):
    """Set the map of a `.*` rule to m (creating the path that holds it)."""
    node = _map_parent(spec, parts, create=True)
    if node is None:
        return False
    node[parts[-2]] = copy.deepcopy(m)
    return True


def _map_violate(spec, parts, valid_map, bad_value):
    """Set the map to valid_map plus a key carrying bad_value (the rule's
    keyword breaks on that one value)."""
    node = _map_parent(spec, parts, create=True)
    if node is None:
        return False
    m = copy.deepcopy(valid_map)
    m[_MAP_KEY] = bad_value
    node[parts[-2]] = m
    return True


def _remove_at(spec, parts):
    """Remove the last field of the path from the first element that holds it."""
    node = spec
    for p in parts[:-1]:
        name = p[:-2] if p.endswith("[]") else p
        if p.endswith("[]"):
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                return
            node = lst[0]
        else:
            node = node.get(name)
            if not isinstance(node, dict):
                return
    if parts and isinstance(node, dict):
        node.pop(parts[-1][:-2] if parts[-1].endswith("[]") else parts[-1], None)


def _base(kind, ns, schema):
    cr = copy.deepcopy(lv._golden(kind, schema))
    cr["metadata"]["name"] = "sys-r615-" + _SLUGS[kind]
    if kind not in _CLUSTER_SCOPED:
        cr["metadata"]["namespace"] = ns
    return cr


def _map_value(rule, good):
    """A valid one-key map for a `.*` rule (values_for has no value for a map)."""
    if good is None or not isinstance(good, dict):
        return {"cpu": "1"}
    return good


def valid_object(kind, rule, ns, schema):
    """The kind's golden object with a valid value placed at the rule's path."""
    cr = _base(kind, ns, schema)
    parts = parts_of(rule)
    anchor, sub = lv._anchor_and_sub(parts)
    good, _g2, _bad, _exc = lv.values_for(kind, path_of(rule))
    if parts and parts[-1] == "*":
        _map_set(cr["spec"], parts, _map_value(rule, good))
    elif good is not None:
        lv._place(cr, parts, anchor, sub, copy.deepcopy(good))
    return cr


def violated_object(kind, rule, ns, schema):
    """The base object with only this rule violated (the value placed or the
    field removed); (None, reason) when the rule cannot be violated alone."""
    parts = parts_of(rule)
    anchor, sub = lv._anchor_and_sub(parts)
    good, _g2, _bad, _exc = lv.values_for(kind, path_of(rule))
    if parts and parts[-1] == "*":
        cr = valid_object(kind, rule, ns, schema)
        bad = _violating_leaf(rule, keyword_of(rule), good)
        if bad is None or not _map_violate(cr["spec"], parts, _map_value(rule, good), bad):
            return None, "cannot build the violated map value"
        return cr, None
    how, value = violate(rule, good)
    if how is None:
        return None, value
    cr = valid_object(kind, rule, ns, schema)
    if how == "remove":
        _remove_at(cr["spec"], parts)
    else:
        lv._place(cr, parts, anchor, sub, copy.deepcopy(value))
    return cr, None


def defaults_of(kind):
    """The kind's server defaults: the {path, value} pairs the API server
    fills in for a field the object leaves out."""
    for d in surfaces.load_crds():
        if d["kind"] == kind:
            return list(d.get("defaults") or [])
    return []


def _value_at(spec, parts):
    """The value at the path in an object (a list path reads its first
    element), or None when any step is absent."""
    node = spec
    for p in parts:
        if not isinstance(node, dict):
            return None
        if p.endswith("[]"):
            lst = node.get(p[:-2])
            if not isinstance(lst, list) or not lst:
                return None
            node = lst[0]
        else:
            node = node.get(p)
    return node


def default_base(kind, ns, schema, path):
    """The golden object with the default's field removed, so the server is
    asked to fill it: the object must still be valid without the field."""
    cr = _base(kind, ns, schema)
    _remove_at(cr["spec"], lv._parts(path))
    return cr
