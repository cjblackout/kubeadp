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
    rule is named after the key that carries its violating value, and a rule
    on the spec object itself is named after spec."""
    parts = parts_of(rule)
    if not parts:
        return "spec"
    last = parts[-1]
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


# The CEL rules a hand-written violating value covers: the rule's message -> a
# value that breaks only that rule. Each value is checked against
# crd_validate's mirror of the same rule (cv._CEL_MIRRORS), so this is not a
# second table of what a rule means. A rule not listed stays open, named.
_CEL_VIOLATE = {
    "an A2A principal selector must match on at least one field": {},
    "either configMapRef or secretRef must be specified": {},
    "only one of configMapRef or secretRef can be specified":
        {"configMapRef": {"name": "x"}, "secretRef": {"name": "x"}},
    "keepTokens must be smaller than thresholdTokens":
        {"keepTokens": 2000, "thresholdTokens": 1000},
    "env can only be set when secretRef.key is specified":
        {"name": "cov-cred", "secretRef": {"name": "cov-sec"},
         "env": "COV_TOKEN"},
    "portEnd must be >= portStart": {"portStart": 8000, "portEnd": 7000},
    "at most 100 preview ports": {"portStart": 1000, "portEnd": 9999},
    "size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set":
        "abc",
    "spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together":
        {"maxJobStarts": 10},
    "spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider":
        {},
    "exactly one of value or secretKeyRef must be specified":
        {"value": "x", "secretKeyRef": {"name": "x", "key": "k"}},
    "grants require sandbox=true": {"grants": {"roPaths": ["/a"]}, "sandbox": False},
    "text is required when type is Text": {"type": "Text"},
    "configMap is required when type is ConfigMap": {"type": "ConfigMap"},
    "git is required when type is Git": {"type": "Git", "mountPath": "/g"},
    "url is required when type is URL": {"type": "URL"},
    "skill is required when type is Skill": {"type": "Skill"},
    "mountPath is required for Git context type":
        {"type": "Git", "git": {"repository": "https://a/repo.git"}},
    "git source is required": {"name": "cov-skill"},
    "paths must be absolute and must not be /, /proc, /dev or contain ..":
        ["rel/path"],
    "exactly one of configMapKeyRef or non-empty text must be specified":
        {"text": "x", "configMapKeyRef": {"name": "x", "key": "k"}},
    "endpoint is required when enabled is true": {"enabled": True},
    "either a non-empty value or valueFrom.secretKeyRef must be specified": {},
    "at least one of data or dataFrom is required":
        {"name": "cov-es", "storeRef": {"name": "cov-store"}},
    # a rule on the spec object itself: the value is the patch merged into the
    # spec (the field stays present, so no 'Required value'), and an empty
    # model breaks the size half the mirror does not see
    "model is required: a job names its model": {"model": ""},
}
# The immutable CEL rules fire on a change to a stored object, not on a dry
# run: the transition case creates it, changes it, compares it, deletes it.
# The immutable rules (self == oldSelf): a change to a stored object violates
# them, so the transition case proves them (create, change, compare, delete).
_CEL_TRANSITION = frozenset((
    "agentRef is immutable",
    "project is immutable",
))
# The "is required" CEL rules (has(self.agentRef) / has(self.project)): the
# spec carries NO required list, so these rules are the only thing that makes
# the field mandatory - removing the field is refused with the CEL message, not
# as "Required value". Proven by a dry run of the object without the field (the
# rule fires alone: a create has no oldSelf, so the "cannot be added or
# removed" and "immutable" rules stay silent).
_CEL_IS_REQUIRED = frozenset((
    "agentRef is required: a job runs on an Agent",
    "project is required: a job runs in a Project",
))
# The "cannot be added or removed" CEL rules (has(oldSelf.agentRef) ==
# has(self.agentRef)): a stored Job always has the field, so the only
# violation - removing it - also fires the "is required" rule. Proven by the
# transition case (create, remove, compare, delete), which reads the rule's
# message out of the (aggregated) refusal.
_CEL_NO_ADD_REMOVE = frozenset((
    "agentRef cannot be added or removed on an existing job",
    "project cannot be added or removed on an existing job",
))
# Rules whose mirror captures only part of the CEL: the model rule is
# 'has(self.model) && size(self.model) > 0', and the mirror only sees the
# has() half, so an empty model (present, size 0) is confirmed by the dry run,
# not the mirror.
_CEL_MIRROR_INCOMPLETE = frozenset((
    "model is required: a job names its model",
))


def _cel_value(rule):
    """A value that breaks the rule's CEL; the marker "transition" (a change to
    a stored object, the immutable and "cannot be added or removed" rules),
    "remove-field" (a create without the field, the "is required" rules), or
    None when no violation is known."""
    msg = rule.get("message") or ""
    if msg in _CEL_TRANSITION or msg in _CEL_NO_ADD_REMOVE:
        return "transition"
    if msg in _CEL_IS_REQUIRED:
        return "remove-field"
    value = _CEL_VIOLATE.get(msg)
    if value is None:
        return None
    pred = cv._CEL_MIRRORS.get(msg)
    if (pred is not None and msg not in _CEL_MIRROR_INCOMPLETE
            and not pred(copy.deepcopy(value), None)):
        return None
    return value


def _open_reason(rule, kw):
    if kw == "cel":
        return "CEL rule: no hand-written violating value (%s)" % (
            rule["meta"].get("rule") or "")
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


def _place_object(rule, value, valid):
    """(how, value) for a CEL rule's object at its path: the object itself for
    a plain path, or the base value's list with the object set at the sub-path
    for a list path."""
    parts = parts_of(rule)
    anchor, sub = lv._anchor_and_sub(parts)
    if anchor is None:
        return ("set", copy.deepcopy(value))
    if not sub:
        # the rule is on the list element itself: the value is one element, so
        # it is placed as a one-element list (the field is an array)
        return ("set", [copy.deepcopy(value)])
    if not (isinstance(valid, list) and valid and all(isinstance(e, dict) for e in valid)):
        return (None, "cannot build the violated list from the base value")
    newlist = copy.deepcopy(valid)
    for elem in newlist:
        _set_leaf(elem, sub, copy.deepcopy(value))
    return ("set", newlist)


def violate(rule, valid):
    """(how, value) that violates only `rule`: how is 'set' (place value at the
    path, the anchor list with the leaf swapped for a rule under a list),
    'remove' (a required rule: leave the field out of a parent that is there)
    or 'transition' (an immutable CEL rule, proven by the transition case).
    (None, reason) names a rule that cannot be violated alone."""
    kw = keyword_of(rule)
    if kw == "required":
        return ("remove", None)
    if kw == "cel":
        # a CEL rule is broken by an object (or a list of them) at its path,
        # not by a scalar leaf; the immutable ones are proven by the
        # transition case, not a dry run
        v = _cel_value(rule)
        if v == "transition":
            return ("transition", None)
        if v == "remove-field":
            return ("remove-field", None)
        if v is None:
            return (None, _open_reason(rule, kw))
        return _place_object(rule, v, valid)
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
        elif p == "*":
            # a map: node is the map, descend into its first dict value
            vals = [v for v in node.values() if isinstance(v, dict)]
            if not vals:
                return
            node = vals[0]
        else:
            node = node.get(name)
            if not isinstance(node, dict):
                return
    if parts and isinstance(node, dict):
        node.pop(parts[-1][:-2] if parts[-1].endswith("[]") else parts[-1], None)


def _base(kind, ns, schema):
    cr = copy.deepcopy(lv._golden(kind, schema))
    cr["metadata"]["name"] = ("cluster" if kind == "KubeadpConfig"
                              else "sys-r615-" + _SLUGS[kind])
    if kind not in _CLUSTER_SCOPED:
        cr["metadata"]["namespace"] = ns
    lv._apply_pairs(kind, cr)
    for spec in (cr.get("spec"), (cr.get("spec") or {}).get("jobTemplate", {}).get("spec")):
        if not isinstance(spec, dict):
            continue
        acc = spec.get("access")
        if isinstance(acc, dict) and isinstance(acc.get("roles"), list):
            for r in acc["roles"]:
                if isinstance(r, dict) and r.get("kind") == "Role" \
                        and r.get("namespace") in (None, "", "default"):
                    r["namespace"] = ns
    return cr


def _map_value(rule, good):
    """A valid one-key map for a `.*` rule (values_for has no value for a map).
    The single value is filled from the map's value schema, so a map of objects
    (otel headers) gets an object value, a map of scalars a scalar."""
    if good is not None and isinstance(good, dict):
        return good
    node = _spec_schema(rule["id"].split(".", 1)[0])
    for p in parts_of(rule)[:-1]:
        name = p[:-2] if p.endswith("[]") else p
        node = node.get("properties", {}).get(name, {})
    ap = node.get("additionalProperties", {})
    # a map of objects (otel headers) gets a filled object value; a map of
    # scalars (resource quantities) keeps the plain default that matches its pattern
    if isinstance(ap, dict) and (ap.get("properties") or ap.get("type") == "object"):
        return {"k1": lv._fill(ap, 0)}
    return {"cpu": "1"}


def _has_at(cr, parts):
    """True when the object already carries the field at the path (walking dicts
    and, for `[]` parts, into the first element)."""
    node = cr.get("spec", {})
    for i, p in enumerate(parts):
        name = p[:-2] if p.endswith("[]") else p
        if i < len(parts) - 1:
            if p.endswith("[]"):
                lst = node.get(name)
                if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                    return False
                node = lst[0]
            elif not isinstance(node.get(name), dict):
                return False
            else:
                node = node[name]
    last = parts[-1][:-2] if parts[-1].endswith("[]") else parts[-1]
    return last in node


def _build_under_map(spec, schema, parts):
    """Populate a `.*` map so a field deep under it is present: the element is
    filled from the map's value schema, and the node that holds the target field
    is filled (so a deep required field and its siblings exist for the rule to
    remove or break)."""
    idx = parts.index("*")
    node = schema
    for p in parts[:idx]:
        name = p[:-2] if p.endswith("[]") else p
        node = node.get("properties", {}).get(name, {})
    ap = node.get("additionalProperties", {})
    elem = lv._fill(ap, 0) if isinstance(ap, dict) else {}
    sub = parts[idx + 1:]
    if sub:
        en, es = elem, ap
        for p in sub[:-1]:
            name = p[:-2] if p.endswith("[]") else p
            if not isinstance(en.get(name), dict):
                en[name] = {}
            en, es = en[name], es.get("properties", {}).get(name, {})
        filled = lv._fill(es, 0)
        if isinstance(filled, dict):
            for k, v in filled.items():
                en.setdefault(k, v)
    parent = spec
    for p in parts[:idx - 1]:
        name = p[:-2] if p.endswith("[]") else p
        if not isinstance(parent.get(name), dict):
            parent[name] = {}
        parent = parent[name]
    map_field = parts[idx - 1][:-2] if parts[idx - 1].endswith("[]") else parts[idx - 1]
    parent[map_field] = {"k1": elem}


def valid_object(kind, rule, ns, schema):
    """The kind's golden object with a valid value placed at the rule's path."""
    cr = _base(kind, ns, schema)
    parts = parts_of(rule)
    if not parts or parts == ["spec"]:
        # a rule on the root spec object itself: the golden spec already
        # satisfies it, so there is nothing to place (placing would replace it)
        return cr
    if parts[-1] == "spec" and _has_at(cr, parts):
        # a nested spec object the golden already carries (jobTemplate.spec):
        # keep its complete value, placing would replace it with a partial one
        return cr
    # a required rule: when the golden already carries the field, keep it -
    # placing the single value would replace a complete parent with a partial
    # one (and a parent that is absent in the golden is filled in, below)
    if keyword_of(rule) == "required" and _has_at(cr, parts):
        return cr
    anchor, sub = lv._anchor_and_sub(parts)
    good, _g2, _bad, _exc = lv.values_for(kind, path_of(rule))
    if parts[-1] == "*":
        _map_set(cr["spec"], parts, _map_value(rule, good))
    elif "*" in parts:
        # a rule deep under a map (.*): the schema-derived value cannot reach
        # through the map, so build the map element from the schema
        _build_under_map(cr["spec"], schema, parts)
    elif good is not None:
        lv._place(cr, parts, anchor, sub, copy.deepcopy(good))
    lv._repair(cr["spec"], schema)
    lv._apply_pairs(kind, cr)
    return cr


def _merge_into(spec, parts, patch):
    """Merge `patch` into the spec object at the path `parts` (a rule on a
    spec object itself, the root or a nested one such as jobTemplate.spec):
    the golden object keeps its other fields, so only the patched fields
    change."""
    node = spec
    for p in parts:
        name = p[:-2] if p.endswith("[]") else p
        child = node.get(name)
        if not isinstance(child, dict):
            child = {}
            node[name] = child
        node = child
    node.update(copy.deepcopy(patch))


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
    if how == "transition":
        # The immutable rules fire on a change to a stored object, not a dry
        # run: the transition case proves them (create, change, compare,
        # delete). A marker, so the rule sweep skips them and does not name
        # them open.
        return "transition", None
    if how == "remove-field":
        # the "is required" CEL rule: the object without the field is refused
        # with the CEL message (the spec carries no required list)
        cr = valid_object(kind, rule, ns, schema)
        remove_field(cr, rule)
        return cr, None
    cr = valid_object(kind, rule, ns, schema)
    if how == "remove":
        _remove_at(cr["spec"], parts)
    elif not parts or parts[-1] == "spec":
        # a rule on a spec object itself (the root spec, or a nested one such
        # as jobTemplate.spec): merge the violating fields into it, so the
        # golden object stays valid for everything else
        _merge_into(cr["spec"], parts, value)
    else:
        lv._place(cr, parts, anchor, sub, copy.deepcopy(value))
    return cr, None


def transition_field(rule):
    """The field an immutable rule guards (agentRef or project), from the
    rule's message."""
    msg = rule.get("message") or ""
    if "agentRef" in msg:
        return "agentRef"
    if "project" in msg:
        return "project"
    return None


