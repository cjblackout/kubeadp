# Copyright Contributors to the kubeadp project
"""The console way of the actions: @driver(ACTION, "console").

The console is proven in the browser (tests/system/ui), never by the REST or
kubectl channel: see the console walk (tests/system/ui/lib/walk-console.js)
and its generated table (console-table.json). Each driver here is the model
side of one action done "through the console". A console driver is honest: it
only records the console surface when a console runner (a live browser on the
test cluster) is actually wired into the world's env, and raises with a clear
reason otherwise. A console surface is never marked covered by a driver that
did not drive the console.

The runner wires the console by putting a `console` object on world.ctx.env.
That object drives the browser walk and returns a small result summary:
  {
    "action": "create object",        # the action this driver asked for
    "pages": [...],                   # routes the walk opened (page x role...)
    "controls_used": [...],           # id "<file> <Type>#<n> on <device>"
    "controls_unreached": {...},      # id -> why
    "fields_set": [...],              # "Kind\0spec.path"
    "fields_unreached": {...},        # "Kind\0spec.path" -> why
  }

Every action below maps to the exact generic console operations the console
driver exposes (open the create form, fill every field, save, read the row,
delete with confirmation) so the browser runner performs the same action once
and reports it. Nothing here performs the action itself; without a wired
browser a console driver fails loudly instead of pretending.
"""
from __future__ import annotations

import contract as c

# The object actions a console user performs on every object kind. These are
# the "console" ways of the same actions the rest/cli/kubectl ways perform;
# the walker takes the ways in turn, so each action carries a console way too.
ACTIONS = (
    "create object",
    "change object",
    "read object",
    "delete object",
    "list objects",
    "start session",
)


def _console(world) -> None:
    """The wired console runner, or a clear failure explaining what is needed."""
    console = getattr(getattr(world.ctx, "env", None), "console", None)
    if console is None or not hasattr(console, "act"):
        c.__dict__  # noqa: B018 - keep contract imported for registration side effects
        raise RuntimeError(
            "console driver has no browser: this pod's browser cannot sign in to "
            "the test cluster. The runner must wire world.ctx.env.console to the "
            "console walk (tests/system/ui) so the action is really performed "
            "there; a console surface is never proven without the browser."
        )
    return console


def _act(world, action: str, **args) -> None:
    console = _console(world)
    result = console.act(action, **args)
    if not result or not isinstance(result, dict):
        raise RuntimeError("console runner returned no result for %r" % action)
    # The browser walk already asserts and records its own console surfaces
    # through tests/system/ui (record.js): the controls it used, the fields it
    # set and compared against the cluster, the pages it opened per role. We do
    # NOT invent a coverage prove here (a console surface is only covered by
    # what the browser really did); instead the action's outcome is kept in the
    # world's notes so observers and the final report can name the unreached
    # controls and fields and why.
    world.notes.setdefault("console_actions", {})[action] = {
        "pages": result.get("pages") or [],
        "controls_used": result.get("controls_used") or [],
        "controls_unreached": result.get("controls_unreached") or {},
        "fields_set": result.get("fields_set") or [],
        "fields_unreached": result.get("fields_unreached") or {},
    }


@c.driver("create object", "console")
def console_create(world, kind=None, **args):
    """Open the create form of kind, fill every listed field, save, read back."""
    _act(world, "create object", kind=kind or world.names.get("__kind__", "Agent"), **args)


@c.driver("change object", "console")
def console_change(world, kind=None, **args):
    """Open the edit form, change one field, and only that field changes."""
    _act(world, "change object", kind=kind or world.names.get("__kind__", "Agent"), **args)


@c.driver("read object", "console")
def console_read(world, kind=None, **args):
    """Read the object back through the console (row and detail) and compare."""
    _act(world, "read object", kind=kind or world.names.get("__kind__", "Agent"), **args)


@c.driver("delete object", "console")
def console_delete(world, kind=None, **args):
    """Delete with the confirmation dialog (asks, names the object, can cancel)."""
    _act(world, "delete object", kind=kind or world.names.get("__kind__", "Agent"), **args)


@c.driver("list objects", "console")
def console_list(world, kind=None, **args):
    """Open the list page, sort/filter/page it, and keep on return."""
    _act(world, "list objects", kind=kind or world.names.get("__kind__", "Agent"), **args)


@c.driver("start session", "console")
def console_start_session(world, **args):
    """Start an interactive session from the console and open its terminal."""
    _act(world, "start session", **args)
