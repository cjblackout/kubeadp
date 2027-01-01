# Copyright Contributors to the kubeadp project
"""The rules of RULES.md that a program can check on the scenarios themselves."""
import ast
import inspect
import re
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
SYSTEM = ROOT / "tests/system"
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system", "tests/coverage", "tests/system/runner", "tests/system/mocks")]

import contract as c  # noqa: E402
import scenario_lines  # noqa: E402
import scenarios as mock  # noqa: E402

c.load()

MAX_LINES = 120
# Scenarios flagged when the rule was added or when it learned to see the
# whole rows (their hiding part sits in a helper). The sets only get
# smaller.
HIDES = frozenset((
    "doc_commands", "doc_recipes", "iso_actions", "iso_creds", "iso_envlink",
    "iso_grants", "iso_net", "iso_procs", "iso_sibling", "iso_token",
    "iso_write", "obs_metrics", "up_old_agent_image"))
LONG = frozenset(("agent_deletion_cascades_to_its_sessions", "cmd_concurrent"))
# The number of lines on the day of the rule; a new one raises it.
LINES = 223


_HIDES_CACHE = {}


def _hides_source(source: str) -> list:
    """The hidden parts in one source: hasattr(, || true, and an except
    handler whose whole body is pass. Cached per source text."""
    if source in _HIDES_CACHE:
        return _HIDES_CACHE[source]
    tree = ast.parse(source.lstrip())
    found = [n for n, pattern in (("hasattr", r"\bhasattr\("), ("|| true", r"\|\| *true\b"))
             if re.search(pattern, source)]
    found += ["empty except" for n in ast.walk(tree) if isinstance(n, ast.ExceptHandler)
              and all(isinstance(b, ast.Pass) for b in n.body)]
    _HIDES_CACHE[source] = found
    return found


def _reached(fn) -> list:
    """The source of a function and of every function of the rows it
    reaches, in any module under model/rows."""
    rows = str(SYSTEM / "model/rows")
    todo, seen, out = [fn], set(), []
    while todo:
        f = todo.pop()
        if f in seen:
            continue
        seen.add(f)
        src = inspect.getsource(f)
        out.append(src)
        for name in re.findall(r"\b(\w+)\(", src):
            g = f.__globals__.get(name)
            if inspect.isfunction(g) and (g.__module__ == f.__module__
                                          or g.__code__.co_filename.startswith(rows)):
                todo.append(g)
    return out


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
        bad = {}
        for _, fn in _scenarios():
            found = set()
            for src in _reached(fn):
                found.update(_hides_source(src))
            if found:
                bad[fn.__name__] = sorted(found)
        self.assertEqual({k: v for k, v in bad.items() if k not in HIDES}, {})
        self.assertEqual(HIDES - set(bad), frozenset(), "repaired: take it out of HIDES")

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

    def test_no_line_is_lost(self):
        self.assertEqual(sum(len(lines) for _, _, lines in scenario_lines.GROUPS), LINES,
                         "a line went (only when the product lost it) or came: change LINES")


if __name__ == "__main__":
    unittest.main()
