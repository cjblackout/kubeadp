#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Export one valid REST create object per kind for the Step B UI walk.

Prints one JSON object {kind: {path, body}} — a single create-able object per
kind, every object named `{run}-<kind>` (the walk substitutes the run id) and
references between objects using the same `{run}-` placeholder. Source of truth
is the model: _full_spec/_rest_create_body for the kinds the organisation area
rows (Project/Team/A2APolicy/Role); the remaining kinds (Agent/AgentTemplate/
Job/CronJob/AgentSession) have no model spec, so their spec is written here once
and named with the same placeholder. No copy is checked in; the walk reads the
output (run-real.sh and the self-test) and creates/removes the objects itself.

Usage: export_objects.py            (namespace: default; {run} stays a literal)
"""
import json

from rows.organisation import _full_spec, _rest_create_body, _BASE

P = "{run}-"  # placeholder prefix; the walk fills the real run id
NS = "default"


def main():
    objs = {}
    name_of = lambda k: "%s%s" % (P, k)  # noqa: E731
    # Kinds the model rows (Project/Team/A2APolicy/Role): spec from the model.
    for kind in ("Project", "Team", "A2APolicy", "Role"):
        n = name_of(kind.lower())
        spec = _full_spec(kind)
        objs[kind.lower()] = {
            "path": "/api/v1/namespaces/%s/%s/%s" % (NS, _BASE[kind], n),
            "body": _rest_create_body(kind, n, spec),
        }
    # Kinds the model does not row: a valid spec each, named with the same
    # placeholder so references stay consistent across objects.
    objs["agent"] = {
        "path": "/api/v1/namespaces/%s/agents/%sagent" % (NS, P),
        "body": {"name": "%sagent" % P, "spec": {
            "engine": "opencode", "role": "worker",
            "teamRef": {"name": "%steam" % P},
            "projects": [{"name": "%sproject" % P}],
            "workspaceDir": "/workspace", "hosts": ["jobs", "sessions"]}},
    }
    objs["agenttemplate"] = {
        "path": "/api/v1/namespaces/%s/agenttemplates/%sagenttemplate" % (NS, P),
        "body": {"name": "%sagenttemplate" % P, "spec": {
            "workspaceDir": "/workspace", "teamRef": {"name": "%steam" % P}}},
    }
    job_spec = lambda n: {"displayName": "Walk job",  # noqa: E731
                          "agentRef": {"name": "%sagent" % P},
                          "project": "%sproject" % P}
    objs["job"] = {"path": "/api/v1/namespaces/%s/jobs/%sjob" % (NS, P),
                   "body": {"name": "%sjob" % P, "spec": job_spec(P)}}
    objs["cronjob"] = {"path": "/api/v1/namespaces/%s/cronjobs/%scronjob" % (NS, P),
                       "body": {"name": "%scronjob" % P, "spec": {
                           "schedule": "0 2 * * *",
                           "jobTemplate": {"spec": job_spec(P)}}}}
    objs["agentsession"] = {"path": "/api/v1/namespaces/%s/agentsessions/%sagentsession" % (NS, P),
                            "body": {"name": "%sagentsession" % P, "spec": {
                                "displayName": "Walk session",
                                "agentRef": {"name": "%sagent" % P},
                                "project": "%sproject" % P}}}
    print(json.dumps(objs, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
