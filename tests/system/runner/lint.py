"""Lint for the system-test rules 1, 2, 3 and 4 (see tests/system/README.md).

Scope: the journey case code (tests/system/journeys/*.py). The runner, truth
helpers and the mock engines are test harness, not cases, so the case rules
do not apply to them (the harness legitimately uses `subprocess` for real
tool calls and plain control flow).

Rule 1 -- a case asserts a RESULT against an independent source of truth
(the cluster, the worker pod filesystem, or what the scripted model was told
to do) -- never a list of acceptable statuses, a non-empty/length check, a
source-file grep, or a swallowed failure:
  R1-1 no `|| true` / `or True` failure-swallowing
  R1-2 no bare `pass` in `except` (a failure must be re-raised or fail the case)
  R1-3 no non-empty/length/None-only assertion (compare a value against the
       expected result or an independent source)
  R1-4 no acceptable-status list: `x in {"a", "b"}` / `x in (1, 2)`
  R1-5 no `subprocess.run(..., check=False)` whose result is never inspected
  R1-6 no early return when a precondition is missing (fail, don't skip)
  R1-7 a case with zero assertions fails the run (enforced by the runner)
  R1-8 a case may only call operations on the environment (the cluster, the
       REST client, the pod filesystem) that BOTH the real harness
       (truth.Cluster / truth.PodFS / rest.RESTMixin+RestClient) and the
       simulated one (fake_product.FakeCluster / FakePodFS / FakeREST)
       define with a compatible signature -- a case that leans on a
       simulation-only helper would not run on a real cluster
  R1-9 a `*.code` status comparison alone never covers a route: when the
       function proves no content and the label group has only `*.code`
       comparisons, the case must prove the answer's content or the call's
       effect with ctx.prove* (the route would otherwise only be `applied`)

Rule 4 -- no defect/waiver marker without a Vikunja id:
  R4 any of `known-defect`, `known defect`, `known issue`, `known bug`,
     `xfail`, `expected failure` in code, comments or strings requires a
     `KA-<n>` identifier within 5 lines.

Rule 2 -- a case proves the product, not the simulation:
  R2-1 a journey imports no part of the simulation (fake_*)
  R2-2 no `status` in an object a journey builds or changes: the API server
       drops it and no user can set it; the product has to reach the state
  R2-3 no branch or value for the simulation only (`mode == "fake"`)
  R2-4 no proof that cannot fail: a value compared with itself or two constants
  R2-6 no proof of a comparison with a status code (`code == 200, True`)
  R2-5 no recording of a surface without an assertion (`ctx.surfaces.prove`)
  R2-7 a proof observes the product's effect, not what the case wrote (a
       crd_field value read from the spec of an object the case fetched, a value
       from spec.actionRequests, or a write route proven from its own answer; a
       refusal's error is the effect).  Enforced by test_rules.py with a baseline.

Rule 3 -- a case that changes the whole cluster declares it:
  R3-1 a case whose run function applies a KubeadpConfig,
       CustomResourceDefinition, ClusterRole or ClusterRoleBinding manifest
       (cluster.apply / apply_as) or restarts the controller must declare
       shared=True on its CaseSpec: the runner (--lanes) runs such cases
       alone, after the parallel lanes, because the change affects every
       other case at the same time

Only stdlib. Run: python3 tests/system/runner/lint.py
"""

from __future__ import annotations

import ast
import os
import re
import sys
from typing import List, Tuple

_HERE = os.path.dirname(os.path.abspath(__file__))          # tests/system/runner
SYS = os.path.dirname(_HERE)                                 # tests/system
ROOT = os.path.dirname(os.path.dirname(SYS))                 # repo root

VIOLATIONS: List[Tuple[str, int, str]] = []


def add(path: str, line: int, code: str, msg: str) -> None:
    VIOLATIONS.append((path, line, code, msg))


# A "marker" is a phrase that declares a known defect / waiver. The bare word
# "defect" (e.g. "the defect was fixed") is NOT a marker -- only the exemption
# phrases are.
MARKERS = re.compile(
    r"known[- ]defect|known issue|known bug|waived|xfail|expected[- ]failure",
    re.IGNORECASE)
KA_ID = re.compile(r"KA-\d+")


