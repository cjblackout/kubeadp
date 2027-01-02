# Copyright Contributors to the kubeadp project
"""The rules of RULES.md that a program can check on the scenarios themselves."""
import ast
import builtins
import inspect
import re
import sys
import unittest
import textwrap
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
SYSTEM = ROOT / "tests/system"
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system", "tests/coverage", "tests/system/runner", "tests/system/mocks")]

import contract as c  # noqa: E402
import hides_baseline  # noqa: E402
import scenario_lines  # noqa: E402
import scenarios as mock  # noqa: E402

c.load()

MAX_LINES = 120
LONG = frozenset(("agent_deletion_cascades_to_its_sessions", "cmd_concurrent"))
# The assertion methods whose arguments must not combine two proofs with 'or'.
_ASSERTS = ("assert_eq", "assert_ne", "assert_in", "assert_not_in",
            "assert_is", "assert_is_none", "assert_is_not_none")
# A literal that is a "value or default", not a second proof.
_DEFAULT = (None, "", 0, False, {}, [])
# A no-op that hides a result: '; true', '|| true', or a redirect to /dev/null.
_SHELL_NOOP = re.compile(r";\s*true\b|\|\|\s*true\b|2>\s*/dev/null"
                         r"|&>\s*/dev/null|(?<![0-9&])>\s*/dev/null")
# The number of lines on the day of the rule; a new one raises it.
LINES = 228


def _is_default(node) -> bool:
    return isinstance(node, ast.Constant) and node.value in _DEFAULT


def _offense_kinds(src, fn) -> set:
    """The RULES.md failure-hiding patterns in one function: a bare or blanket
    except, a no-op (hasattr, '; true', '|| true', a redirect to /dev/null) in
    its source, an 'or' between two proofs in one assertion, or membership in
    a list of status codes. A named error that stays named is allowed to remain."""
    out = set()
    seg = ast.get_source_segment(src, fn) or ""
    if re.search(r"\bhasattr\(", seg):
        out.add("hasattr")
    if _SHELL_NOOP.search(seg):
        out.add("shell-noop")
    for sub in ast.walk(fn):
        if isinstance(sub, ast.ExceptHandler):
            t = sub.type
            blanket = t is None or (isinstance(t, ast.Name)
                                    and t.id in ("Exception", "BaseException"))
            # a blanket or bare except may only re-raise (NotClaimed / a named
            # error); returning a value or passing swallows the failure
            if blanket and any(isinstance(s, (ast.Return, ast.Pass)) for s in sub.body):
                out.add("except-blanket")
        elif isinstance(sub, ast.Call) and isinstance(sub.func, ast.Attribute) \
                and sub.func.attr in _ASSERTS:
            for arg in sub.args:
                for b in ast.walk(arg):
                    if isinstance(b, ast.BoolOp) and isinstance(b.op, ast.Or) \
                            and all(not _is_default(v) for v in b.values):
                        out.add("or-in-assert")
        elif isinstance(sub, ast.Compare):
            for op, comp in zip(sub.ops, sub.comparators):
                if isinstance(op, ast.In) and isinstance(comp, (ast.Tuple, ast.List)) \
                        and len(comp.elts) >= 2 and all(isinstance(e, ast.Constant)
                                                         and isinstance(e.value, int)
                                                         for e in comp.elts):
                    # A list of success codes (2xx) is a documented alternative
                    # (an action that is queued or executed); a list that reaches
                    # a non-success (3xx/4xx/5xx) accepts a refusal as an answer.
                    if any(e.value < 200 or e.value >= 300 for e in comp.elts):
                        out.add("status-list")
    return out


def _reused_proofs(fn) -> int:
    """The points of one function that one observation claims to prove together
    with more than two others: one 'the file exists' is no proof for the
    timeout, the headers and the credential of the download."""
    local = {n.name for n in ast.walk(fn) if isinstance(n, ast.FunctionDef) and n is not fn}
    written = [(n.id, n.lineno) for n in ast.walk(fn)
               if isinstance(n, ast.Name) and isinstance(n.ctx, ast.Store)]
    points = {}
    for call in ast.walk(fn):
        if not isinstance(call, ast.Call):
            continue
        name = getattr(call.func, "attr", getattr(call.func, "id", ""))
        if name in ("prove", "prove_in") and len(call.args) >= 4:
            point, seen = call.args[1], call.args[2 if name == "prove" else 3]
        elif name in local and len(call.args) >= 2 and isinstance(call.args[0], ast.Constant):
            point, seen = call.args[0], call.args[1]  # a shorthand for prove
        else:
            continue
        # a name that was written again since is another observation
        since = tuple(max((line for name, line in written if name == n.id and line < call.lineno),
                          default=0) for n in ast.walk(seen) if isinstance(n, ast.Name))
        points.setdefault((ast.dump(seen), since), set()).add(ast.dump(point))
    return sum(len(p) for p in points.values() if len(p) > 2)


