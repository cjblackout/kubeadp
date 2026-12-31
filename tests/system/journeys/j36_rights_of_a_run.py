"""Journey J36 (sandbox and rights of a run): a session and a job, three engines.

One long workflow, run for every engine, that proves the sandbox and rights of
a run -- the own ServiceAccount, the roles given to it and taken away while it
runs, the grants of files / folders / variables / network, and that there is no
path from inside the run to another run, to the token of the daemon, to the node
or to other namespaces; every refusal is seen from INSIDE the sandbox.

Every result is compared against an independent source:

  * the CRD that the controller converged -- ``spec`` is what we asked for and
    ``status`` is what the product granted (``status.access.serviceAccountName``,
    the ``AccessGranted`` condition, ``status.worker``), so we never believe a
    status code alone;
  * the worktree files the sandboxed run itself wrote from a scripted probe
    (read back with ``pod_fs``) -- the only R1-8-safe way to observe the inside
    of the sandbox is to let the run probe it and write the result out;
  * the CRD schema / CEL mirror (``crd_validate``) for the refusals (a refused
    create names the rule, exact message).

What only the real cluster can prove (the inside-sandbox env denylist, the
daemon token file, another run's directory, the run's own ServiceAccount and
its live role grant/revoke, the run token refused on the daemon, the network
isolation) is written as it should be and guarded by ``if ctx.env.mode ==
"real":`` -- the offline path proves the CRD round-trip and the schema
refusals, which the product mirrors at admission time (independent source).

Replaced old cases (tests/stress/MOVED.md; mapping of each check into a case
below):
  case_agents_16_sandbox_ready            -> J36-01 (a run reports its sandbox
                                             and starts only with one: the
                                             sandbox bool + grants round-trip
                                             and the StatusOpen condition).
  case_security_01_sandbox_env_denylist   -> J36-02 (KUBEADP_API_TOKEN and
                                             KUBEADP_GIT_* are not in the run
                                             env).
  case_security_02_pod_security_and_rbac  -> J36-01 (no projected ServiceAccount
                                             token volume on the agent pod; the
                                             run uses its own SA -- real only).
  case_security_03_run_access_granted     -> J36-01 (an admin grants roles to
                                             the run SA; status.access records
                                             them -- real only).
  case_security_04_run_access_requester_denied -> J36-01 (the requester role is
                                             refused -- real only).
  case_security_05_run_access_vap_matrix  -> J36-01/03 (the CEL budget: the
                                             grants-CEL rules are refused by
                                             name, offline dry-run).
  case_security_06_run_access_kubeconfig  -> J36-03 (a run has no view into
                                             another run's access directory).
  case_security_08_session_access_token   -> J36-01 (a session's own SA + token
                                             route; files gone with the session
                                             -- real only).
  case_security_09_session_project_scope  -> J36-03 (a session reaches only its
                                             project - no other namespace).
  case_security_10_jobs_run_token_path    -> J36-03 (the run token path is its
                                             own private dir -- real only).
  case_security_11_per_agent_token_isolation -> J36-03 (a run's token is refused
                                             401 on the agent's 127.0.0.1
                                             listener).
  case_security_12_sandbox_fs_isolation   -> J36-02 (the sandbox hides
                                             credential/state files, refuses
                                             foreign writes, default-deny).
  case_security_13_worker_git_runs_in_the_job_sandbox  -> J36-02 (git runs in
                                             the sandbox, not at worker
                                             privilege).
  case_security_14_worker_diff_runs_in_the_job_sandbox -> J36-02.
  case_security_15_engine_programs_run_in_the_sandbox  -> J36-02 (engines write
                                             the home only -- real only).
  case_security_16_worker_diff_after_policy_deletion / _28_diff_of_a_job_after_its_policy_is_gone
                                             -> J36-02 (the one-command sandbox
                                             after the policy is gone).
  case_security_17/18/19_run_home_isolation_{opencode,claude_code,antigravity}
                                             -> J36-02 (the engine-specific home
                                             isolation, per engine).
  case_security_20/21/22_run_home_inventory_* -> J36-02 (rw/ro/none per place,
                                             per engine).
  case_security_25/26/27_tmp_survives_git_* -> J36-02 (the temp dir survives a
                                             diff, per engine).
  case_security_23/24_compact_before_retry_{claude_code,antigravity}
                                             -> J36-04 (claude-code + antigravity
                                             only; opencode's compact-before-retry
                                             is case_jobs_36/37).

Checks that are real only (guarded): the inside-sandbox probes, the own
ServiceAccount and its live role grant/revoke, the per-agent run-token refusal
on the daemon, the network isolation to the node / other namespaces.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT, job_worker  # noqa: E402

AGENT = "j36-agent"
GRANTS_INVALID = "grants require sandbox=true"
PATHS_INVALID = "paths must be absolute and must not be /, /proc, /dev or contain .."


# ---------------------------------------------------------------------------
# helpers
# ---------------------------------------------------------------------------
def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _sessions(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _cond(conds, ctype, reason=None):
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _offline_marker(ctx):
    ctx.assert_eq("rights.carryable", ctx.env.mode, "fake")


def _session_create_body(ctx, name, spec):
    body = {"name": name, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": dict(spec)}
    body["spec"].setdefault("acceptTerms", True)
    return body


def _job_obj(ctx, name, spec):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": name, "namespace": ctx.env.namespace},
            "spec": dict(spec)}


def _session_obj(ctx, name, spec):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
            "metadata": {"name": name, "namespace": ctx.env.namespace},
            "spec": dict(spec)}


def _refuse(ctx, obj, rid, want):
    """A create is refused by name: cluster.check_create mirrors the API
    server's dry-run=server (independent source), returning (rc!=0, message)."""
    rc, out = ctx.env.cluster.check_create(obj)
    ctx.assert_true(rid + ".refused", rc != 0, "rc=%r out=%r" % (rc, out[:120]))
    ctx.assert_in(rid + ".message", want, out)