# ---------------------------------------------------------------------------
# Rule 1
# ---------------------------------------------------------------------------
class Rule1Visitor(ast.NodeVisitor):
    def __init__(self, path: str) -> None:
        self.path = path
        self.proc_unchecked: dict = {}  # lineno -> (node, varname)

    # R1-2: bare `pass` in except
    def visit_ExceptHandler(self, node: ast.ExceptHandler) -> None:
        if any(isinstance(s, ast.Pass) for s in node.body):
            add(self.path, node.lineno, "R1-2",
                "bare `pass` in except handler (failure silently swallowed)")
        self.generic_visit(node)

    # R1-1: `or True` / `or not False`
    def visit_BoolOp(self, node: ast.BoolOp) -> None:
        if isinstance(node.op, ast.Or):
            for v in node.values:
                if isinstance(v, ast.Constant) and v.value is True:
                    add(self.path, node.lineno, "R1-1", "`or True` swallows failures")
                if (isinstance(v, ast.UnaryOp) and isinstance(v.op, ast.Not)
                        and isinstance(v.operand, ast.Constant) and v.operand.value is False):
                    add(self.path, node.lineno, "R1-1", "`or not False` swallows failures")
        self.generic_visit(node)

    # R1-1: `|| true` in shell command strings
    def visit_Constant(self, node: ast.Constant) -> None:
        if isinstance(node.value, str) and "|| true" in node.value:
            add(self.path, node.lineno, "R1-1", "`|| true` in a shell command")
        self.generic_visit(node)

    # R1-4: acceptable-status list as a gate, e.g. `if code in (200, 204)`
    STATUS_NAMES = re.compile(r"^(code|status|state|phase|rc|ret|exit_?code)$")

    def visit_Compare(self, node: ast.Compare) -> None:
        if len(node.ops) == 1 and isinstance(node.ops[0], ast.In) and \
                isinstance(node.left, ast.Name) and self.STATUS_NAMES.match(node.left.id):
            comp = node.comparators[0]
            if isinstance(comp, (ast.Set, ast.Tuple, ast.List)) and len(comp.elts) >= 2:
                if all(isinstance(e, ast.Constant) and isinstance(e.value, (str, int))
                       for e in comp.elts):
                    add(self.path, node.lineno, "R1-4",
                        "branching on a list of acceptable status values "
                        "(%s in %r); assert the exact expected status"
                        % (node.left.id, [e.value for e in comp.elts]))
        self.generic_visit(node)

    # R1-3 / R1-4: assertions that are non-empty/length/None-only, or that
    # accept a list of values instead of one exact expected result.
    def visit_Call(self, node: ast.Call) -> None:
        fn = node.func
        name = fn.id if isinstance(fn, ast.Name) else (fn.attr if isinstance(fn, ast.Attribute) else "")
        if name.startswith("assert_"):
            self._check_assert(node, name)
        # R1-5: subprocess.run(..., check=False). A result that is never
        # inspected (unassigned, or assigned but never read) is a swallowed
        # failure; an assigned-and-read result is fine (the case checks rc).
        if (isinstance(fn, ast.Attribute) and fn.attr in ("run", "Popen", "call")
                and isinstance(fn.value, ast.Name) and fn.value.id == "subprocess"):
            check = None
            for kw in node.keywords:
                if kw.arg == "check" and isinstance(kw.value, ast.Constant):
                    check = kw.value.value
            if check is False:
                var = getattr(node, "_assigned_to", None)
                if var:
                    self.proc_unchecked[node.lineno] = var
                else:
                    add(self.path, node.lineno, "R1-5",
                        "subprocess.run(check=False) result discarded "
                        "(the case must inspect the exit code)")
        self.generic_visit(node)

    # args[0] is always the label. The value under test is:
    _VUT = {"assert_eq": 1, "assert_in": 1, "assert_not_in": 1,
            "assert_true": 1, "assert_regex": 2}

    def _check_assert(self, node: ast.Call, name: str) -> None:
        idx = self._VUT.get(name)
        if idx is not None and len(node.args) > idx:
            self._flag_nonempty(node, node.args[idx])
        # An acceptable-values list is a problem in any value arg (not the label).
        for a in node.args[1:]:
            self._flag_acceptable_list(node, a)

    def _flag_nonempty(self, node: ast.Call, a: ast.expr) -> None:
        # len(...) -> length-only check
        if (isinstance(a, ast.Call) and isinstance(a.func, ast.Name)
                and a.func.id == "len"):
            add(self.path, node.lineno, "R1-3", "length-only assertion on len(...)")
            return
        # bool(<not a comparison>) -> non-empty/None-only via a truth wrapper
        if (isinstance(a, ast.Call) and isinstance(a.func, ast.Name)
                and a.func.id == "bool" and a.args
                and not isinstance(a.args[0], ast.Compare)):
            add(self.path, node.lineno, "R1-3",
                "bool(...) truthiness assertion (non-empty check); "
                "compare the value against an expected result instead")
            return
        # <x> is None / <x> is not None  -> None-only check
        if (isinstance(a, ast.Compare) and len(a.ops) == 1
                and isinstance(a.ops[0], (ast.Is, ast.IsNot))
                and isinstance(a.comparators[0], ast.Constant)
                and a.comparators[0].value is None):
            add(self.path, node.lineno, "R1-3",
                "`is None`/`is not None` assertion (None-only check)")

    def _flag_acceptable_list(self, node: ast.Call, a: ast.expr) -> None:
        # R1-4: `x in {"a", "b"}` / `x in (1, 2)` -- an acceptable-values list
        if (isinstance(a, ast.Compare) and len(a.ops) == 1
                and isinstance(a.ops[0], ast.In)):
            comp = a.comparators[0]
            if isinstance(comp, (ast.Set, ast.Tuple, ast.List)) and len(comp.elts) >= 2:
                if all(isinstance(e, ast.Constant) and isinstance(e.value, (str, int))
                       for e in comp.elts):
                    add(self.path, node.lineno, "R1-4",
                        "assertion against a list of acceptable values; "
                        "assert the exact expected result instead")

    # R1-6: early return when a precondition is missing
    def visit_If(self, node: ast.If) -> None:
        if (len(node.body) == 1 and isinstance(node.body[0], ast.Return)
                and node.body[0].value is None and node.orelse == []
                and self._denotes_missing(node.test)):
            add(self.path, node.lineno, "R1-6",
                "early return when a precondition is missing "
                "(a missing tool/precondition must fail the case)")
        self.generic_visit(node)

    @staticmethod
    def _present_check(expr: ast.expr) -> bool:
        """True if expr is a check that is truthy when a tool/thing is present."""
        if isinstance(expr, ast.Call) and isinstance(expr.func, ast.Attribute):
            return expr.func.attr in ("exists", "which", "isdir", "isfile",
                                       "getenv", "environ_get")
        if isinstance(expr, ast.Name):
            return expr.id.lower() in ("available", "present", "found", "exists")
        return False

    @classmethod
    def _denotes_missing(cls, expr: ast.expr) -> bool:
        # `not <present-check>`
        if (isinstance(expr, ast.UnaryOp) and isinstance(expr.op, ast.Not)
                and cls._present_check(expr.operand)):
            return True
        # `<present-check> is None`  (which()/getenv() -> None when absent)
        if (isinstance(expr, ast.Compare) and len(expr.ops) == 1
                and isinstance(expr.ops[0], ast.Is)
                and isinstance(expr.comparators[0], ast.Constant)
                and expr.comparators[0].value is None
                and cls._present_check(expr.left)):
            return True
        return False

    # Track assigned subprocess results to report R1-5 at end
    def visit_Assign(self, node: ast.Assign) -> None:
        if (len(node.targets) == 1 and isinstance(node.targets[0], ast.Name)
                and isinstance(node.value, ast.Call)):
            node.value._assigned_to = node.targets[0].id
        self.generic_visit(node)


