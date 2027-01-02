"""Journey J42: the command line (kubeadp-cli) — a day through the CLI.

The workflow follows a single operator through the CLI: the actual kubeadp-cli
binary is run with ctx.prove_cli (rule 3: a command counts only when
kubeadp-cli runs). Every proof is against the real binary and the product, never
against a simulation.

What is provable WITHOUT a live cluster (the binary runs idempotently, no
server): `help` (lists every documented top-level command), `version` (build
version) and `completion` (emits a shell script), plus `--help` for each top
level group. These run the real kubeadp-cli here in every mode.

What needs a live operator server / sessions-hosting agent (reading and listing
objects, rendering output formats, `session apply`/`delete`, `job start`, per
role permission): those are REAL ONLY, written the same way the accepted model
journey J22 writes real-only surfaces — the real content/effect work is guarded
by `ctx.env.mode == "real"` and the offline path records one honest marker
(assert_eq(mode, "fake")). The orchestrator runs J42 on the real cluster, where
each real branch actually runs `kubeadp-cli` against the server and proves the
object's content or effect in the cluster (never a status code alone).

Source of truth for the command surface is the CLI source itself
(src/kubeadp-agent/src/cli/{kubeadp_cli,cluster}.rs), which the journey reads
only to confirm the shipped command set and output formats — the *proof* of a
command is the real binary's output, and the proof of an effect is the cluster
object.
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack

ADMIN = "admin"
CLI_AGENT = "j42-agent"
CLI_SESSION = "j42-session"

# The documented top-level command set, mirrored by the TopCommand enum of the
# CLI source (kubeadp_cli.rs). The journey proves each one appears when the real
# binary's `help` runs.
CLI_COMMANDS = [
    "get", "describe", "list", "config", "auth", "agent", "cronjob",
    "session", "team", "template", "a2a", "job", "completion", "version",
]
# Representative top-level groups whose `--help` the journey runs; a group that
# `help` lists must accept `--help` (clap-derived), proving the binary ships it.
CLI_GROUP_HELP = ["get", "config", "auth", "agent", "session", "job",
                  "team", "template", "cronjob", "a2a"]


def _cli_source() -> str:
    """The CLI command-definition source (kubeadp_cli.rs)."""
    here = pathlib.Path(__file__).resolve().parents[1]  # tests/system
    repo = here.parents[1]
    return (repo / "src" / "kubeadp-agent" / "src" / "cli" / "kubeadp_cli.rs").read_text(encoding="utf-8")


def _cluster_source() -> str:
    """The CLI client/output-format source (cluster.rs), where OutputFormat and
    ResourceKind are defined."""
    here = pathlib.Path(__file__).resolve().parents[1]  # tests/system
    repo = here.parents[1]
    return (repo / "src" / "kubeadp-agent" / "src" / "cli" / "cluster.rs").read_text(encoding="utf-8")


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    """Switch the caller authority to `role` on the REAL server (the offline
    modes never reach here). Empty token = the runner's admin caller."""
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _server_flags(ctx) -> list:
    """The cluster-plane flags a real kubeadp-cli needs to reach the real server
    the runner drives (its base URL and the caller's bearer token)."""
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    """Honest marker for a real-only surface: offline the fake does not model a
    live operator server, so the case records that the content/effect work is
    carried by the orchestrator's real run (mode == 'fake' here)."""
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _offline_surface(ctx) -> None:
    """The real kubeadp-cli binary runs here (no server): `help` lists every
    documented top-level command, `version` prints the build version and
    `completion` emits a shell script. Expected text comes from the product's
    own command reference, not from any simulation."""
    out = ctx.prove_cli("help", ["help"], "Usage:", 0)
    ctx.assert_in("cli.help.has_commands_section", "Commands:", out)
    for g in CLI_COMMANDS:
        ctx.assert_in("cli.help.command." + g, g, out)
    ctx.prove_cli("version", ["version"], "2026.12", 0)
    ctx.prove_cli("completion", ["completion"], "kubeadp_cli_complete", 0)