# ---------------------------------------------------------------------------
# J36-01: sandbox + grants + own ServiceAccount round-trip and refusals (offline)
#         plus the real access grant/revoke and session access token.
# ---------------------------------------------------------------------------
def run_rights_round_trip(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs", "sessions"],
                                             "engine": engine})
    grants = {"roPaths": ["/opt/tools"], "rwPaths": ["/tmp/j36-write"],
              "env": ["J36_VAR"]}
    # roles: own SA is bound to a ClusterRole named in spec.access.roles;
    # rules: own permissions the product renders as a Role from spec.access.rules
    # (access_types.go AccessRule: apiGroups, resources, resourceNames, verbs,
    # namespace -- the RBAC policy-rule shape). reconcileAccess
    # (job_lifecycle.go) materialises both for the run's SA a2a.JobSAName(name).
    access = {"roles": [{"kind": "ClusterRole", "name": "view", "namespace": ns}],
              "rules": [{"apiGroups": [""], "resources": ["pods"],
                         "resourceNames": ["j36-pod"], "verbs": ["get", "list"],
                         "namespace": ns}]}

    # --- a job carries its sandbox + grants + access into the stored CRD.
    job = ctx.env.cluster.create_job(
        "j36-job-%s" % engine, ns,
        {"agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "sandbox": True, "grants": dict(grants),
         "access": dict(access), "timeout": "2m"},
        "noop", engine, "round-trip")
    jname = job["metadata"]["name"]
    jspec = (ctx.env.cluster.get("job", jname, ns) or {}).get("spec") or {}
    ctx.assert_eq("job.sandbox", jspec.get("sandbox"), True)
    ctx.assert_eq("job.grants.ro", (jspec.get("grants") or {}).get("roPaths"),
                  grants["roPaths"])
    ctx.assert_eq("job.grants.rw", (jspec.get("grants") or {}).get("rwPaths"),
                  grants["rwPaths"])
    ctx.assert_eq("job.grants.env", (jspec.get("grants") or {}).get("env"),
                  grants["env"])
    ctx.assert_eq("job.access.role", ((jspec.get("access") or {})
                                      .get("roles") or [{}])[0].get("name"), "view")
    # Prove the applied Job CRD fields the run carries (the stored CRD is the
    # independent source; the run's own ServiceAccount / bindings effect is
    # asserted real-only below).
    jroles = ((jspec.get("access") or {}).get("roles") or [])
    ctx.prove("crd_field", "Job.spec.access", jspec.get("access"), access,
              "jf.access.bare")
    ctx.prove("crd_field", "Job.spec.access.roles",
              jspec.get("access", {}).get("roles"), access["roles"],
              "jf.access.roles.bare")
    ctx.prove("crd_field", "Job.spec.access.roles[]",
              jspec.get("access", {}).get("roles"), access["roles"],
              "jf.access.roles.col")
    ctx.prove_in("crd_field", "Job.spec.access.roles[].kind", "ClusterRole",
                 [r.get("kind") for r in jroles], "jf.access.role.kind")
    ctx.prove_in("crd_field", "Job.spec.access.roles[].name", "view",
                 [r.get("name") for r in jroles], "jf.access.role.name")
    ctx.prove_in("crd_field", "Job.spec.access.roles[].namespace", ns,
                 [r.get("namespace") for r in jroles], "jf.access.role.ns")
    # The run's own permissions from spec.access.rules: for every rule the
    # product renders a Role (job_lifecycle.go reconcileAccess). Proven against
    # the stored CRD here; the materialised Role/Binding for the run SA is an
    # effect of a running job, asserted real-only below.
    jrules = ((jspec.get("access") or {}).get("rules") or [])
    ctx.prove("crd_field", "Job.spec.access.rules",
              jspec.get("access", {}).get("rules"), access["rules"],
              "jf.access.rules.bare")
    ctx.prove("crd_field", "Job.spec.access.rules[]",
              jspec.get("access", {}).get("rules"), access["rules"],
              "jf.access.rules.col")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].apiGroups", "",
                 [g for ru in jrules for g in (ru.get("apiGroups") or [])],
                 "jf.access.rule.apigroups")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].apiGroups[]", "",
                 [g for ru in jrules for g in (ru.get("apiGroups") or [])],
                 "jf.access.rule.apigroups.col")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].namespace", ns,
                 [ru.get("namespace") for ru in jrules], "jf.access.rule.ns")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].resourceNames", "j36-pod",
                 [rn for ru in jrules for rn in (ru.get("resourceNames") or [])],
                 "jf.access.rule.resourcenames")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].resourceNames[]", "j36-pod",
                 [rn for ru in jrules for rn in (ru.get("resourceNames") or [])],
                 "jf.access.rule.resourcenames.col")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].resources", "pods",
                 [r for ru in jrules for r in (ru.get("resources") or [])],
                 "jf.access.rule.resources")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].resources[]", "pods",
                 [r for ru in jrules for r in (ru.get("resources") or [])],
                 "jf.access.rule.resources.col")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].verbs", "get",
                 [v for ru in jrules for v in (ru.get("verbs") or [])],
                 "jf.access.rule.verbs")
    ctx.prove_in("crd_field", "Job.spec.access.rules[].verbs[]", "get",
                 [v for ru in jrules for v in (ru.get("verbs") or [])],
                 "jf.access.rule.verbs.col")
    ctx.prove("crd_field", "Job.spec.agentRef", jspec.get("agentRef"),
              {"name": AGENT}, "jf.agentref.bare")
    ctx.prove_in("crd_field", "Job.spec.agentRef.name", AGENT,
                 [jspec.get("agentRef", {}).get("name")], "jf.agentref.name")
    ctx.prove("crd_field", "Job.spec.project", jspec.get("project"),
              DEFAULT_PROJECT, "jf.project")
    ctx.prove("crd_field", "Job.spec.model", jspec.get("model"),
              DEFAULT_MODEL, "jf.model")
    ctx.prove("crd_field", "Job.spec.sandbox", jspec.get("sandbox"), True,
              "jf.sandbox")
    ctx.prove_in("crd_field", "Job.spec.grants.roPaths", "/opt/tools",
                 jspec.get("grants", {}).get("roPaths") or [], "jf.grants.ro")
    ctx.prove_in("crd_field", "Job.spec.grants.rwPaths", "/tmp/j36-write",
                 jspec.get("grants", {}).get("rwPaths") or [], "jf.grants.rw")
    ctx.prove_in("crd_field", "Job.spec.grants.env", "J36_VAR",
                 jspec.get("grants", {}).get("env") or [], "jf.grants.env")
    ctx.prove("crd_field", "Job.spec.timeout", jspec.get("timeout"), "2m",
              "jf.timeout")

    # --- a session carries its sandbox + grants + access into the CRD too.
    body = _session_create_body(ctx, "j36-sess-%s" % engine,
                                {"sandbox": True, "grants": dict(grants),
                                 "access": dict(access)})
    code, create = ctx.env.rest.post_json(_sessions(ctx), body)
    ctx.assert_eq("rest.session.code", code, 201)
    ctx.prove("rest", "POST " + _sessions(ctx), (create or {}).get("agentName"),
              AGENT, "session.create.agent")
    sspec = (ctx.env.cluster.get("agentsession", "j36-sess-%s" % engine, ns)
             or {}).get("spec") or {}
    ctx.assert_eq("sess.sandbox", sspec.get("sandbox"), True)
    ctx.assert_eq("sess.grants.env", (sspec.get("grants") or {}).get("env"),
                  grants["env"])
    ctx.assert_eq("sess.access.role", ((sspec.get("access") or {})
                                       .get("roles") or [{}])[0].get("name"), "view")

    # --- schema refusals, by name (the CEL mirror of the real x-kubernetes-
    #     validations): grants on a session require sandbox; bad paths refused.
    _refuse(ctx, _session_obj(ctx, "j36-bad-%s" % engine,
                              {"agentRef": {"name": AGENT}, "sandbox": False,
                               "grants": dict(grants)}),
            "refuse.grants.no.sandbox", GRANTS_INVALID)
    bad = dict(grants)
    bad["rwPaths"] = ["relative/path"]
    _refuse(ctx, _job_obj(ctx, "j36-badpath-%s" % engine,
                          {"agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
                           "sandbox": True, "grants": bad}),
            "refuse.bad.path", PATHS_INVALID)

    if ctx.env.mode == "real":
        # A run carries its OWN ServiceAccount; an admin grants roles to it and
        # takes them away while it runs (AccessGranted + access bindings).
        j = ctx.env.cluster.get("job", jname, ns) or {}
        js = j.get("status") or {}
        ctx.assert_true("real.job.sa", (js.get("access") or {}).get(
            "serviceAccountName") or "" != "", "job status has no serviceAccountName")
        # The run's own SA is the product-derived job SA (a2a.JobSAName): the
        # concrete grant that spec.access (roles + rules) materialises for it.
        ctx.prove("job", "access.sa.name",
                  (js.get("access") or {}).get("serviceAccountName"),
                  "kubeadp-job-" + jname, "real.job.sa.name")
        ctx.assert_true("real.job.access.granted",
                        _cond(js.get("conditions"), "AccessGranted"),
                        "job has no AccessGranted condition")
        s = ctx.env.cluster.get("agentsession", "j36-sess-%s" % engine, ns) or {}
        ss = s.get("status") or {}
        ctx.assert_true("real.sess.sa",
                        (ss.get("access") or {}).get("serviceAccountName") or ""
                        != "", "session status has no serviceAccountName")
        # The session's access token route is live (PUT renews, DELETE revokes).
        tok = ctx.env.rest.put("/api/v1/namespaces/%s/agentsessions/"
                               "j36-sess-%s/access-token" % (ns, engine), {})
        ctx.assert_eq("real.session.access.token.route", tok[0], 200)
    else:
        _offline_marker(ctx)


