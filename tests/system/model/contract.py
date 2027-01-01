# Copyright Contributors to the kubeadp project
"""How an area supplies its knowledge; the program makes the cases from it.

An area is one file in model/rows/. It holds rows and small functions and
registers them here:

  Row         one field: the values to try, when a change takes effect, and
              the probe that shows the effect
  @probe      reads the effect from the product: (world, row, value) ->
              (seen, wanted); never the field that was just written
  @driver     one action in one way: (world, **args); the ways of an action
              are used in turn, nobody writes an action twice
  @observer   a context manager that watches while a world lives
  @invariant  (world) -> list of violations, asked after every step
  @scenario   one line of model/scenario_lines.py that rows, faults and
              invariants do not prove: (world, **dimensions)
  @fixture    (world, row) creates what the row's values need in this
              world and returns this world's values (None keeps the
              row's own); the walker calls it on its first visit to the
              row and takes the values through values_of

A world is one set of settings with its objects. The walker creates it, runs
it, changes every row whose object it has, disturbs it, ends and deletes it.
"""
from __future__ import annotations

import functools
import inspect
import keyword
import importlib.util
import sys
import time
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Dict, List, Tuple

NOW, NEXT_RUN, RESTART, REFUSED = "now", "next run", "restart", "refused"
WAYS = ("console", "rest", "cli", "kubectl")


# Fields that the product only shows: reading the shown value is their proof.
# Every other probe has to fail on runner/idle_product.py. A new entry needs
# the consent of the reviewer.
SHOWN_ONLY = frozenset(kind + ".spec." + name for kind, name in (
    ("Agent", "displayName"), ("AgentSession", "displayName"), ("CronJob", "displayName"),
    ("Job", "displayName"), ("Project", "displayName"), ("Project", "description"),
    ("Team", "displayName"), ("Team", "description")))


# Lines whose claim is the storing itself; they pass on the idle product.
STORED_LINES = frozenset((
    "object: is created with the least and with all fields, and reads back equal",
    "object: is changed, and the change is in the cluster"))


# Areas that only a cluster can prove: without one their scenarios may say
# NotClaimed for every world. In every other area that is a missing proof.
CLUSTER_AREAS = frozenset((
    "isolation", "upgrade", "installation", "fault of the cluster",
    "real model"))


class NotClaimed(Exception):
    """A scenario says so when it does not prove its line for the dimensions
    of this world. The point stays open. To return without a proof is a claim."""


@dataclass(frozen=True)
class Row:
    point: str                      # the entry of the catalogue: Agent.spec.suspend
    good: Tuple[Any, ...]           # at least two values: set the first, change to the next
    probe: str
    effect: str                     # NOW, NEXT_RUN, RESTART or REFUSED (cannot change)
    bad: Tuple[Tuple[Any, str], ...] = ()  # (value, text of the refusal); rules of the CRD are
    #                                        tried by the sweep of the rules, not here
    needs: Dict[str, str] = field(default_factory=dict)  # dimensions the world must have

    @property
    def kind(self) -> str:
        return self.point.split(".", 1)[0]

    @property
    def path(self) -> str:
        return self.point.split(".", 1)[1]

    def patch(self, value: Any) -> Dict[str, Any]:
        """The merge patch that sets the value. A `x[]` path part names
        the list the value holds: the patch sets the list at its key and
        stops (a merge patch cannot address list items, and a row whose
        path runs into a list carries the full list as its value)."""
        parts = []
        for part in self.path.split("."):
            if part.endswith("[]"):
                parts.append(part[:-2])
                break
            parts.append(part)
        out: Any = value
        for part in reversed(parts):
            out = {part: out}
        return out