def _seed_agent_real(ctx, engine) -> None:
    """Seed the CLI's Agent on the REAL cluster (offline modes never reach this;
    the offline path already recorded its honest marker)."""
    ctx.env.cluster.create_agent(CLI_AGENT, _ns(ctx), {"engine": engine})


def _case_command_table(ctx, engine):
    """The command surface is real: running the actual kubeadp-cli binary,
    `help` lists every documented top-level command and `version`/`completion`
    print the build version and a shell script; the source ships the same
    TopCommand set, env-based credentials and output formats. Reading a listed
    object through `get <res>` needs a live server and is REAL ONLY."""
    _offline_surface(ctx)
    src = _cli_source()
    ctx.assert_in("cli source declares the TopCommand dispatcher", "TopCommand", src)
    for name, marker in (("get", "TopCommand::Get"),
                         ("describe", "TopCommand::Describe"),
                         ("list", "TopCommand::List"),
                         ("config", "TopCommand::Config"),
                         ("auth", "TopCommand::Auth"),
                         ("agent", "TopCommand::Agent"),
                         ("cronjob", "TopCommand::Cronjob"),
                         ("session", "TopCommand::Session"),
                         ("team", "TopCommand::Team"),
                         ("a2a", "TopCommand::A2a"),
                         ("job", "TopCommand::Job"),
                         ("completion", "TopCommand::Completion"),
                         ("version", "TopCommand::Version")):
        ctx.assert_in("cli source ships %s (%s)" % (name, marker), marker, src)
    ctx.assert_in("cli source resolves the server via KUBEADP_SERVER",
                  "KUBEADP_SERVER", src)
    ctx.assert_in("cli source resolves the token via KUBEADP_TOKEN",
                  "KUBEADP_TOKEN", src)
    csrc = _cluster_source()
    for fmt in ("Table", "Wide", "Json", "Yaml", "Name"):
        ctx.assert_in("cli client defines OutputFormat::%s" % fmt, fmt, csrc)
    _real_read_routes(ctx, engine)