def _presence_proofs(fn) -> int:
    """Proofs whose observed value says only that something came back:
    bool(answer), len(answer) > 0, answer != "". The content is the proof."""
    def presence(node):
        if isinstance(node, ast.Call):
            return getattr(node.func, "id", "") == "bool"
        if isinstance(node, ast.BoolOp):
            return any(presence(v) for v in node.values) and all(
                presence(v) or getattr(getattr(v, "func", None), "id", "") == "isinstance"
                for v in node.values)
        if isinstance(node, ast.Compare) and len(node.ops) == 1:
            right = node.comparators[0]
            empty = isinstance(right, ast.Constant) and right.value in ("", 0, None)
            return empty and isinstance(node.ops[0], (ast.Gt, ast.NotEq, ast.IsNot))
        return False

    named = {}
    for n in ast.walk(fn):
        if isinstance(n, ast.Assign):
            for t in n.targets:
                if isinstance(t, ast.Name):
                    named.setdefault(t.id, []).append(n.value)
    found = 0
    for call in ast.walk(fn):
        if isinstance(call, ast.Call) and getattr(call.func, "attr", "") == "prove" and len(call.args) >= 4:
            seen = call.args[2]
            values = named.get(seen.id, []) if isinstance(seen, ast.Name) else [seen]
            found += any(presence(v) for v in values)
    return found


def _literal_proofs(fn) -> int:
    """Proofs whose observed value is a fixed text or the expected value itself."""
    return sum(isinstance(c.args[2], ast.Constant) or ast.dump(c.args[2]) == ast.dump(c.args[3])
               for c in ast.walk(fn)
               if isinstance(c, ast.Call) and getattr(c.func, "attr", "") == "prove" and len(c.args) >= 4)


def _readback_proofs(fn) -> int:
    """Rule 19: a proof observes the product's effect, not what the case wrote.

    Flagged: a crd_field value read from the spec of an object the case fetched;
    a value read from spec.actionRequests; or a write route (POST/PUT/PATCH/
    DELETE on kind rest) proven from the request's own answer.  A refusal's
    error is the product's effect, not a read-back, so it is left alone."""
    read = {"get", "get_json", "get_text", "get_sse", "get_item"}
    write = {"post_json", "put_json", "patch_json", "delete", "post", "put", "patch"}
    refuse = {"error", "message", "detail", "reason"}

    def base(node):
        for _ in range(8):
            if isinstance(node, ast.BoolOp):
                node = next((v for v in node.values if isinstance(v, ast.Name)), node)
            elif isinstance(node, (ast.Subscript, ast.Attribute)):
                node = node.value
            else:
                break
        return getattr(node, "id", "")

    def spec_of(r):
        if isinstance(r, ast.Call) and getattr(getattr(r, "func", None), "attr", "") == "get" \
                and r.args and isinstance(r.args[0], ast.Constant) and r.args[0].value == "spec":
            return base(r.func.value)
        if isinstance(r, ast.Subscript) and isinstance(r.slice, ast.Constant) \
                and r.slice.value == "spec":
            return base(r.value)
        return None

    def keys(node):
        out = set()
        for n in ast.walk(node):
            if isinstance(n, ast.Subscript) and isinstance(n.slice, ast.Constant) \
                    and isinstance(n.slice.value, str):
                out.add(n.slice.value)
            if isinstance(n, ast.Attribute):
                out.add(n.attr)
            if isinstance(n, ast.Call) and getattr(getattr(n, "func", None), "attr", "") == "get" \
                    and n.args and isinstance(n.args[0], ast.Constant) and isinstance(n.args[0].value, str):
                out.add(n.args[0].value)
        return out

    def from_set(node, vars_):
        for n in ast.walk(node):
            if isinstance(n, ast.Subscript) and base(n.value) in vars_:
                return True
            if isinstance(n, ast.Attribute) and getattr(n.value, "id", "") in vars_:
                return True
            if isinstance(n, ast.Call) and getattr(getattr(n, "func", None), "attr", "") == "get" \
                    and base(n.func.value) in vars_:
                return True
        return False

    named = {}
    for n in ast.walk(fn):
        if isinstance(n, ast.Assign):
            for t in n.targets:
                ts = [t.id] if isinstance(t, ast.Name) else (
                    [e.id for e in t.elts if isinstance(e, ast.Name)]
                    if isinstance(t, ast.Tuple) else [])
                for name in ts:
                    named.setdefault(name, []).append(n.value)

    fetch, spec, answer = set(), set(), set()
    for _ in range(12):
        for name, rhs in named.items():
            for r in rhs:
                if isinstance(r, ast.Call) and getattr(getattr(r, "func", None), "attr", "") in read:
                    fetch.add(name)
                if spec_of(r) in fetch | spec:
                    spec.add(name)
                if isinstance(r, ast.Call) and getattr(getattr(r, "func", None), "attr", "") in write:
                    answer.add(name)
                elif any(isinstance(x, ast.Name) and x.id in answer for x in ast.walk(r)):
                    answer.add(name)

    found = 0
    for call in ast.walk(fn):
        if not (isinstance(call, ast.Call) and getattr(call.func, "attr", "") == "prove"
                and len(call.args) >= 4):
            continue
        kind = call.args[0].value if isinstance(call.args[0], ast.Constant) else ""
        surf = call.args[1].value if isinstance(call.args[1], ast.Constant) else ""
        seen = call.args[2]
        ks = keys(seen)
        names = {x.id for x in ast.walk(seen) if isinstance(x, ast.Name)}
        if kind == "crd_field" and (names & spec or (names & fetch and "spec" in ks)):
            found += 1
        elif "actionRequests" in ks:
            found += 1
        elif kind == "rest" and surf.startswith(("POST", "PUT", "PATCH", "DELETE")) \
                and from_set(seen, answer) and not (ks & refuse):
            found += 1
    return found