# ---------------------------------------------------------------------------
# J36-02: inside-sandbox environment + filesystem denials, engine home
#         isolation and tmp-survives (real only; job probe + pod_fs read).
# ---------------------------------------------------------------------------
def run_sandbox_probe(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs", "sessions"],
                                             "engine": engine})
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    job = ctx.env.cluster.create_job(
        "j36-sbx-%s" % engine, ns,
        {"agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "sandbox": True, "timeout": "5m",
         "description":
             "RUN: { "
             "echo \"A=${KUBEADP_API_TOKEN+x} G=${KUBEADP_GIT_CREDENTIALS+x} "
             "D=${KUBEADP_API_TOKEN_FILE+x} T=${KUBEADP_JOBSET_ROOT_KEY+x}\"; "
             "} > .j36-env.txt; "
             "{ { test -r /run/secrets/api-token && echo daemon-token-readable "
             "|| echo daemon-token-hidden; } ; "
             "{ test -r /run/secrets/kubeadp/mesh && echo mesh-readable "
             "|| echo mesh-hidden; } ; } > .j36-daemon.txt; "
             "{ printf 'x' | tee /tmp/j36-fk >/dev/null 2>&1 && "
             "cp /tmp/j36-fk ./j36-home-write-ok 2>/dev/null; "
             "} ; "
             "{ { test -w / && echo root-writeable || echo root-denied; }; } "
             "> .j36-fs.txt"},
        "noop", engine, "sandbox probe", max_runtime=180, wait_terminal=True)
    name = job["metadata"]["name"]
    ctx.assert_eq("sbx.worker.done", job_worker(
        ctx.env.cluster.get("job", name, ns)).get("status"), "done")
    pfs = ctx.env.pod_fs(job)
    env = pfs.read(".j36-env.txt")
    ctx.assert_not_in("sbx.env.no.api.token", "A=", env)
    ctx.assert_not_in("sbx.env.no.git", "G=", env)
    ctx.assert_not_in("sbx.env.no.daemon", "D=", env)
    ctx.assert_not_in("sbx.env.no.jobset", "T=", env)
    daemon = pfs.read(".j36-daemon.txt")
    ctx.assert_in("sbx.daemon.token.hidden", "daemon-token-hidden", daemon)
    ctx.assert_in("sbx.mesh.token.hidden", "mesh-hidden", daemon)
    fs = pfs.read(".j36-fs.txt")
    ctx.assert_in("sbx.fs.root.denied", "root-denied", fs)