def _proc_read(tree: ast.AST, var: str) -> bool:
    """True if `var` is read anywhere (best-effort; a later use counts)."""
    for node in ast.walk(tree):
        if isinstance(node, ast.Name) and node.id == var and isinstance(node.ctx, ast.Load):
            return True


# ---------------------------------------------------------------------------
# Rule 1, R1-8: a case may only use environment operations (cluster / rest /
# pod filesystem) that BOTH the real harness and the simulated one define, with
# a compatible signature. A call that exists only on the fake would make the
# case unrunnable on a real cluster; a keyword the real signature lacks is the
# same class of bug. The allowed sets are the union of the real and fake
# method names (a helper that is on both is fine); signature compat is checked
# against the REAL signature (keywords must be real params, and the positional
# count must fit the real params).
# ---------------------------------------------------------------------------
_REALFIT_CACHE = {}


def _realfit_load():
    if _REALFIT_CACHE:
        return _REALFIT_CACHE
    sys.path.insert(0, _HERE)
    import inspect

    import fake_product
    import framework
    import rest
    import truth

    def spec_of(cls, name):
        """(min positional, set of keyword names, has **kwargs) for cls.name,
        or None if it is not a plain function on cls (e.g. a property)."""
        try:
            sig = inspect.signature(getattr(cls, name))
        except (TypeError, ValueError, AttributeError):
            return None
        ps = [p for n, p in sig.parameters.items() if n != "self"]
        required = sum(1 for p in ps if p.default is inspect.Parameter.empty
                       and p.kind in (inspect.Parameter.POSITIONAL_ONLY,
                                      inspect.Parameter.POSITIONAL_OR_KEYWORD))
        named = {p.name for p in ps if p.kind in
                 (inspect.Parameter.POSITIONAL_OR_KEYWORD,
                  inspect.Parameter.KEYWORD_ONLY)}
        has_var_kw = any(p.kind == inspect.Parameter.VAR_KEYWORD for p in ps)
        return (required, named, has_var_kw)

    def names(cls, include_private=False):
        return {n for n in dir(cls)
                if (include_private or not n.startswith("_"))
                and callable(getattr(cls, n, None))}

    # A method is usable by a case only if BOTH the real harness and the
    # simulated one define it; the call's arguments must fit BOTH signatures
    # (the positional count must satisfy the stricter of the two, and every
    # keyword must be a parameter of both).
    def build(real_classes, fake_class, include_private=False):
        real_names = set()
        for c in real_classes:
            real_names |= names(c, include_private)
        fake_names = names(fake_class, include_private)
        table = {}
        for n in real_names & fake_names:
            real_specs = [spec_of(c, n) for c in real_classes]
            fake_spec = spec_of(fake_class, n)
            specs = [s for s in real_specs + [fake_spec] if s is not None]
            if not specs:
                table[n] = (0, None, False)   # not a plain function anywhere
                continue
            required = max(s[0] for s in specs)
            named = set.intersection(*[s[1] for s in specs])
            has_var_kw = any(s[2] for s in specs)
            table[n] = (required, named, has_var_kw)
        return real_names & fake_names, table

    _REALFIT_CACHE.update({
        "cluster": build([truth.Cluster], fake_product.FakeCluster),
        "rest": build([rest.RESTMixin, rest.RestClient], fake_product.FakeREST),
        "podfs": build([truth.PodFS], fake_product.FakePodFS),
        # The Context is the harness itself (one class, real and simulated):
        # a case may call any method it defines, private included (ctx._fail).
        "ctx": build([framework.Context], framework.Context, include_private=True),
    })
    return _REALFIT_CACHE