@dataclass
class World:
    """What probes, drivers, invariants and scenarios get."""
    ctx: Any                        # assertions, records and ctx.env (cluster, rest, namespace)
    settings: Dict[str, str]        # dimension -> value, drawn by the planner
    names: Dict[str, str]           # kind -> name of the object of this world
    turn: int = 0                   # position in the turn of the ways
    last_way: str = ""              # the way the last act used (a failed act keeps it)
    notes: Dict[str, Any] = field(default_factory=dict)  # what observers saw

    def get(self, kind: str) -> Dict[str, Any]:
        return self.ctx.env.cluster.get(kind.lower(), self.names[kind], self.ctx.env.namespace) or {}

    def shown(self, kind: str, rest: str = "") -> Dict[str, Any]:
        """What the REST API answers for the object; an error is no answer."""
        code, body = self.ctx.env.rest.get_json(self.url(kind) + rest)
        return body if code == 200 and isinstance(body, dict) else {}

    def url(self, kind: str) -> str:
        return "/api/v1/namespaces/%s/%ss/%s" % (self.ctx.env.namespace, kind.lower(), self.names[kind])

    def act(self, action: str, way: str = "", **args: Any) -> str:
        """Do the action in the next way of the turn (or the named one)."""
        ways = [w for w in WAYS if w in DRIVERS.get(action, {})]
        if not ways:
            raise KeyError("no driver for the action %r" % action)
        way = way or ways[self.turn % len(ways)]
        self.turn += 1
        self.last_way = way  # kept when the driver's check fails and raises
        DRIVERS[action][way](self, **args)
        return way

    @contextmanager
    def fault(self, name: str, make: Callable, undo: Callable, in_effect: Callable,
              seconds: float = 120.0):
        """Break something, for the time of the with-block.

        in_effect() asks the cluster, not the code that broke it, whether the
        fault is there (the pod is gone, the volume is full, the service does
        not answer). Without that the case fails: a fault nobody saw proves
        nothing. undo() runs in every case, and the fault must be over after it."""
        self.ctx.assert_true("fault.%s.not-before" % name, not in_effect(),
                             "the fault is there before it was made")
        try:
            make()
            self.ctx.assert_true("fault.%s.in-effect" % name,
                                 self._becomes(in_effect, True, seconds),
                                 "the fault was made but never seen")
            self.notes.setdefault("faults_seen", []).append(name)
            yield
        finally:
            undo()
        self.ctx.assert_true("fault.%s.over" % name,
                             self._becomes(in_effect, False, seconds),
                             "the fault is still there after it was undone")

    @staticmethod
    def _becomes(ask: Callable, wanted: bool, seconds: float) -> bool:
        end = time.monotonic() + seconds
        while bool(ask()) is not wanted:
            if time.monotonic() > end:
                return False
            time.sleep(2.0)
        return True


ROWS: Dict[str, Row] = {}
PROBES: Dict[str, Callable] = {}
DRIVERS: Dict[str, Dict[str, Callable]] = {}
OBSERVERS: Dict[str, Callable] = {}
INVARIANTS: Dict[str, Callable] = {}
SCENARIOS: Dict[str, Callable] = {}
_GENERATED: List["Row"] = []
UNPROVEN: dict[str, str] = {}  # line -> the part its scenario leaves out
# Fixtures a row needs before the walker changes it: the row's point as the
# key, a callable (world, row) that ensures the object the row points at can
# hold the row's values (a git secret, a context config map, ...). The walker
# calls the fixture on its first visit to the row.
FIXTURES: Dict[str, Callable] = {}


def _add(table: Dict[str, Any], key: str, value: Any) -> Any:
    if key in table:
        raise ValueError("%r is defined twice" % key)
    table[key] = value
    return value


def generated_rows(*rows: Row) -> None:
    """Rows made from a schema. A row that an area wrote for the same point
    knows more about it and wins, whichever file is loaded first."""
    _GENERATED.extend(rows)


def rows(*new: Row) -> None:
    for r in new:
        _add(ROWS, r.point, r)


def probe(name: str) -> Callable:
    return lambda f: _add(PROBES, name, f)


def driver(action: str, way: str) -> Callable:
    return lambda f: _add(DRIVERS.setdefault(action, {}), way, f)


def observer(f: Callable) -> Callable:
    return _add(OBSERVERS, f.__name__, f)


def invariant(f: Callable) -> Callable:
    return _add(INVARIANTS, f.__name__, f)


def scenario(line: str, unproven: str = "") -> Callable:
    """line: "<area>: <line>" as in model/scenario_lines.py, without dimensions.

    The function gets the world and, by name, the dimensions of the line that
    it lists as parameters (engine, runtime, kind ...; "sign-in" is sign_in,
    "from" is from_).
    It returns when the line is proven for them, fails when the product is
    wrong, and raises NotClaimed for what it does not cover.

    unproven names the part of the line the function does not prove yet: the
    case runs and can fail, but the line stays open in the coverage."""
    def bind(fn: Callable) -> Callable:
        if unproven:
            UNPROVEN[line] = unproven
        _add(SCENARIOS, line, functools.partial(_with_dimensions, fn))
        return fn
    return bind


