#!/usr/bin/env python3
"""Extract behavioural contracts from src/kubeadp-agent and docker/.

Deterministic, read-only, standard-library only. Run from the repository root:
    python3 consolidation/rust/contracts/extract.py
"""
from __future__ import annotations

import json
import os
import re
from pathlib import Path

ROOT = Path("src/kubeadp-agent")
SRC = ROOT / "src"
OUT = Path("consolidation/rust/contracts")


def read_text(path: Path) -> str:
    return path.read_text(encoding="utf-8", errors="replace")


def strip_cfg_test(text: str) -> str:
    """Return text excluding top-level #[cfg(test)] mod blocks."""
    lines = text.splitlines()
    out = []
    i = 0
    n = len(lines)
    while i < n:
        if re.match(r"^\s*#\[cfg\(.*test.*\)\]", lines[i]):
            j = i
            found_brace = False
            while j < n and j <= i + 5:
                if "{" in lines[j]:
                    found_brace = True
                    break
                if ";" in lines[j]:
                    break
                j += 1
            if found_brace:
                depth = 0
                opened = False
                while i < n:
                    for ch in lines[i]:
                        if ch == "{":
                            depth += 1
                            opened = True
                        elif ch == "}":
                            depth -= 1
                    i += 1
                    if opened and depth == 0:
                        break
                continue
        out.append(lines[i])
        i += 1
    return "\n".join(out)


def iter_rs_files():
    for p in sorted(SRC.rglob("*.rs")):
        yield p


def extract_http_routes() -> list[dict]:
    """Extract axum .route(...) declarations across src/."""
    routes = []
    route_re = re.compile(
        r'\.route\(\s*"([^"]+)"\s*,\s*([^)]+(?:\([^)]*\))?[^)]*)\)',
        re.DOTALL,
    )
    method_re = re.compile(
        r"\b(?:axum::routing::)?(get|post|put|delete|patch|any)\s*\(\s*([A-Za-z0-9_:]+)\s*\)"
    )
    for path in iter_rs_files():
        text = strip_cfg_test(read_text(path))
        rel = str(path)
        for m in route_re.finditer(text):
            url_path = m.group(1)
            routing_expr = m.group(2)
            lineno = text[: m.start()].count("\n") + 1
            methods = method_re.findall(routing_expr)
            if not methods:
                methods = [("unknown", " ".join(routing_expr.split()))]
            path_params = re.findall(r"\{([^}]+)\}", url_path)
            for method, handler in methods:
                routes.append(
                    {
                        "method": method.upper(),
                        "path": url_path,
                        "handler": handler,
                        "path_params": path_params,
                        "file": rel,
                        "line": lineno,
                    }
                )
    routes.sort(key=lambda r: (r["path"], r["method"], r["file"], r["line"]))
    return routes


def extract_cli_commands() -> dict:
    """Extract subcommands/flags from kubeadp-agent, kubeadp-cli, and clap structs."""
    # kubeadp-agent dispatcher subcommands
    agent_bin = read_text(SRC / "bin/kubeadp-agent.rs")
    dispatcher_cmds = sorted(
        set(re.findall(r'Some\("([a-z0-9-]+)"\)', agent_bin))
    )

    # Extract clap enums/structs from args.rs, cli/kubeadp_cli.rs, cli/cluster.rs, sandbox/cli.rs
    clap_files = [
        SRC / "core/args.rs",
        SRC / "cli/kubeadp_cli.rs",
        SRC / "cli/cluster.rs",
        SRC / "cli/auth.rs",
        SRC / "cli/config.rs",
        SRC / "cli/terminal.rs",
        SRC / "sandbox/cli.rs",
    ]
    commands = []
    enum_re = re.compile(
        r"pub\s+enum\s+([A-Za-z0-9_]+)\s*\{([^}]*)\}", re.DOTALL
    )
    for cf in clap_files:
        if not cf.exists():
            continue
        text = strip_cfg_test(read_text(cf))
        # Grab subcommand enum variants with clap attributes
        if "#[derive" in text and "Subcommand" in text:
            for m in enum_re.finditer(text):
                ename = m.group(1)
                body = m.group(2)
                lineno = text[: m.start()].count("\n") + 1
                variants = []
                for vm in re.finditer(r"^\s*([A-Z][A-Za-z0-9_]*)\b", body, re.MULTILINE):
                    vname = vm.group(1)
                    if vname in ("Command", "Subcommand", "Args", "Option", "Vec", "String", "PathBuf"):
                        continue
                    variants.append(vname)
                if variants:
                    commands.append(
                        {
                            "enum": ename,
                            "file": str(cf),
                            "line": lineno,
                            "variants": sorted(set(variants)),
                        }
                    )

    # Extract explicit exit codes across src/
    exit_codes = set()
    for p in iter_rs_files():
        t = strip_cfg_test(read_text(p))
        for m in re.finditer(r"std::process::exit\s*\(\s*([^)]+)\)", t):
            exit_codes.add(f"{p}:{t[:m.start()].count(chr(10))+1}: exit({m.group(1).strip()})")
        for m in re.finditer(r"ExitCode::from\(\s*(\d+)\s*\)", t):
            exit_codes.add(f"{p}:{t[:m.start()].count(chr(10))+1}: ExitCode({m.group(1)})")

    return {
        "kubeadp_agent_dispatcher": dispatcher_cmds,
        "clap_subcommand_enums": sorted(commands, key=lambda c: (c["file"], c["enum"])),
        "exit_calls": sorted(exit_codes),
    }