def _realfit_podfs_vars(tree: ast.AST) -> set:
    """Names bound to a `ctx.env.pod_fs(...)` call result."""
    names = set()
    for node in ast.walk(tree):
        if (isinstance(node, ast.Assign) and len(node.targets) == 1
                and isinstance(node.targets[0], ast.Name)
                and isinstance(node.value, ast.Call)
                and isinstance(node.value.func, ast.Attribute)
                and node.value.func.attr == "pod_fs"):
            names.add(node.targets[0].id)
    return names


def _realfit_kind(v: ast.expr) -> str:
    """Which environment object a Call's receiver refers to ('' if none)."""
    if isinstance(v, ast.Attribute) and v.attr in ("cluster", "rest", "pod_fs"):
        if isinstance(v.value, ast.Attribute) and v.value.attr == "env":
            return v.attr
        return ""
    if isinstance(v, ast.Name):
        if v.id in ("cluster", "rest"):
            return v.id
        if v.id == "ctx":
            return "ctx"
        return ""
    if (isinstance(v, ast.Call) and isinstance(v.func, ast.Attribute)
            and v.func.attr == "pod_fs"):
        return "podfs"
    return ""


def _check_realfit(node: ast.Call, path: str, podfs_vars: set) -> None:
    if not isinstance(node.func, ast.Attribute):
        return
    # The receiver is an environment object: ctx.env.<obj>, a bare cluster/rest
    # local, a pod_fs() result, or a name bound to pod_fs().
    v = node.func.value
    kind = _realfit_kind(v)
    if not kind and isinstance(v, ast.Name) and v.id in podfs_vars:
        kind = "podfs"
    if not kind:
        return
    _realfit_load()
    allowed, table = _REALFIT_CACHE[kind]
    method = node.func.attr
    if method not in allowed:
        add(path, node.lineno, "R1-8",
            "%s.%s is not defined by both the real and the simulated harness"
            % (kind, method))
        return
    required, named, has_var_kw = table.get(method, (0, None, False))
    npos = sum(1 for a in node.args
               if not isinstance(a, ast.Starred))
    if npos < required:
        add(path, node.lineno, "R1-8",
            "%s.%s: %d positional argument(s), the real signature requires %d"
            % (kind, method, npos, required))
    # A method that takes **kwargs accepts any keyword, so the check is
    # limited to its named parameters only for a method without **kwargs.
    if named is not None and not has_var_kw:
        for kw in node.keywords:
            if kw.arg is not None and kw.arg not in named:
                add(path, node.lineno, "R1-8",
                    "%s.%s: keyword %r is not a parameter of the real signature"
                    % (kind, method, kw.arg))


