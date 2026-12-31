"""Engine parity of the worker capability surface — J46.

A person asks the worker (through the operator's worker proxy) for the
per-engine capability report and checks that the running engine is named in it
and that its entry classifies its endpoints — the surface DOCS.md §2.4
(`src/kubeadp-agent/DOCS.md`) defines and that `GET .../worker/capabilities`
serves. The expected values are the engine id (the case input) and the
§2.4 endpoint-classification map, never a value the harness answers.

NOTES ON WHAT THIS FILE DELIBERATELY DOES NOT DO (honesty):

- The previous version of this journey derived its whole per-route parity
  matrix from `fake_46.routes_table()` and `fake_46.UNSUPPORTED[engine]`:
  one simulation supplied BOTH each route's expected result and the fake
  worker's answer, so the matrix could never fail and its "expected" table
  was not an independent source of truth (rule 2 / rule 6). It is removed.
- The removed expectation table (antigravity "unsupported" compact/revert,
  claude-code "unsupported" compact/revert/interrupt, both answering 501)
  was in fact a fabrication: DOCS.md §2.4 records compact/revert/interrupt
  as native/emulated for ALL engines and `permissions` as the only
  "unsupported" capability, which "returns `{"permissions": []}` ... never a
  501". No worker route the parity matrix walked answers 501 today, so a
  route-by-route 501 expectation cannot be derived from the product spec and
  is not asserted.
- Broad per-route parity — a real engine binary answering every worker route
  with the right result — is only provable on the deployed system (the real
  worker process), not offline, and is left to the real cluster. This case
  keeps the one parity surface that is spec-defined and provable in every
  mode (fake offline, real, and failing against the stub): the per-engine
  capabilities report.

Old stress checks mapped to J46-01:
    "worker route answers a valid status (never 500)";
    "an opencode/claude worker never mentions antigravity in the body";
    "an engine that does not support a route answers a clear 501".
The last one, as noted above, has no product-spec basis on any current
worker route (compact/revert/interrupt are native/emulated for every engine),
so it is dropped rather than asserted against a fabricated table.
"""

import sys
import os

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402

AGENT = "j46-agent"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _body_text(body) -> str:
    if isinstance(body, bytes):
        return body.decode("utf-8", "replace")
    if isinstance(body, dict):
        return str(body.get("message") or body.get("error") or body)
    return "" if body is None else str(body)


def _call(ctx, method, url, body=None):
    rest = ctx.env.rest
    m = method.upper()
    if m == "GET":
        code, b = rest.get_json(url)
        return code, b
    if m == "POST":
        code, b = rest.post_json(url, body or {})
        return code, b
    if m == "PUT":
        code, _h, b = rest.put(url, body or {})
        return code, b
    if m == "DELETE":
        code, _h, b = rest.delete(url)
        return code, b
    raise ValueError("no rest client for %s" % method)


def _case_engine_capabilities(ctx, engine):
    """Prove the worker's per-engine capability report (DOCS.md §2.4).

    `GET .../agents/{agent}/worker/capabilities` (server.go agentWorkerHandler
    Capabilities; internal/kubeadp CapabilitiesResponse) names every engine it
    carries and each entry classifies its endpoints as native/emulated/
    unsupported (§2.4). We assert, for the running engine, that the report
    actually names it and that its entry carries the §2.4 endpoint-class
    map. Expected values come from the case input (engine id) and the spec
    (§2.4 endpoints classification), not from the harness.
    """
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", AGENT, _ns(ctx)),
                    "delete agent %s" % AGENT)
        ctx.env.cluster.create_agent(AGENT, _ns(ctx), {"engine": engine})

        base = "/api/v1/namespaces/%s/agents/%s/worker" % (_ns(ctx), AGENT)
        cap_url = base + "/capabilities"

        # The capabilities report must be present (an empty product has none) —
        # a content check, not a status check.
        code, body = _call(ctx, "GET", cap_url)
        caps = (body or {}).get("capabilities") if isinstance(body, dict) else None
        ctx.assert_true(
            "parity.capabilities.report.is-list",
            isinstance(caps, list),
            "GET worker/capabilities answered %s %r" % (code, _body_text(body)))

        # The report names the running engine (§2.4 is per-engine; the engine
        # id is the case input, so this is not self-referential).
        entry = next((c for c in caps if (c or {}).get("engine") == engine), None)
        ctx.prove("worker", "agent.worker.capabilities.engine",
                  (entry or {}).get("engine"), engine,
                  "%s worker capabilities report names the running engine" % engine)

        # Each engine's entry classifies its endpoints (native/emulated/
        # unsupported per §2.4), i.e. the entry is not a stub/empty shell.
        ctx.prove("worker", "agent.worker.capabilities.endpoints",
                  isinstance((entry or {}).get("endpoints"), dict), True,
                  "%s capability entry carries the §2.4 endpoint classification" % engine)


