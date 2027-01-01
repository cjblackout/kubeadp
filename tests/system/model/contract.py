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
  @scenario   one line of model/scenarios.py that rows, faults and
              invariants do not prove: (world, **dimensions)
  @fixture    (world, row) ensures the row's object can hold the row's
              values; the walker calls it on its first visit to the row

A world is one set of settings with its objects. The walker creates it, runs
it, changes every row whose object it has, disturbs it, ends and deletes it.
"""
from __future__ import annotations

import importlib.util
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Dict, List, Tuple

NOW, NEXT_RUN, RESTART, REFUSED = "now", "next run", "restart", "refused"
WAYS = ("console", "rest", "cli", "kubectl")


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
        """The merge patch that sets the value."""
        out: Any = value
        for part in reversed(self.path.split(".")):
            out = {part: out}
        return out


@dataclass
class World:
    """What probes, drivers, invariants and scenarios get."""
    ctx: Any                        # assertions, records and ctx.env (cluster, rest, namespace)
    settings: Dict[str, str]        # dimension -> value, drawn by the planner
    names: Dict[str, str]           # kind -> name of the object of this world
    turn: int = 0                   # position in the turn of the ways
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
        DRIVERS[action][way](self, **args)
        return way


ROWS: Dict[str, Row] = {}
PROBES: Dict[str, Callable] = {}
DRIVERS: Dict[str, Dict[str, Callable]] = {}
OBSERVERS: Dict[str, Callable] = {}
INVARIANTS: Dict[str, Callable] = {}
SCENARIOS: Dict[str, Callable] = {}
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


def scenario(line: str) -> Callable:
    """line: "<area>: <line>" as in model/scenarios.py, without dimensions."""
    return lambda f: _add(SCENARIOS, line, f)


def fixture(point: str) -> Callable:
    """point: the row's point; (world, row) ensures the row's object can
    hold the row's values before the walker changes it."""
    return lambda f: _add(FIXTURES, point, f)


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
        spec.loader.exec_module(importlib.util.module_from_spec(spec))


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