def extract_config_keys() -> dict:
    """Extract config_file.rs mappings and core/config.rs + orchestrate/config.rs fields."""
    cfg_file = strip_cfg_test(read_text(SRC / "config_file.rs"))
    env_mappings = sorted(
        set(re.findall(r'"([A-Z][A-Z0-9_]{2,})"', cfg_file))
    )
    toml_sections = sorted(
        set(re.findall(r'section\s*==\s*"([^"]+)"|^\s*pub\s+([a-z_]+)\s*:\s*Option<', cfg_file, re.MULTILINE))
    )
    sections_flat = sorted({a or b for a, b in toml_sections if a or b})

    def struct_fields(rel_path: str) -> list[dict]:
        p = Path(rel_path)
        t = strip_cfg_test(read_text(p))
        out = []
        for m in re.finditer(r"pub\s+struct\s+([A-Za-z0-9_]+)\s*\{([^}]+)\}", t, re.DOTALL):
            sname = m.group(1)
            body = m.group(2)
            if "Config" not in sname and "Settings" not in sname and "Defaults" not in sname:
                continue
            fields = []
            for fm in re.finditer(r"^\s*pub\s+([a-z0-9_]+)\s*:\s*([^,]+),", body, re.MULTILINE):
                fields.append({"name": fm.group(1), "type": fm.group(2).strip()})
            if fields:
                out.append({"struct": sname, "file": rel_path, "fields": fields})
        return out

    structs = []
    for rp in [
        "src/kubeadp-agent/src/config_file.rs",
        "src/kubeadp-agent/src/core/config.rs",
        "src/kubeadp-agent/src/orchestrate/config.rs",
    ]:
        structs.extend(struct_fields(rp))

    return {
        "config_file_env_vars": env_mappings,
        "config_file_sections_and_keys": sections_flat,
        "config_structs": sorted(structs, key=lambda s: (s["file"], s["struct"])),
    }


def extract_env_vars() -> list[str]:
    """Extract all environment variable names read/written in Rust source and Docker."""
    env_set = set()
    # env::var("..."), env::var_os("..."), env = "...", .env("...")
    patterns = [
        re.compile(r'env::var(?:_os)?\(\s*"([A-Z][A-Z0-9_]+)"'),
        re.compile(r'env\s*=\s*"([A-Z][A-Z0-9_]+)"'),
        re.compile(r'\.env(?:_remove)?\(\s*"([A-Z][A-Z0-9_]+)"'),
        re.compile(r'const\s+[A-Z0-9_]+_ENV\s*:\s*&str\s*=\s*"([A-Z][A-Z0-9_]+)"'),
    ]
    for p in iter_rs_files():
        t = strip_cfg_test(read_text(p))
        for pat in patterns:
            for m in pat.finditer(t):
                env_set.add(m.group(1))
    # Also scan docker/kubeadp-agent/Dockerfile for ENV declarations
    df = Path("docker/kubeadp-agent/Dockerfile")
    if df.exists():
        for m in re.finditer(r"^\s*ENV\s+([A-Z][A-Z0-9_]+)", read_text(df), re.MULTILINE):
            env_set.add(m.group(1))
    return sorted(env_set)


