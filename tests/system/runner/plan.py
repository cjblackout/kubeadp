# Copyright Contributors to the kubeadp project
"""The pair plan: draw the still-open dimension pairs into run settings.

The coverage records say which dimension value pairs the passing cases
already carried. The plan draws the OPEN pairs that a stored object can
carry (SETTABLE in the model) into "slots" - one slot is the settings of
ONE run (its project, template, agent, job, session and cron job). Pairs
merge into a slot when the slot does not already hold a different value
for the same dimension; the sweep journey turns each slot into objects,
so one run records every pair its settings contain.
"""
from __future__ import annotations

import glob
import json
import os
import random
import sys

_MODEL = None


def model():
    """The dimensions module (tests/system/model)."""
    global _MODEL
    if _MODEL is None:
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                            os.pardir, "model")
        if path not in sys.path:
            sys.path.insert(0, path)
        import dimensions
        _MODEL = dimensions
    return _MODEL


def covered_pairs(record_dirs):
    cov = set()
    for d in record_dirs or ():
        for p in glob.glob(os.path.join(d, "*.json")):
            try:
                with open(p) as fh:
                    data = json.load(fh)
            except (OSError, ValueError):
                continue
            c = data.get("covered") or {}
            cov.update(c.get("pair") or [])
    return cov


def draw(seed: int, record_dirs, max_slots: int = 48):
    """Slots for the sweep: open, settable pairs merged into as few runs
    as the values allow. Deterministic for one seed and one coverage
    state."""
    dims = model()
    allowed = set(dims.allowed_pairs())
    cov = covered_pairs(record_dirs)
    open_pairs = sorted(allowed - cov)
    rng = random.Random(seed)
    rng.shuffle(open_pairs)

    settable = dims.SETTABLE
    # A value the object carries by OMITTING the field (the product's
    # effective default, ABSENT_DEFAULTS) is also placeable: the slot
    # simply does not set the dimension, spec_patch ignores it, and the
    # recorded run carries the default value next to its other settings.
    absent = getattr(dims, "ABSENT_DEFAULTS", {})

    def settable_pair(pair):
        sides = [v.split("=", 1) for v in pair.split("+")]
        # A jobs-only agent takes no session object, so no run records a
        # session dimension next to hosts=jobs (the refusals of J16/J21
        # prove the hosting rule itself).
        if any(d == "hosts" and v == "jobs" for d, v in sides) and any(
                d in session_dims for d, _ in sides):
            return False
        for dim, val in sides:
            if val in settable.get(dim, ()):
                continue
            if val == absent.get(dim):
                continue
            return False
        return True

    session_dims = {"access-of-run", "remote-control", "session-share"}

    def fits(slot, dim, val):
        if dim in slot and slot[dim] != val:
            return False
        if dim == "hosts" and val == "jobs" and any(
                sd in slot for sd in session_dims):
            return False
        if dim in session_dims and slot.get("hosts", "both") == "jobs":
            return False
        # CEL grants-require-sandbox: path grants only run in a sandbox,
        # so a slot that grants paths enables the sandbox with them.
        if dim == "sandbox-access" and val != "none" and slot.get(
                "sandbox", "off") != "on":
            return False
        if dim == "sandbox" and val == "off" and slot.get(
                "sandbox-access", "none") not in (None, "none"):
            return False
        # A deletion policy only exists on a persisted agent: with
        # persistence off the CRD carries no deletion policy at all.
        if dim == "deletion-policy" and slot.get(
                "persistence", "off") != "on":
            return False
        if dim == "persistence" and val == "off" and \
                "deletion-policy" in slot:
            return False
        return True

    def settle(slot):
        """Complete the settings a value needs (grants need a sandbox)."""
        if slot.get("sandbox-access", "none") != "none":
            slot.setdefault("sandbox", "on")
        if "deletion-policy" in slot:
            slot.setdefault("persistence", "on")
        return slot

    slots = []
    for pair in open_pairs:
        if not settable_pair(pair):
            continue
        parts = [tuple(x.split("=", 1)) for x in pair.split("+")]
        placed = False
        for slot in slots:
            if all(fits(slot, d, v) for d, v in parts):
                for d, v in parts:
                    slot[d] = v
                settle(slot)
                placed = True
                break
        if not placed and len(slots) < max_slots:
            slot = dict(parts)
            if any(d in session_dims for d, _ in parts):
                slot.setdefault("hosts", "sessions")
            slots.append(settle(slot))
    return slots


def sequences(slots, steps: int = 3):
    """Group the slots into sequences of changes a user makes: each next
    step keeps most of the previous step's settings and changes a few
    dimensions (the merge-patch the user issues between two runs). The
    project and agent of one sequence are created once and reused by
    every step, so a sequence of three steps costs three runs, not
    three stacks."""
    remaining = sorted((dict(s) for s in slots),
                       key=lambda s: sorted(s.items()))
    out = []
    while remaining:
        seq = [remaining.pop(0)]
        while len(seq) < steps and remaining:
            cur = seq[-1]
            best_i, best_overlap = 0, -1
            for i, s in enumerate(remaining):
                shared = sum(1 for d, v in s.items() if cur.get(d) == v)
                if shared > best_overlap:
                    best_i, best_overlap = i, shared
            seq.append(remaining.pop(best_i))
        out.append(seq)
    return out