# kubectl results are dicts: `pod.metadata` / `x.spec` reads an attribute of
# a dict, which silently returns None instead of raising, so the case fails
# for the wrong reason. Only `pod["metadata"]` works. `.status` is left out:
# a real HTTP response object legitimately has a `.status` attribute.
_DICT_FIELDS = {"metadata", "spec"}


def _check_dict_attr(tree: ast.AST, path: str) -> None:
    for node in ast.walk(tree):
        if isinstance(node, ast.Attribute) and node.attr in _DICT_FIELDS:
            add(path, node.lineno, "R1-10",
                "objects from kubectl are dicts: use [\"%s\"], not .%s"
                % (node.attr, node.attr))


def lint_python(path: str) -> None:
    try:
        with open(path, "r", encoding="utf-8") as f:
            src = f.read()
        tree = ast.parse(src, filename=path)
    except (OSError, SyntaxError) as e:
        add(path, 0, "R1-0", "cannot parse: %s" % e)
        return
    v = Rule1Visitor(path)
    v.visit(tree)
    for lineno, var in v.proc_unchecked.items():
        if not _proc_read(tree, var):
            add(path, lineno, "R1-5",
                "subprocess.run(check=False) result %r is never inspected" % var)
    _check_status_code_only(tree, path)
    _check_simulation(tree, path)
    _check_shared(tree, path)
    _check_dict_attr(tree, path)
    podfs_vars = _realfit_podfs_vars(tree)
    for node in ast.walk(tree):
        if isinstance(node, ast.Call):
            _check_realfit(node, path, podfs_vars)