def _proof_functions():
    """Every function in the proof files (model/rows and journeys): the ones a
    scenario, probe, or case is or can reach."""
    out = []
    for d in ("model/rows", "journeys"):
        for f in sorted((SYSTEM / d).glob("*.py")):
            if f.name.startswith("_") or f.name == "__init__.py":
                continue
            src = f.read_text()
            for node in ast.walk(ast.parse(src)):
                if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
                    out.append((f.name, node.name, src, node))
    return out


def _reached(fn) -> list:
    """The source of a function and of all functions of its module it calls."""
    todo, seen = [fn], {}
    while todo:
        f = todo.pop()
        if f.__name__ in seen:
            continue
        seen[f.__name__] = inspect.getsource(f)
        for name in re.findall(r"\b(\w+)\(", seen[f.__name__]):
            g = f.__globals__.get(name)
            if inspect.isfunction(g) and g.__module__ == f.__module__:
                todo.append(g)
    return list(seen.values())


def _scenarios():
    return sorted((line, fn.args[0]) for line, fn in c.SCENARIOS.items())


# A "<name>_before" value must be read BEFORE the act it gates, never after it:
# reading it after the act (e.g. after the POST that starts the change) can no
# longer tell the state that existed before, so the proof cannot fail. An
# assignment to such a name that comes after every mutating request of the same
# function is an error: there is no act left for it to be "before". A mutating
# request is a method call on the rest/cluster/env receiver whose name is a
# mutation verb (create/delete/post/patch/restart/...); pure readers (get/read/
# list/...) and assertion calls (ctx.assert_*, _wait, cluster.get) never count.
_MUTATE_VERB = re.compile(
    r"^(create|delete|post|put|patch|apply|update|annotate|restart|free|dequeue|"
    r"provision|scale|drain|kill|write|stop|resume|retry|compact|review|grant|"
    r"revoke|set|renew|reopen|unpause)$|^(post|put|patch|delete|create|apply|update|"
    r"annotate|restart|free|dequeue|provision|scale|drain|kill|write|stop|resume|"
    r"retry|compact|review|grant|revoke|set|renew|reopen|unpause)_")


def _mutating_call(node: ast.Call) -> bool:
    fn = node.func
    if not isinstance(fn, ast.Attribute):
        return False
    if not _MUTATE_VERB.match(fn.attr or ""):
        return False
    base = fn.value
    name = getattr(ast, "unparse", None) and ast.unparse(base) or ""
    return name.rstrip(")").endswith((".rest", ".cluster", ".env")) or \
        name in ("rest", "cluster", "env")