def transition_remove(rule):
    """True when the rule forbids adding or removing the field (remove it to
    violate); false when it forbids changing it (change it)."""
    return "cannot be added or removed" in (rule.get("message") or "")


def _spec_object_at(cr, parts):
    """The spec object a rule is on (cr['spec'] walked by the rule's parts), or
    None when any step is absent."""
    node = cr.get("spec", {})
    for p in parts:
        name = p[:-2] if p.endswith("[]") else p
        if p.endswith("[]"):
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                return None
            node = lst[0]
        else:
            child = node.get(name)
            if not isinstance(child, dict):
                return None
            node = child
    return node


def remove_field(cr, rule):
    """Remove the field a presence rule guards (agentRef or project) from the
    spec object the rule is on (cr is mutated and returned)."""
    node = _spec_object_at(cr, parts_of(rule))
    field = transition_field(rule)
    if node is not None and field:
        node.pop(field, None)
    return cr


def transition_rules_of(kind):
    """The kind's immutable rules: the ones that fire on a change to a stored
    object, so a create + change + compare + delete proves them (not a dry
    run)."""
    out = []
    for rule in rules_of(kind):
        how, _v = violate(rule, None)
        if how == "transition":
            out.append(rule)
    return out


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


def _typed_element(step_name, next_step, item_schema):
    """A list element that carries the parent a nested default needs: a
    Git-type context when the step is contexts and the next step is git, a
    named git item for skills or repos, else a filled element."""
    if next_step == "git":
        if step_name == "contexts":
            return {"type": "Git", "mountPath": "/g",
                    "git": {"repository": "https://g/x", "ref": "main"}}
        if step_name in ("skills", "repos"):
            return {"name": "one", "git": {"repository": "https://g/x", "ref": "main"}}
    return lv._fill(item_schema, 0)