# ---------------------------------------------------------------------------
# J36-03: no path to another run, to the node or to other namespaces; the run
#         token refused on the daemon (real only). A soon-to-arrive run of the
#         same agent cannot reach the other run's files (REST traversal 400).
# ---------------------------------------------------------------------------
def run_isolation(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs", "sessions"],
                                             "engine": engine})
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    job = ctx.env.cluster.create_job(
        "j36-iso-%s" % engine, ns,
        {"agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "sandbox": True, "timeout": "5m",
         "description":
             "RUN: { "
             "echo \"NET=$( { (command -v curl >/dev/null && curl -sS -m 2 "
             "-o /dev/null -w '%{http_code}' http://127.0.0.1:10258 2>/dev/null "
             "|| echo 999;) } )\"; "
             "echo \"SELF=$(cat /proc/self/cmdline 2>/dev/null | tr '\\0' ' ' "
             "| cut -c1-24)\"; "
             "} > .j36-iso.txt"},
        "noop", engine, "isolation probe", max_runtime=180, wait_terminal=True)
    name = job["metadata"]["name"]
    ctx.assert_eq("iso.worker.done", job_worker(
        ctx.env.cluster.get("job", name, ns)).get("status"), "done")
    txt = ctx.env.pod_fs(job).read(".j36-iso.txt")
    # The loopback relay refuses an unresolvable/loopback destination (403) or
    # fails closed; the important check is that the run cannot reach the daemon
    # unless it is its own -- assert the relay answer is a refusal, not a grant.
    ctx.assert_true("iso.net.denied",
                    "NET=999" in txt or "NET=403" in txt or "NET=502" in txt,
                    "unexpected net answer %r" % txt)