def extract_db_schema() -> dict:
    """Extract SQLite migrations and CREATE/ALTER/DROP statements from src/state/migrations.rs."""
    mig_path = SRC / "state/migrations.rs"
    text = strip_cfg_test(read_text(mig_path))
    versions = re.findall(r"version\s*:\s*(\d+)", text)
    highest = max((int(v) for v in versions), default=0)
    tables = sorted(
        set(re.findall(r"CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z0-9_]+)", text, re.IGNORECASE))
    )
    indexes = sorted(
        set(re.findall(r"CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z0-9_]+)", text, re.IGNORECASE))
    )
    dropped = sorted(
        set(re.findall(r"DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([a-z0-9_]+)", text, re.IGNORECASE))
    )
    alters = sorted(
        set(
            " ".join(m.group(0).split())
            for m in re.finditer(r"ALTER\s+TABLE\s+[a-z0-9_]+\s+ADD\s+COLUMN\s+[a-z0-9_]+\s+[A-Z]+", text, re.IGNORECASE)
        )
    )
    pragmas = sorted(
        set(re.findall(r"PRAGMA\s+[a-z_]+(?:\s*=\s*[A-Za-z0-9_']+)?", text, re.IGNORECASE))
    )
    # Also grab pragmas from state/mod.rs
    mod_text = strip_cfg_test(read_text(SRC / "state/mod.rs"))
    pragmas.extend(
        re.findall(r"PRAGMA\s+[a-z_]+(?:\s*=\s*[A-Za-z0-9_']+)?", mod_text, re.IGNORECASE)
    )
    return {
        "source": str(mig_path),
        "highest_version": highest,
        "declared_versions": sorted({int(v) for v in versions}),
        "tables_created": tables,
        "tables_dropped": dropped,
        "active_tables": sorted(set(tables) - set(dropped)),
        "indexes": indexes,
        "alter_columns": alters,
        "pragmas": sorted(set(pragmas)),
    }


def extract_disk_paths() -> list[str]:
    """Extract notable file/directory name constants written on disk."""
    hits = set()
    name_re = re.compile(
        r'"([A-Za-z0-9._/\-]*?(?:state\.sqlite|repo-sync\.toml|instructions|opencode\.json|config\.json|kubeconfig|api-token|sessions|worktrees|logs|\.kubeadp|sandbox-exec|a2a\.sock)[^"]*)"'
    )
    for p in iter_rs_files():
        t = strip_cfg_test(read_text(p))
        for m in name_re.finditer(t):
            val = m.group(1)
            if len(val) <= 80 and "\n" not in val:
                hits.add(val)
    return sorted(hits)


def extract_metrics() -> list[str]:
    """Extract metric names from src/server/obs.rs (# TYPE lines)."""
    obs = strip_cfg_test(read_text(SRC / "server/obs.rs"))
    names = sorted(
        set(re.findall(r"#\s*TYPE\s+([a-z][a-z0-9_]+)\s+", obs))
    )
    return names


def extract_log_fields() -> dict:
    """Extract structured log fields documented/emitted in src/logging.rs and tracing calls."""
    log_rs = strip_cfg_test(read_text(SRC / "logging.rs"))
    # Top-level consts in logging.rs
    consts = sorted(
        re.findall(r"pub\s+const\s+([A-Z0-9_]+)\s*:", log_rs)
    )
    # Field names from tracing::(error|warn|info|debug|trace)! calls
    fields = set()
    macro_re = re.compile(r"tracing::(?:error|warn|info|debug|trace)!\(([^;]+?)\);", re.DOTALL)
    kv_re = re.compile(r"\b([a-z][a-zA-Z0-9_]*)\s*=")
    for p in iter_rs_files():
        t = strip_cfg_test(read_text(p))
        for m in macro_re.finditer(t):
            for kv in kv_re.finditer(m.group(1)):
                k = kv.group(1)
                if k not in ("self", "let", "if", "match"):
                    fields.add(k)
    return {
        "logging_module": "src/kubeadp-agent/src/logging.rs",
        "constants": consts,
        "tracing_fields": sorted(fields),
    }


def extract_mcp_tools() -> list[dict]:
    """Extract #[tool(...)] MCP tool definitions from src/mcp_a2a/mod.rs."""
    mcp = strip_cfg_test(read_text(SRC / "mcp_a2a/mod.rs"))
    tools = []
    tool_re = re.compile(
        r'#\[tool\((.*?)\)\]\s*(?:pub\s+)?(?:async\s+)?fn\s+([a-z0-9_]+)',
        re.DOTALL,
    )
    for m in tool_re.finditer(mcp):
        attr = " ".join(m.group(1).split())
        fn_name = m.group(2)
        name_m = re.search(r'name\s*=\s*"([^"]+)"', attr)
        desc_m = re.search(r'description\s*=\s*"([^"]+)"', attr)
        lineno = mcp[: m.start()].count("\n") + 1
        tools.append({
            "name": name_m.group(1) if name_m else fn_name,
            "fn": fn_name,
            "description": desc_m.group(1) if desc_m else "",
            "line": lineno,
            "file": "src/kubeadp-agent/src/mcp_a2a/mod.rs",
        })
    tools.sort(key=lambda t: t["name"])
    return tools