def _with_dimensions(fn: Callable, world: World) -> None:
    dims = {name.replace("-", "_") + "_" * keyword.iskeyword(name): value
            for name, value in world.settings.items()}
    params = inspect.signature(fn).parameters
    fn(world, **{name: dims[name] for name in params if name in dims})


def ignored_dimensions(line: str, dimensions: List[str]) -> List[str]:
    """The dimensions of a line its function neither takes nor reads. The same
    run under another name proves nothing about them (the engine is always used:
    the case runs on it)."""
    fn = SCENARIOS[line].args[0]
    source = inspect.getsource(fn)
    return [d for d in dimensions if d != "engine"
            and not {d.replace("-", "_"), d + "_"} & set(inspect.signature(fn).parameters)
            and 'settings["%s"]' % d not in source and 'settings.get("%s"' % d not in source]


def fixture(*prefixes: str) -> Callable:
    """Register a fixture for every row whose point starts with a prefix.

    The helper runs once per row before the walker proves it: it creates what
    this world needs and RETURNS the values of this world (None keeps the
    row's own values). It never writes a row: Row is frozen and every world
    shares it. The caller keeps the returned values in
    world.notes["fixture_values"] under the row's point; values_of hands them
    out. Offline (env.mode != "real") a fixture only computes values from
    world.notes, so the table test can run every fixture without a cluster.
    """
    def bind(fn: Callable) -> Callable:
        for prefix in prefixes:
            _add(FIXTURES, prefix, fn)
        return fn
    return bind


def fixture_for(row: Row) -> Callable | None:
    """The fixture helper of the row: the longest registered prefix that
    names its point."""
    best = None
    for prefix in FIXTURES:
        if row.point.startswith(prefix) and (best is None or len(prefix) > len(best)):
            best = prefix
    return FIXTURES[best] if best else None


def values_of(world: "World", row: Row) -> Tuple[Any, ...]:
    """The values of this world: what the fixture of the row returned (kept
    in world.notes["fixture_values"] under the row's point), else the row's
    own values."""
    got = world.notes.get("fixture_values", {}).get(row.point)
    return tuple(got) if got is not None else row.good


def prove_row(world: World, row: Row, value: Any, live: bool = False) -> None:
    """The effect of a value; the only place that marks a field as proven.
    A live change (live=True) proves the live_field point as well: the
    stored value is not its proof (the API server stores every valid value),
    the proof is the row's probe seeing the effect with the new value."""
    seen, wanted = PROBES[row.probe](world, row, value)
    world.ctx.prove("crd_field", row.point, seen, wanted, label="%s=%r" % (row.point, value))
    if live:
        world.ctx.prove("live_field", row.point, seen, wanted,
                        label="%s=%r" % (row.point, value))


def broken(world: World) -> List[str]:
    return ["%s: %s" % (n, v) for n, f in sorted(INVARIANTS.items()) for v in f(world)]


def load() -> None:
    """Import every area file once."""
    if ROWS:
        return
    for f in sorted((Path(__file__).parent / "rows").glob("*.py")):
        spec = importlib.util.spec_from_file_location("model_rows_" + f.stem, f)
        module = importlib.util.module_from_spec(spec)
        # One instance per area file: import_module under this name returns
        # the module the tables registered in, never a re-executed copy
        # (a second execution re-registers the rows and invariants).
        sys.modules[spec.name] = module
        spec.loader.exec_module(module)
    rows(*(r for r in _GENERATED if r.point not in ROWS))


def problems(points: List[str], lines: List[str]) -> List[str]:
    """What is wrong with the tables; points and lines come from the catalogue."""
    out, used = [], set()
    for r in ROWS.values():
        used.add(r.probe)
        if r.point not in points:
            out.append("%s: not in the catalogue" % r.point)
        if r.probe not in PROBES:
            out.append("%s: no probe %r" % (r.point, r.probe))
        if r.effect not in (NOW, NEXT_RUN, RESTART, REFUSED):
            out.append("%s: unknown effect %r" % (r.point, r.effect))
        if len(r.good) < 2 or any(a == b for a, b in zip(r.good, r.good[1:])):
            out.append("%s: needs two different values" % r.point)
    out += ["probe %r: no row uses it" % p for p in PROBES if p not in used]
    out += ["scenario %r: no such line" % s for s in SCENARIOS if s not in lines]
    return out