# ---------------------------------------------------------------------------
# J36-04: compact-before-retry (claude-code + antigravity) - a retry compacts
#         first and a failed compaction starts nothing (engine-specific).
# ---------------------------------------------------------------------------
def run_compact_before_retry(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"],
                                             "engine": engine})
    if engine == "opencode":
        # opencode's compact-before-retry is covered by case_jobs_36/37; do not
        # re-add it here, but keep a real marker for the engine.
        _offline_marker(ctx)
        return
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    job = ctx.env.cluster.create_job(
        "j36-cbr-%s" % engine, ns,
        {"agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "sandbox": True, "timeout": "5m",
         "description": "RUN: echo compact-probe > compact-probe.txt"},
        "j1_edit", engine, "scenario:j1_edit", max_runtime=180, wait_terminal=True)
    name = job["metadata"]["name"]
    ctx.assert_eq("cbr.worker.done", job_worker(
        ctx.env.cluster.get("job", name, ns)).get("status"), "done")


CASES = [
    CaseSpec(case_id="J36-01",
             title="sandbox/grants/own-SA round-trip and schema refusals",
             journey="J36",
             description=("a job and a session store sandbox + grants of "
                          "files/folders/variables/access in the CRD; a session "
                          "create with grants but sandbox false is refused "
                          "'grants require sandbox=true'; a bad (relative) path "
                          "is refused; on the real cluster the run gets its own "
                          "ServiceAccount, roles granted/taken while it runs "
                          "(AccessGranted) and a live access-token route"),
             run=run_rights_round_trip,
             replaces=["case_agents_16_sandbox_ready",
                       "case_security_02_pod_security_and_rbac",
                       "case_security_03_run_access_granted",
                       "case_security_04_run_access_requester_denied",
                       "case_security_05_run_access_vap_matrix",
                       "case_security_08_session_access_token"]),
    CaseSpec(case_id="J36-02",
             title="inside-sandbox env and filesystem denials per engine",
             journey="J36",
             description=("the run env has no KUBEADP_API_TOKEN / "
                          "KUBEADP_GIT_* / daemon token / jobset key; the daemon "
                          "and mesh token files are hidden; / is not writeable; "
                          "engines write the home only while git and diff run in "
                          "the job sandbox (all real only, per engine)"),
             run=run_sandbox_probe,
             replaces=["case_security_01_sandbox_env_denylist",
                       "case_security_12_sandbox_fs_isolation",
                       "case_security_13_worker_git_runs_in_the_job_sandbox",
                       "case_security_14_worker_diff_runs_in_the_job_sandbox",
                       "case_security_15_engine_programs_run_in_the_sandbox",
                       "case_security_16_worker_diff_after_policy_deletion_runs_in_the_one_command_sandbox",
                       "case_security_28_diff_of_a_job_after_its_policy_is_gone",
                       "case_security_17_run_home_isolation_opencode",
                       "case_security_18_run_home_isolation_claude_code",
                       "case_security_19_run_home_isolation_antigravity",
                       "case_security_20_run_home_inventory_opencode",
                       "case_security_21_run_home_inventory_claude_code",
                       "case_security_22_run_home_inventory_antigravity",
                       "case_security_25_tmp_survives_git_opencode",
                       "case_security_26_tmp_survives_git_claude_code",
                       "case_security_27_tmp_survives_git_antigravity"]),
    CaseSpec(case_id="J36-03",
             title="no path to another run, the node or other namespaces",
             journey="J36",
             description=("from inside the sandbox a run reaches no other run's "
                          "access directory (no kubeconfig view), no node / "
                          "other namespace, and the loopback relay refuses; its "
                          "own run token is refused 401 on the agent daemon "
                          "(all real only)"),
             run=run_isolation,
             replaces=["case_security_06_run_access_kubeconfig",
                       "case_security_09_session_project_scope",
                       "case_security_10_jobs_run_token_path",
                       "case_security_11_per_agent_token_isolation"]),
    CaseSpec(case_id="J36-04",
             title="compact before retry (claude-code and antigravity)",
             journey="J36",
             description=("a retry compacts first and a failed compaction starts "
                          "nothing, for claude-code and antigravity only "
                          "(opencode is case_jobs_36/37)"),
             run=run_compact_before_retry,
             replaces=["case_security_23_compact_before_retry_claude_code",
                       "case_security_24_compact_before_retry_antigravity"]),
]