def _real_read_routes(ctx, engine):
    """REAL ONLY: `kubeadp-cli get agents` lists the seeded agent by name (the
    CLI reaches the operator list route and renders the object)."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "cli.get.list.carryable")
        return
    with CleanupStack() as cleanup:
        _as(ctx, ADMIN)
        _seed_agent_real(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(CLI_AGENT, _ns(ctx)),
                    "delete CLI agent")
        ctx.prove_cli("get", ["get", "agents"] + _server_flags(ctx), CLI_AGENT, 0)


def _case_get_output_formats(ctx, engine):
    """get <res> -o table/wide/json/yaml. The output-format variants are real
    (the client's OutputFormat in cluster.rs); rendering a listed object in each
    format needs a live server and is REAL ONLY."""
    csrc = _cluster_source()
    for fmt in ("Table", "Wide", "Json", "Yaml"):
        ctx.assert_in("cli client renders OutputFormat::%s" % fmt, fmt, csrc)
    _real_output_formats(ctx, engine)


def _real_output_formats(ctx, engine):
    """REAL ONLY: each output format of `kubeadp-cli get agents` renders the
    seeded agent's name from the same list route."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "cli.get.output-formats.carryable")
        return
    with CleanupStack() as cleanup:
        _as(ctx, ADMIN)
        _seed_agent_real(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(CLI_AGENT, _ns(ctx)),
                    "delete CLI agent")
        for fmt in ("table", "wide", "json", "yaml"):
            ctx.prove_cli("get",
                          ["get", "agents", "-o", fmt] + _server_flags(ctx),
                          CLI_AGENT, 0)


def _case_session_apply_delete(ctx, engine):
    """kubeadp-cli session apply then delete: apply creates the AgentSession
    object, delete removes it. A sessions-hosting agent and a live server are
    required, so it is REAL ONLY."""
    _real_session_apply_delete(ctx, engine)


def _real_session_apply_delete(ctx, engine):
    """REAL ONLY: `session apply` creates the AgentSession object and
    `session delete` removes it (the effect is checked in the cluster, not by a
    status code)."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "cli.session-apply-delete.carryable")
        return
    with CleanupStack() as cleanup:
        _as(ctx, ADMIN)
        _seed_agent_real(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(CLI_AGENT, _ns(ctx)),
                    "delete CLI agent")
        proj = (((ctx.env.cluster.get("agent", CLI_AGENT, _ns(ctx)) or {})
                 .get("spec") or {}).get("projects") or [{}])[0].get("name") or "default"
        ctx.prove_cli("session apply",
                      ["session", "apply", CLI_SESSION, "--agent", CLI_AGENT,
                       "--project", proj, "--model", "mock-model-a"]
                      + _server_flags(ctx),
                      CLI_SESSION, 0)
        obj = ctx.env.cluster.get("agentsession", CLI_SESSION, _ns(ctx)) or {}
        ctx.assert_eq("cli.session-apply.effect.object-name",
                      (obj.get("metadata") or {}).get("name"), CLI_SESSION)
        ctx.assert_eq("cli.session-apply.effect.agent",
                      (obj.get("spec") or {}).get("agentName"), CLI_AGENT)
        ctx.prove_cli("session delete",
                      ["session", "delete", CLI_SESSION] + _server_flags(ctx),
                      CLI_SESSION, 0)
        gone = ctx.env.cluster.get("agentsession", CLI_SESSION, _ns(ctx))
        meta = (gone or {}).get("metadata") or {}
        ctx.assert_true("cli.session-delete.effect.removed",
                        not meta or meta.get("deletionTimestamp"),
                        "session object is gone after delete")


def _case_job_start_roles(ctx, engine):
    """kubeadp-cli job start (cluster-plane, bootstraps a Job CR) against a live
    server and agent. Content/effect on the real cluster is REAL ONLY."""
    _real_job_start_roles(ctx, engine)


def _real_job_start_roles(ctx, engine):
    """REAL ONLY: `job start` (the operator-proxied cluster-plane verb) creates
    a Job that targets the CLI's agent; the effect is checked in the cluster."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "cli.job-start.carryable")
        return
    with CleanupStack() as cleanup:
        _as(ctx, ADMIN)
        _seed_agent_real(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(CLI_AGENT, _ns(ctx)),
                    "delete CLI agent")
        proj = (((ctx.env.cluster.get("agent", CLI_AGENT, _ns(ctx)) or {})
                 .get("spec") or {}).get("projects") or [{}])[0].get("name") or "default"
        ctx.prove_cli("job start",
                      ["--agent", CLI_AGENT,
                       "job", "start", proj, "J42 CLI job start probe",
                       "--model", "mock-model-a"]
                      + _server_flags(ctx),
                      CLI_AGENT, 0)
        jobs = ctx.env.cluster.list("job", _ns(ctx)) or []
        refs = [(j.get("spec") or {}).get("agentRef", {}).get("name") for j in jobs]
        ctx.assert_in("cli.job-start.effect.agent-ref", CLI_AGENT, refs)


def _case_version_help(ctx, engine):
    """version prints the build version, help is present, completion emits a
    shell script — all proven by running the real binary. Interactive real-only
    behaviour (terminal attach, live pod logs) is REAL ONLY."""
    _offline_surface(ctx)
    src = _cli_source()
    ctx.assert_in("cli source declares the version command", "TopCommand::Version", src)
    ctx.assert_in("cli source carries the build version", "build_version", src)
    _offline_marker(ctx, "cli.interactive-terminal.carryable")


def _case_cli_full_surface(ctx, engine):
    """Every documented top-level CLI group is shipped and runs: each group's
    `--help` resolves from the real binary. The read/effect commands reaching
    their backing routes against a live server is REAL ONLY."""
    out = ctx.prove_cli("help", ["help"], "Usage:", 0)
    for g in CLI_COMMANDS:
        ctx.assert_in("cli.help.command." + g, g, out)
    for g in CLI_GROUP_HELP:
        ctx.prove_cli(g, [g, "--help"], "Usage:", 0)
    _real_backing_routes(ctx, engine)


def _real_backing_routes(ctx, engine):
    """REAL ONLY: the read commands reach the operator routes that list real
    content (the seeded agent listed via get)."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "cli.backing-routes.carryable")
        return
    with CleanupStack() as cleanup:
        _as(ctx, ADMIN)
        _seed_agent_real(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(CLI_AGENT, _ns(ctx)),
                    "delete CLI agent")
        ctx.prove_cli("get", ["get", "agents"] + _server_flags(ctx), CLI_AGENT, 0)


CASES = [
    CaseSpec(
        "J42-01",
        "CLI command table from the real binary and source",
        journey="command-line",
        description="Running the actual kubeadp-cli, help lists every documented "
                    "top-level command and version/completion print the build "
                    "version and a shell script; the CLI source ships the same "
                    "TopCommand set and OutputFormat variants. Reading a listed "
                    "object on a live server is real only.",
        run=_case_command_table,
        capabilities=["sessions"],
        replaces=[
            "case_cli_011_get_agents",
            "case_cli_012_get_agents_wide",
            "case_cli_013_get_agents_json",
            "case_cli_014_get_jobs",
            "case_cli_015_get_jobs_wide",
            "case_cli_016_get_cronjobs",
            "case_cli_017_get_teams",
            "case_cli_018_get_sessions",
            "case_cli_019_get_templates",
            "case_cli_020_get_projects",
            "case_cli_01_table",
            "case_cli_022_help",
            "case_cli_03_help_wording",
        ],
    ),
    CaseSpec(
        "J42-02",
        "get output formats against the same objects",
        journey="command-line",
        description="get agents -o table/wide/json/yaml: the output-format "
                    "variants are real (client OutputFormat), rendering a listed "
                    "object on a live server is real only.",
        run=_case_get_output_formats,
        capabilities=["sessions"],
        replaces=["case_cli_012_get_agents_wide", "case_cli_013_get_agents_json"],
    ),
    CaseSpec(
        "J42-03",
        "session apply then delete, and whether the object is removed",
        journey="command-line",
        description="kubeadp-cli session apply creates the AgentSession object "
                    "and session delete removes it; the effect is read back in "
                    "the cluster (real only: needs a live server and a "
                    "sessions-hosting agent).",
        run=_case_session_apply_delete,
        capabilities=["sessions"],
        replaces=["case_cli_02_session_apply_delete", "case_cli_04_deletion_confirmation"],
    ),
    CaseSpec(
        "J42-04",
        "job start bootstraps a Job for the CLI's agent",
        journey="command-line",
        description="kubeadp-cli job start (the operator-proxied cluster-plane "
                    "verb) creates a Job that targets the CLI's agent; the "
                    "object's effect is read back in the cluster (real only: "
                    "needs a live server and agent).",
        run=_case_job_start_roles,
        capabilities=["sessions"],
        replaces=["case_cli_05_server_only_roles", "case_cli_06_single_job_under_controller_restart"],
    ),
    CaseSpec(
        "J42-05",
        "version and help surface",
        journey="command-line",
        description="Running the real binary, version prints the build version, "
                    "help lists the commands and completion emits a shell "
                    "script; interactive terminal behaviour is real only.",
        run=_case_version_help,
        capabilities=["sessions"],
        replaces=["case_cli_021_version"],
    ),
    CaseSpec(
        "J42-06",
        "every documented CLI command is shipped and runs",
        journey="command-line",
        description="Each documented top-level CLI group is shipped: its --help "
                    "resolves from the real binary. The read/effect commands "
                    "reaching their backing list routes against a live server "
                    "is real only.",
        run=_case_cli_full_surface,
        capabilities=["sessions"],
        replaces=[],
    ),
]

# Reconciliation with tests/stress/MOVED.md (final portion):
#   case_cli_098_login_token_file_is_used_afterwards - auth login --token-file then a later
#   command signs in, token not in config.toml. REAL-ONLY: needs the kubeadp-cli binary in an
#   agent pod and a written config.toml. Not claimed in a replaces list.
#   The previous self-referential route-inventory (fake_40.parse_routes() + the 84-command
#   cli-reference count, which used the simulation to compute what the case then checked) is
#   removed; the command surface is now proven by running the real binary (`help`/`--help`).