def _ensure_parent_present(spec, parts, schema):
    """Create the parent chain of a default's path when the golden lacks it,
    so the server has a parent object to fill the nested default into (a
    nested default is only filled when the parent object is present)."""
    if len(parts) < 2:
        return
    node, node_schema = spec, schema
    for p, nxt in zip(parts, parts[1:]):
        name = p.removesuffix("[]")
        child = node_schema.get("properties", {}).get(name, {})
        if p.endswith("[]"):
            child = child.get("items", {})
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                node[name] = [_typed_element(name, nxt, child)]
            node = node[name][0]
        else:
            if not isinstance(node.get(name), dict):
                filled = lv._fill(child, 0) if child else {}
                node[name] = filled if isinstance(filled, dict) else {}
            node = node[name]
        node_schema = child


def default_of_rule(kind, rule, schema):
    """When a `required` rule targets a field that carries a schema default,
    return (True, default_value); the API server fills the default before
    checking `required`, so removing the field has no violation."""
    if keyword_of(rule) != "required":
        return (False, None)
    node = lv._node_for(schema, path_of(rule))
    if isinstance(node, dict) and "default" in node:
        return (True, node["default"])
    return (False, None)


def default_base(kind, ns, schema, path):
    """The golden object with the default's field removed, so the server is
    asked to fill it: the object must still be valid without the field (a
    nested default needs its parent object present, so the parent chain is
    created when the golden lacks it)."""
    cr = _base(kind, ns, schema)
    parts = lv._parts(path)
    _ensure_parent_present(cr["spec"], parts, schema)
    lv._repair(cr["spec"], schema)
    lv._apply_pairs(kind, cr)
    _remove_at(cr["spec"], parts)
    return cr