# ---------------------------------------------------------------------------
# Rule 2: a case proves the product, not the simulation.
def _check_simulation(tree: ast.AST, path: str) -> None:
    for node in ast.walk(tree):
        names = []
        if isinstance(node, ast.Import):
            names = [a.name for a in node.names]
        elif isinstance(node, ast.ImportFrom):
            names = [node.module or ""] + [a.name for a in node.names]
        for n in names:
            if n.split(".")[-1].startswith("fake_"):
                add(path, node.lineno, "R2-1", "journey imports the simulation (%s)" % n)
        if isinstance(node, ast.Dict):
            keys = {k.value: v for k, v in zip(node.keys, node.values)
                    if isinstance(k, ast.Constant)}
            st = keys.get("status")
            if st is not None and ("apiVersion" in keys or "metadata" in keys) \
                    and not (isinstance(st, ast.Dict) and not st.keys):
                add(path, node.lineno, "R2-2", "hand-written status in an object")
        if isinstance(node, (ast.Assign, ast.AugAssign)):
            targets = node.targets if isinstance(node, ast.Assign) else [node.target]
            for x in targets:
                while isinstance(x, ast.Subscript):
                    if isinstance(x.slice, ast.Constant) and x.slice.value == "status":
                        add(path, node.lineno, "R2-2", "hand-written status in an object")
                        break
                    x = x.value
        if isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute):
            name = node.func.attr
            i = {"prove": 2, "prove_in": 2, "assert_eq": 1, "assert_in": 1}.get(name)
            if i is not None and len(node.args) > i + 1:
                x, y = node.args[i], node.args[i + 1]
                if ast.dump(x) == ast.dump(y) or (isinstance(x, ast.Constant)
                                                  and isinstance(y, ast.Constant)):
                    add(path, node.lineno, "R2-4", "this proof cannot fail")
            if name in ("prove", "prove_in") and any(
                    isinstance(c, ast.Compare) and any(
                        isinstance(k, ast.Constant) and type(k.value) is int and 100 <= k.value < 600
                        for k in [c.left] + c.comparators)
                    for a in node.args[2:4] for c in ast.walk(a)):
                add(path, node.lineno, "R2-6", "proof of a status code")
            if name.startswith("prove") and isinstance(node.func.value, ast.Attribute) \
                    and node.func.value.attr == "surfaces":
                add(path, node.lineno, "R2-5", "surface recorded without an assertion")
        if isinstance(node, ast.Compare):
            for c in [node.left] + node.comparators:
                if isinstance(c, ast.Constant) and c.value == "fake":
                    add(path, node.lineno, "R2-3", "branch for the simulation only")


# Rule 1, R1-9: a route is not covered by comparing the status code alone.
# A `*.code` label is a violation when, within the same function, every label
# sharing its first component is also a bare `*.code` comparison AND the
# function never proves content (ctx.prove/prove_in/prove_pattern/
# prove_condition). The route then only appears as `applied` in the coverage
# gate; a case must prove the answer's content (or the call's effect) instead.
# ---------------------------------------------------------------------------
_PROVE_NAMES = {"prove", "prove_in", "prove_pattern", "prove_condition"}


def _const_label(node: ast.expr) -> str:
    return node.value if isinstance(node, ast.Constant) and isinstance(node.value, str) else ""