def _before_read_before_act_violations(files) -> list:
    """Functions that assign a name ending in `_before` after every mutating
    request (rule: a before-value is read before the act)."""
    bad = []
    for file in files:
        try:
            tree = ast.parse(file.read_text())
        except OSError:
            continue
        for fn in ast.walk(tree):
            if not isinstance(fn, (ast.FunctionDef, ast.AsyncFunctionDef)):
                continue
            acts = [n.lineno for n in ast.walk(fn)
                    if isinstance(n, ast.Call) and _mutating_call(n)]
            before = []
            for n in ast.walk(fn):
                if not isinstance(n, (ast.Assign, ast.AnnAssign)):
                    continue
                targets = n.targets if isinstance(n, ast.Assign) else [n.target]
                for t in targets:
                    if isinstance(t, ast.Name) and t.id.endswith("_before"):
                        before.append((t.id, n.lineno))
            if not before or not acts:
                continue
            last_act = max(acts)
            for name, line in before:
                if line > last_act:
                    bad.append("%s:%d %r read after its act (last mutating "
                               "request at line %d)" % (file.name, line, name, last_act))
    return bad



class Rules(unittest.TestCase):
    def test_every_rule_has_its_enforcer(self):
        text = (SYSTEM / "RULES.md").read_text()
        rows = re.findall(r"^\| \d+ \|.*\| (`.+`) \|$", text, re.M)
        self.assertGreaterEqual(len(rows), 12)
        for names in rows:
            for name in re.findall(r"`([^`]+)`", names):
                path, _, symbol = name.split(" ")[0].partition("::")
                file = next((p for p in (SYSTEM / path, SYSTEM / "runner" / path, SYSTEM / "model" / path)
                             if p.is_file()), None)
                self.assertIsNotNone(file, name)
                self.assertIn(symbol, file.read_text(), name)

    def test_a_scenario_hides_nothing(self):
        # rules: nothing a scenario, probe or case can reach may hide a failure
        offenders = {"%s:%s" % (fname, name)
                     for fname, name, src, node in _proof_functions()
                     if _offense_kinds(src, node)}
        new = offenders - hides_baseline.HIDES
        gone = hides_baseline.HIDES - offenders
        self.assertEqual(new, set(), "these hide a failure: %s" % sorted(new))
        self.assertEqual(gone, set(),
                         "repaired - take them out of hides_baseline: %s" % sorted(gone))

    def test_one_observation_is_not_the_proof_of_many_points(self):
        reused = {"%s:%s" % (f.name, n.name): _reused_proofs(n)
                  for f in [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]
                  for n in ast.parse(f.read_text()).body if isinstance(n, ast.FunctionDef)}
        now = {name: n for name, n in reused.items() if n}
        self.assertEqual({k: n for k, n in now.items() if n > hides_baseline.REUSED.get(k, 0)}, {},
                         "give each point an observation of its own")
        self.assertEqual({k: n for k, n in hides_baseline.REUSED.items() if now.get(k, 0) < n}, {},
                         "repaired - lower or remove the number in hides_baseline")

    def test_an_answer_that_came_back_is_not_a_proof(self):
        """Rule 17: a proof compares the content of the answer, not that there is one."""
        found = {"%s:%s" % (f.name, n.name): _presence_proofs(n)
                 for f in [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]
                 for n in ast.parse(f.read_text()).body if isinstance(n, ast.FunctionDef)}
        now = {name: n for name, n in found.items() if n}
        self.assertEqual({k: n for k, n in now.items() if n > hides_baseline.PRESENCE.get(k, 0)}, {},
                         "compare the content with what the case itself put there")
        self.assertEqual({k: n for k, n in hides_baseline.PRESENCE.items() if now.get(k, 0) < n}, {},
                         "repaired - lower or remove the number in hides_baseline")

    def test_the_observed_value_is_observed(self):
        """Rule 18: prove(kind, point, actual, expected): actual comes from the product."""
        found = {"%s:%s" % (f.name, n.name): _literal_proofs(n)
                 for f in [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]
                 for n in ast.parse(f.read_text()).body if isinstance(n, ast.FunctionDef)}
        now = {name: n for name, n in found.items() if n}
        self.assertEqual({k: n for k, n in now.items() if n > hides_baseline.LITERAL.get(k, 0)}, {},
                         "hand prove() the value that was read, not the text it should have")
        self.assertEqual({k: n for k, n in hides_baseline.LITERAL.items() if now.get(k, 0) < n}, {},
                         "repaired - lower or remove the number in hides_baseline")

    def test_a_read_back_is_not_a_proof(self):
        """Rule 19: a proof reads back what the case wrote instead of the effect."""
        found = {"%s:%s" % (f.name, n.name): _readback_proofs(n)
                 for f in [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]
                 for n in ast.parse(f.read_text()).body if isinstance(n, ast.FunctionDef)}
        now = {name: n for name, n in found.items() if n}
        self.assertEqual({k: n for k, n in now.items() if n > hides_baseline.READBACK.get(k, 0)}, {},
                         "a proof reads back what the case wrote (the spec, actionRequests, the answer)")
        self.assertEqual({k: n for k, n in hides_baseline.READBACK.items() if now.get(k, 0) < n}, {},
                         "repaired - lower or remove the number in hides_baseline")

    def test_a_read_back_is_refused(self):
        """Rule 19 has teeth: a read-back is refused, an effect proof is not."""
        bad = textwrap.dedent("""
            def run_b():
                team = ctx.env.cluster.get("Team", t, ns)
                spec = (team or {}).get("spec", {})
                ctx.prove("crd_field", "Team.spec.description", spec.get("description"), "x", "d")
        """)
        good = textwrap.dedent("""
            def run_g():
                code, listed = ctx.env.rest.get_json(_base(ctx) + "/")
                ctx.prove("rest", "GET /jobs", name in listed, True, "the job is listed")
        """)
        self.assertEqual(
            _readback_proofs(next(n for n in ast.parse(bad).body if isinstance(n, ast.FunctionDef))), 1)
        self.assertEqual(
            _readback_proofs(next(n for n in ast.parse(good).body if isinstance(n, ast.FunctionDef))), 0)

    def test_a_scenario_stays_short(self):
        long = {fn.__name__ for _, fn in _scenarios() if len(inspect.getsource(fn).splitlines()) > MAX_LINES}
        self.assertEqual(long - LONG, set())
        self.assertEqual(LONG - long, frozenset(), "shorter now: take it out of LONG")

    def test_a_fault_scenario_makes_a_fault(self):
        none = [fn.__name__ for line, fn in _scenarios()
                if line.startswith("fault of") and line not in c.UNPROVEN
                and not any(".fault(" in source for source in _reached(fn))]
        self.assertEqual(none, [], "these name a fault and never call world.fault")
        runner = (SYSTEM / "journeys/j606_scenarios.py").read_text()
        self.assertIn('line.startswith("fault of") and not world.notes.get("faults_seen")', runner)

    def test_before_value_is_read_before_the_act(self):
        files = [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]
        self.assertEqual(_before_read_before_act_violations(files), [],
                         "a before-value is read before the act, never after it")

    def test_the_named_mock_scenarios_exist(self):
        unknown = {}
        for file in [*(SYSTEM / "model/rows").glob("*.py"), *(SYSTEM / "journeys").glob("*.py")]:
            named = set(re.findall(r'"((?:j\d+|f|h)_[a-z0-9_]+)"', file.read_text()))
            named = {n for n in named if n not in mock.SCENARIOS and not n.endswith("_gen_cases")}
            if named:
                unknown[file.name] = sorted(named)
        self.assertEqual(unknown, {})
        self.assertRaises(KeyError, mock.get, "j1_not_there")

    def test_no_value_is_made_up(self):
        """'0 if x else 0' looks like a reading and is none."""
        found = []
        for folder in ("model", "runner", "journeys", "lib"):
            for file in sorted((SYSTEM / folder).rglob("*.py")):
                for n in ast.walk(ast.parse(file.read_text())):
                    if isinstance(n, ast.IfExp) and ast.dump(n.body) == ast.dump(n.orelse):
                        found.append("%s:%d" % (file.name, n.lineno))
        self.assertEqual(found, [])

    def test_every_name_is_defined(self):
        """A name that nothing defines fails on the cluster only."""
        found = []
        for folder in ("model", "runner", "journeys", "lib"):
            for file in sorted((SYSTEM / folder).rglob("*.py")):
                known, used, star = set(dir(builtins)) | {"__file__"}, [], False
                for n in ast.walk(ast.parse(file.read_text())):
                    if isinstance(n, (ast.FunctionDef, ast.ClassDef)):
                        known.add(n.name)
                    elif isinstance(n, (ast.Import, ast.ImportFrom)):
                        star = star or any(a.name == "*" for a in n.names)
                        known.update((a.asname or a.name).split(".")[0] for a in n.names)
                    elif isinstance(n, ast.arg):
                        known.add(n.arg)
                    elif isinstance(n, ast.ExceptHandler) and n.name:
                        known.add(n.name)
                    elif isinstance(n, ast.Name) and isinstance(n.ctx, ast.Load):
                        used.append(n)
                    elif isinstance(n, ast.Name):
                        known.add(n.id)
                if not star:
                    found += ["%s:%d %s" % (file.name, n.lineno, n.id)
                              for n in used if n.id not in known]
        self.assertEqual(found, [])

    def test_no_line_is_lost(self):
        self.assertEqual(sum(len(lines) for _, _, lines in scenario_lines.GROUPS), LINES,
                         "a line went (only when the product lost it) or came: change LINES")


if __name__ == "__main__":
    unittest.main()