def extract_engine_capabilities() -> dict:
    """Extract ENDPOINTS and each engine's native/emulated capability sets."""
    cap_text = strip_cfg_test(read_text(SRC / "engine/capability.rs"))
    endpoints = re.findall(r'key:\s*"([^"]+)"', cap_text)

    engines = {}
    for eng_name, rel in [
        ("antigravity", "engine/antigravity.rs"),
        ("claude-code", "engine/claude_code.rs"),
        ("opencode", "engine/opencode.rs"),
    ]:
        t = strip_cfg_test(read_text(SRC / rel))
        # Find the fn capabilities(&self) -> CapabilityTable block
        fn_m = re.search(r"fn\s+capabilities\s*\(&self\)\s*->\s*CapabilityTable\s*\{(.*?)\n    \}", t, re.DOTALL)
        body = fn_m.group(1) if fn_m else t
        body_nocomments = re.sub(r"//.*", "", body)
        # Either `let native: &[...] = &[...];` or `.native(&[...])`
        native_m = re.search(r"(?:let\s+native\b[^=]*=|\.native\()\s*&\[([^\]]*)\]", body_nocomments, re.DOTALL)
        emul_m = re.search(r"(?:let\s+emulated\b[^=]*=|\.emulated\()\s*&\[([^\]]*)\]", body_nocomments, re.DOTALL)
        native = set(re.findall(r'"([^"]+)"', native_m.group(1))) if native_m else set()
        emulated = set(re.findall(r'"([^"]+)"', emul_m.group(1))) if emul_m else set()
        row = {}
        for ep in endpoints:
            if ep in emulated:
                row[ep] = "emulated"
            elif ep in native:
                row[ep] = "native"
            else:
                row[ep] = "unsupported"
        engines[eng_name] = row

    # Check inject_channels
    inject_m = re.search(r"pub fn inject_channels.*?\{(.*?)\n\}", cap_text, re.DOTALL)
    inject_info = re.findall(r"InjectChannel::([A-Za-z]+)", inject_m.group(1)) if inject_m else []

    return {
        "endpoints": endpoints,
        "inject_channels_all_engines": sorted(set(inject_info)),
        "matrix": engines,
    }


def write_json(name: str, data) -> None:
    path = OUT / name
    path.write_text(json.dumps(data, indent=2, sort_keys=False) + "\n", encoding="utf-8")


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    routes = extract_http_routes()
    write_json("http_routes.json", routes)

    cli = extract_cli_commands()
    write_json("cli_commands.json", cli)

    cfg = extract_config_keys()
    write_json("config_keys.json", cfg)

    envs = extract_env_vars()
    (OUT / "env_vars.txt").write_text("\n".join(envs) + "\n", encoding="utf-8")

    db = extract_db_schema()
    write_json("db_schema.json", db)

    disk = extract_disk_paths()
    (OUT / "disk_paths.txt").write_text("\n".join(disk) + "\n", encoding="utf-8")

    metrics = extract_metrics()
    (OUT / "metrics.txt").write_text("\n".join(metrics) + "\n", encoding="utf-8")

    logs = extract_log_fields()
    write_json("log_fields.json", logs)

    mcp = extract_mcp_tools()
    write_json("mcp_tools.json", mcp)

    caps = extract_engine_capabilities()
    write_json("engine_capabilities.json", caps)

    print(
        f"Extracted: {len(routes)} routes, "
        f"{len(cli['kubeadp_agent_dispatcher'])} agent dispatch cmds, "
        f"{len(cli['clap_subcommand_enums'])} clap enums, "
        f"{len(envs)} env vars, "
        f"{len(db['active_tables'])} active DB tables (v{db['highest_version']}), "
        f"{len(disk)} disk path literals, "
        f"{len(metrics)} metrics, "
        f"{len(logs['tracing_fields'])} tracing fields, "
        f"{len(mcp)} MCP tools, "
        f"{len(caps['endpoints'])} capability endpoints."
    )


if __name__ == "__main__":
    main()