def _check_status_code_only(tree: ast.AST, path: str) -> None:
    for fn in ast.walk(tree):
        if not isinstance(fn, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        labels: list[tuple[int, str]] = []
        has_prove = False
        for node in ast.walk(fn):
            if not isinstance(node, ast.Call):
                continue
            f = node.func
            name = f.id if isinstance(f, ast.Name) else (f.attr if isinstance(f, ast.Attribute) else "")
            if name in _PROVE_NAMES:
                has_prove = True
            if name in ("assert_eq", "assert_in", "assert_not_in",
                        "assert_true", "assert_regex") and node.args:
                label = _const_label(node.args[0])
                if label:
                    labels.append((node.lineno, label))
        for lineno, label in labels:
            if not label.endswith(".code"):
                continue
            group = label.split(".")[0]
            if has_prove:
                continue
            if all(other.endswith(".code") for _, other in labels
                   if other.split(".")[0] == group):
                add(path, lineno, "R1-9",
                    "status-code-only coverage for %r (prove the answer's "
                    "content or the call's effect with ctx.prove*)" % label)


# ---------------------------------------------------------------------------
# Rule 3: a case that changes the whole cluster declares shared=True.
# ---------------------------------------------------------------------------
# Applying one of these kinds (or restarting the controller) affects every
# other case running at the same time, so --lanes runs such a case alone.
SHARED_CLUSTER_KINDS = frozenset({
    "KubeadpConfig", "CustomResourceDefinition", "ClusterRole",
    "ClusterRoleBinding",
})


def _manifest_kind(node: ast.AST) -> str:
    """The `kind` of a manifest dict literal, else ''."""
    if not isinstance(node, ast.Dict):
        return ""
    keys = {k.value: v for k, v in zip(node.keys, node.values)
            if isinstance(k, ast.Constant)}
    if "kind" not in keys or not ("apiVersion" in keys or "metadata" in keys):
        return ""
    k = keys["kind"]
    return k.value if isinstance(k, ast.Constant) and isinstance(k.value, str) else ""


def _check_shared(tree: ast.AST, path: str) -> None:
    # CaseSpec(run=<fn>, ...): remember the spec call and its shared value.
    specs: dict = {}
    for node in ast.walk(tree):
        func = node.func if isinstance(node, ast.Call) else None
        if func is None:
            continue
        if isinstance(func, ast.Name):
            is_spec = func.id == "CaseSpec"
        elif isinstance(func, ast.Attribute):
            is_spec = func.attr == "CaseSpec"
        else:
            is_spec = False
        if not is_spec:
            continue
        run = None
        shared = None
        for kw in node.keywords:
            if kw.arg == "run" and isinstance(kw.value, ast.Name):
                run = kw.value.id
            elif kw.arg == "shared":
                shared = kw.value
        if run is not None:
            specs[run] = (node, shared)
    if not specs:
        return
    # Names bound to a manifest dict literal (apply(manifest) by reference).
    bound: dict = {}
    for node in ast.walk(tree):
        if (isinstance(node, ast.Assign) and len(node.targets) == 1
                and isinstance(node.targets[0], ast.Name)):
            bound[node.targets[0].id] = _manifest_kind(node.value)
    for func_name, (spec_node, shared) in specs.items():
        if isinstance(shared, ast.Constant) and shared.value is True:
            continue
        hit = ""
        for node in ast.walk(tree):
            if not (isinstance(node, ast.FunctionDef) and node.name == func_name):
                continue
            for call in ast.walk(node):
                if not (isinstance(call, ast.Call)
                        and isinstance(call.func, ast.Attribute)):
                    continue
                if call.func.attr == "restart_controller":
                    hit = "controller restart"
                    break
                if call.func.attr in ("apply", "apply_as") and call.args:
                    first = call.args[0]
                    kind = _manifest_kind(first)
                    if not kind and isinstance(first, ast.Name):
                        kind = bound.get(first.id, "")
                    if kind in SHARED_CLUSTER_KINDS:
                        hit = kind
                        break
            if hit:
                break
        if hit:
            add(path, spec_node.lineno, "R3-1",
                "case changes the whole cluster (%s) but does not declare "
                "shared=True; --lanes runs such cases alone" % hit)


# ---------------------------------------------------------------------------
# Rule 4
# ---------------------------------------------------------------------------
def lint_rule4(path: str, text: str) -> None:
    lines = text.splitlines()
    for i, line in enumerate(lines, 1):
        if MARKERS.search(line):
            window = "\n".join(lines[max(0, i - 3): i + 5])  # within 5 lines
            if not KA_ID.search(window):
                add(path, i, "R4", "known-defect marker without a Vikunja (KA-<n>) id")


# ---------------------------------------------------------------------------
def main() -> int:
    # Case code only: the journeys. The runner/truth/mock harness is excluded
    # (it is not a case: it makes real tool calls and control-flow decisions).
    py_files = []
    journeys = SYS + "/journeys"
    if os.path.isdir(journeys):
        for fn in sorted(os.listdir(journeys)):
            if fn.endswith(".py") and not fn.startswith("_"):
                py_files.append(os.path.join(journeys, fn))
    if len(sys.argv) > 1:  # only the journeys of the named case prefixes
        want = tuple(a.lower() + "_" for a in sys.argv[1:])
        py_files = [p for p in py_files if os.path.basename(p).startswith(want)]
        if not py_files:
            print("lint: no journey file for %s" % " ".join(sys.argv[1:]))
            return 1
    for p in py_files:
        lint_python(p)
        with open(p, "r", encoding="utf-8") as f:
            lint_rule4(p, f.read())

    if not VIOLATIONS:
        print("lint: no violations (rules 1, 2, 3 and 4, %d journey files)" % len(py_files))
        return 0
    for path, line, code, msg in sorted(VIOLATIONS, key=lambda x: (x[0], x[1])):
        rel = path[len(ROOT) + 1:] if path.startswith(ROOT) else path
        print("  [%s] %s:%d %s" % (code, rel, line, msg))
    print("lint: %d violation(s)" % len(VIOLATIONS))
    return 1


if __name__ == "__main__":
    sys.exit(main())