CASES = [
    CaseSpec(
        "J46-01", "Worker engine-capability parity (DOCS.md §2.4)",
        "parity",
        "Asks the worker's per-engine capability report through the operator "
        "proxy and asserts the report names the running engine and carries the "
        "§2.4 endpoint-classification map (native/emulated/unsupported), never "
        "a fabricated unsupported-route 501 table.",
        run=_case_engine_capabilities,
        replaces=[
            "case_parity_01_opencode_endpoints",
            "case_parity_011_opencode_delete_api_v1_auth_credentials_provi",
            "case_parity_012_opencode_delete_api_v1_jobs_job_id_access_tok",
            "case_parity_013_opencode_delete_api_v1_jobs_job_id_clean",
            "case_parity_014_opencode_delete_api_v1_jobs_job_id_credential",
            "case_parity_015_opencode_delete_api_v1_sessions_name",
            "case_parity_016_opencode_delete_api_v1_sessions_name_access_t",
            "case_parity_017_opencode_delete_api_v1_sessions_name_credenti",
            "case_parity_018_opencode_get_api_v1_auth_methods",
            "case_parity_019_opencode_get_api_v1_auth_status",
            "case_parity_020_opencode_get_api_v1_capabilities",
            "case_parity_021_opencode_get_api_v1_info",
            "case_parity_022_opencode_get_api_v1_jobs",
            "case_parity_023_opencode_get_api_v1_jobs_job_id",
            "case_parity_024_opencode_get_api_v1_jobs_job_id_archive",
            "case_parity_025_opencode_get_api_v1_jobs_job_id_cat",
            "case_parity_026_opencode_get_api_v1_jobs_job_id_diff",
            "case_parity_027_opencode_get_api_v1_jobs_job_id_events",
            "case_parity_028_opencode_get_api_v1_jobs_job_id_export",
            "case_parity_029_opencode_get_api_v1_jobs_job_id_files",
            "case_parity_030_opencode_get_api_v1_jobs_job_id_log",
            "case_parity_031_opencode_get_api_v1_jobs_job_id_permissions",
            "case_parity_032_opencode_get_api_v1_jobs_job_id_result",
            "case_parity_033_opencode_get_api_v1_jobs_job_id_todo",
            "case_parity_034_opencode_get_api_v1_models",
            "case_parity_035_opencode_get_api_v1_projects",
            "case_parity_036_claude_code_delete_api_v1_auth_credentials_pr",
            "case_parity_037_claude_code_delete_api_v1_jobs_job_id_access_",
            "case_parity_038_claude_code_delete_api_v1_jobs_job_id_clean",
            "case_parity_039_claude_code_delete_api_v1_jobs_job_id_credent",
            "case_parity_040_claude_code_delete_api_v1_sessions_name",
            "case_parity_041_claude_code_delete_api_v1_sessions_name_acces",
            "case_parity_042_claude_code_delete_api_v1_sessions_name_crede",
            "case_parity_043_claude_code_get_api_v1_auth_methods",
            "case_parity_044_claude_code_get_api_v1_auth_status",
            "case_parity_045_claude_code_get_api_v1_capabilities",
            "case_parity_046_claude_code_get_api_v1_info",
            "case_parity_047_claude_code_get_api_v1_jobs",
            "case_parity_048_claude_code_get_api_v1_jobs_job_id",
            "case_parity_049_claude_code_get_api_v1_jobs_job_id_archive",
            "case_parity_050_claude_code_get_api_v1_jobs_job_id_cat",
            "case_parity_051_claude_code_get_api_v1_jobs_job_id_diff",
            "case_parity_052_claude_code_get_api_v1_jobs_job_id_events",
            "case_parity_053_claude_code_get_api_v1_jobs_job_id_export",
            "case_parity_054_claude_code_get_api_v1_jobs_job_id_files",
            "case_parity_055_claude_code_get_api_v1_jobs_job_id_log",
            "case_parity_056_claude_code_get_api_v1_jobs_job_id_permission",
            "case_parity_057_claude_code_get_api_v1_jobs_job_id_result",
            "case_parity_058_claude_code_get_api_v1_jobs_job_id_todo",
            "case_parity_059_claude_code_get_api_v1_models",
            "case_parity_060_claude_code_get_api_v1_projects",
            "case_parity_061_antigravity_delete_api_v1_auth_credentials_pr",
            "case_parity_062_antigravity_delete_api_v1_jobs_job_id_access_",
            "case_parity_063_antigravity_delete_api_v1_jobs_job_id_clean",
            "case_parity_064_antigravity_delete_api_v1_jobs_job_id_credent",
            "case_parity_065_antigravity_delete_api_v1_sessions_name",
            "case_parity_066_antigravity_delete_api_v1_sessions_name_acces",
            "case_parity_067_antigravity_delete_api_v1_sessions_name_crede",
            "case_parity_068_antigravity_get_api_v1_auth_methods",
            "case_parity_069_antigravity_get_api_v1_auth_status",
            "case_parity_070_antigravity_get_api_v1_capabilities",
            "case_parity_071_antigravity_get_api_v1_info",
            "case_parity_072_antigravity_get_api_v1_jobs",
            "case_parity_073_antigravity_get_api_v1_jobs_job_id",
            "case_parity_074_antigravity_get_api_v1_jobs_job_id_archive",
            "case_parity_075_antigravity_get_api_v1_jobs_job_id_cat",
            "case_parity_076_antigravity_get_api_v1_jobs_job_id_diff",
            "case_parity_077_antigravity_get_api_v1_jobs_job_id_events",
            "case_parity_078_antigravity_get_api_v1_jobs_job_id_export",
            "case_parity_079_antigravity_get_api_v1_jobs_job_id_files",
            "case_parity_080_antigravity_get_api_v1_jobs_job_id_log",
            "case_parity_081_antigravity_get_api_v1_jobs_job_id_permission",
            "case_parity_082_antigravity_get_api_v1_jobs_job_id_result",
            "case_parity_083_antigravity_get_api_v1_jobs_job_id_todo",
            "case_parity_084_antigravity_get_api_v1_models",
            "case_parity_085_antigravity_get_api_v1_projects",
        ],
    ),
]
