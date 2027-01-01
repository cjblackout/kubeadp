# Copyright Contributors to the kubeadp project
"""The no-place fields of the live area, and who reads them in the code.

A spec field with no place (``live_arrivals`` says it is behaviour) still has
an effect: some reader in the Go or the Rust code reads it and acts on it.
This file finds that reader **by program** - it searches the code for who
reads the field - and gives the field the place where that reader puts the
effect. The place is decided by the reader (the file that reads the field
drives a known object), not by a table over the first part of the path. A
field with no reader at all is a finding: a field without effect.

Run it to print the list, one field per line, with its reader, its place and
its probe (or the finding and the command that shows it):

    python3 tests/system/model/rows/live_classes.py

It reads the repository and writes nothing; it registers no rows or probes, so
loading it into the contract is harmless.
"""
from __future__ import annotations

import subprocess
import sys
from collections import Counter
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests" / "coverage"))
import live_arrivals as la  # noqa: E402

_REPO = Path(__file__).resolve().parents[4]
_KINDS = ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Team",
          "Job", "A2APolicy")

# Where the file that reads a field drives the effect, by the reader's
# location in the code. The reader in the agent's server builder drives the
# server (a Deployment, an environment variable, a mount); the one in the job
# controller drives the job's conditions and status; the one in the cronjob
# controller the CronJob; the one in the REST server the console and the CLI;
# the one in the agent daemon the run itself.
_READERS = (
    (("internal/controller/pod_builder.go",
      "internal/controller/worker_sync.go",
      "internal/controller/template_merge.go",
      "internal/controller/mount_visibility.go",
      "internal/controller/repo_sync.go",
      "internal/controller/git_host_auth.go"),
     "the agent's server (its Deployment, environment or mounts)",
     "live_deployment"),
    (("internal/controller/job_controller.go",
      "internal/controller/job_state.go",
      "internal/controller/job_direct_submit.go"),
     "the job's conditions and status",
     "live_daemon_answer"),
    (("internal/controller/cronjob_controller.go",),
     "the CronJob it makes",
     "live_daemon_answer"),
    (("internal/server/",),
     "the console and the CLI (the object's REST view)",
     None),
    (("src/kubeadp-agent/",),
     "the run itself in the agent (its process, files and memory)",
     "live_daemon_answer"),
)


def _pascal(top: str) -> str:
    return "".join(p[:1].upper() + p[1:] for p in top.split("[]")[0].split("_"))


def _go_names(point: str):
    """The names the code uses for the field: its Go struct field and the JSON
    key it is stored under, for the top-level spec field the point lives in."""
    top = point.split(".")[1]
    base = top.split("[]")[0]
    return _pascal(base), base


def _grep(pattern: str, globs, dirs):
    try:
        out = subprocess.run(
            ["grep", "-rln", "--", pattern] + globs + dirs,
            cwd=str(_REPO), capture_output=True, text=True, timeout=60).stdout
    except (OSError, subprocess.SubprocessError):
        return []
    return [l for l in out.splitlines() if l.strip()]


def _readers(kind: str, point: str):
    """The files in the code that read the field (its Go name in the Go code,
    its JSON key in the Rust code)."""
    go_name, json_name = _go_names(point)
    files = set(_grep("Spec.%s" % go_name, ["*.go"],
                      ["api", "internal", "cmd"]))
    files |= set(_grep("spec.%s" % json_name, ["*.rs"],
                       ["src/kubeadp-agent"]))
    files |= set(_grep('"%s"' % json_name, ["*.go"],
                       ["api", "internal"]))
    return sorted(files)


def _place(files):
    """The place where the readers put the effect, from where they live.

    The controller's object is the effect; the REST view that also shows the
    field is not. So the primary place is the first non-view one, and the view
    only when nothing else reads the field."""
    where = []
    probe = None
    for f in files:
        for prefixes, place, p in _READERS:
            if any(f.startswith(pref) for pref in prefixes):
                if place not in where:
                    where.append(place)
                if p and probe is None:
                    probe = p
                break
    if not where:
        return "the code that reads it (see the reader files)", None
    for w in where:
        if "REST view" not in w:
            return w, probe
    return where[0], probe


def no_place_fields():
    """Every no-place field of the live kinds, with its reader, its place and
    its probe - or the finding that it has no reader at all."""
    import importlib.util
    spec = importlib.util.spec_from_file_location(
        "surfaces", str(_REPO / "tests" / "coverage" / "surfaces.py"))
    surfaces = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(surfaces)
    out = []
    for kind in _KINDS:
        crd = next(d for d in surfaces.load_crds() if d["kind"] == kind)
        for point in crd["spec_field_paths"]:
            if point == "spec" or la.place_for(kind, point)[0] != la.BEHAVIOUR:
                continue
            files = _readers(kind, point)
            if files:
                place, probe = _place(files)
                out.append((kind, point, place, probe, files))
            else:
                out.append((kind, point, "no reader in the Go or Rust code",
                            None, []))
    return out


def summary():
    rows = no_place_fields()
    by_place = Counter()
    findings = []
    for kind, point, place, probe, files in rows:
        by_place[place] += 1
        if not files:
            findings.append((kind, point))
    return len(rows), by_place, findings


def main():
    total, by_place, findings = summary()
    print("the no-place fields of the live area: %d" % total)
    print()
    print("by the place their reader puts them:")
    for place, n in by_place.most_common():
        print("  %-55s %d" % (place[:55], n))
    print()
    if findings:
        print("the fields with no reader at all (a field without effect): "
              "%d" % len(findings))
        for kind, point in findings:
            go, js = _go_names(point)
            print("  %s.%s  -  grep -rn 'Spec.%s' api internal cmd; "
                  "grep -rn 'spec.%s' src/kubeadp-agent"
                  % (kind, point, go, js))
    else:
        print("every no-place field has a reader in the code.")


if __name__ == "__main__":
    main()
