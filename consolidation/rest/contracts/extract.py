#!/usr/bin/env python3
"""Extract behaviour contracts for the rest area (ui, tests, e2e, .github, docs, website)."""
import json
import os
import re
import subprocess
from collections import defaultdict
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
OUT_DIR = Path(__file__).resolve().parent


def read_text(rel: str) -> str:
    p = ROOT / rel
    try:
        return p.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""


def git_files(*prefixes: str) -> list[str]:
    cmd = ["git", "-C", str(ROOT), "ls-files"] + list(prefixes)
    return [l for l in subprocess.check_output(cmd, text=True).splitlines() if l]


def extract_api_methods() -> tuple[dict[str, dict], list[str]]:
    """Extract methods on api client object(s) in ui/src/api/client.ts and their HTTP endpoints."""
    text = read_text("ui/src/api/client.ts")
    lines = text.splitlines()
    methods: dict[str, dict] = {}
    current_obj = None
    i = 0
    # Match exported const fooApi = { ... }
    obj_re = re.compile(r"^export\s+const\s+(\w+)\s*=\s*\{")
    # Match method definition:   async methodName(
    # or methodName: async (
    # or methodName(
    meth_re = re.compile(r"^\s{2}(?:async\s+)?(\w+)\s*(?::\s*async\s*)?\([^)]*\)\s*(?::\s*[^{]+)?\{")
    meth_arrow_re = re.compile(r"^\s{2}(\w+)\s*(?::\s*(?:async\s*)?\([^)]*\)\s*(?::\s*[^=]+)?=>|=)")
    url_re = re.compile(r"(?:fetch|apiFetch|request|fetchJSON|fetchText|fetchStream|post|put|patch|delete|del|get)\s*[<(][^)]*?([`'\"])(/[^`'\"]*)\1", re.S)
    simple_path_re = re.compile(r"([`'\"])((?:\$\{API_BASE\})?/(?:api/v\d+/|namespaces/|jobs|agents|cronjobs|sessions|teams|projects|templates|roles|config|system|info|features|a2a|s/|auth|oidc)[^`'\"]*)\1")
    http_method_re = re.compile(r"method:\s*['\"]([A-Z]+)['\"]")

    # Find exported API objects and standalone exported functions
    standalone_fn_re = re.compile(r"^export\s+(?:async\s+)?function\s+(\w+)\s*\(")
    block_starts = []
    for idx, line in enumerate(lines):
        m = obj_re.match(line)
        if m:
            block_starts.append((idx, "obj", m.group(1)))
            continue
        m = standalone_fn_re.match(line)
        if m:
            block_starts.append((idx, "fn", m.group(1)))

    # Parse standalone functions and exported api object methods by brace depth
    for b_idx, (start, kind, name) in enumerate(block_starts):
        end = block_starts[b_idx + 1][0] if b_idx + 1 < len(block_starts) else len(lines)
        block = "\n".join(lines[start:end])
        if kind == "fn":
            paths = sorted(set(m.group(2) for m in simple_path_re.finditer(block)))
            http_m = sorted(set(http_method_re.findall(block)))
            methods[name] = {
                "owner": name,
                "line": start + 1,
                "http_methods": http_m or (["GET"] if paths else []),
                "paths": paths,
                "kind": "function",
            }
        else:
            # Parse object members at depth 1
            depth = 0
            cur_name = None
            cur_start = None
            cur_lines: list[str] = []
            for offset in range(start, end):
                ln = lines[offset]
                if depth == 1:
                    mm = re.match(r"^\s{2}(?:async\s+)?([A-Za-z_]\w*)\s*(?:\(|:\s*)", ln)
                    if mm and mm.group(1) not in ("if", "for", "while", "switch", "return"):
                        if cur_name:
                            body = "\n".join(cur_lines)
                            paths = sorted(set(m.group(2) for m in simple_path_re.finditer(body)))
                            http_m = sorted(set(http_method_re.findall(body)))
                            methods[f"{name}.{cur_name}"] = {
                                "owner": name,
                                "method": cur_name,
                                "line": cur_start + 1,
                                "http_methods": http_m or (["GET"] if paths else []),
                                "paths": paths,
                                "kind": "object_method",
                            }
                        cur_name = mm.group(1)
                        cur_start = offset
                        cur_lines = []
                if cur_name is not None:
                    cur_lines.append(ln)
                depth += ln.count("{") - ln.count("}")
                if offset > start and depth == 0:
                    if cur_name:
                        body = "\n".join(cur_lines)
                        paths = sorted(set(m.group(2) for m in simple_path_re.finditer(body)))
                        http_m = sorted(set(http_method_re.findall(body)))
                        methods[f"{name}.{cur_name}"] = {
                            "owner": name,
                            "method": cur_name,
                            "line": cur_start + 1,
                            "http_methods": http_m or (["GET"] if paths else []),
                            "paths": paths,
                            "kind": "object_method",
                        }
                    break

    # Also collect all raw /api/ paths in ui/src/api/client.ts
    raw_paths = sorted(set(re.findall(r"/api/v\d+/[A-Za-z0-9_/${}.:\-]*", text)))
    return methods, raw_paths


def extract_server_routes() -> list[dict]:
    """Read-only scan of internal/server/authz.go RouteAuthzTable for cross-referencing unused routes."""
    text = read_text("internal/server/authz.go")
    routes = []
    method_map = {
        "http.MethodGet": "GET",
        "http.MethodPost": "POST",
        "http.MethodPut": "PUT",
        "http.MethodPatch": "PATCH",
        "http.MethodDelete": "DELETE",
        "http.MethodHead": "HEAD",
    }
    for m in re.finditer(r'\{\s*(?:Method:\s*)?(http\.Method(?:Get|Post|Put|Patch|Delete|Head)|"(?:GET|POST|PUT|PATCH|DELETE|HEAD)")\s*,\s*(?:Pattern:\s*)?"([^"]+)"', text):
        raw_m = m.group(1)
        meth = method_map.get(raw_m, raw_m.strip('"'))
        routes.append({"method": meth, "pattern": m.group(2)})
    # Deduplicate and sort
    seen = set()
    uniq = []
    for r in routes:
        key = (r["method"], r["pattern"])
        if key not in seen:
            seen.add(key)
            uniq.append(r)
    uniq.sort(key=lambda r: (r["pattern"], r["method"]))
    return uniq


def normalize_path_pattern(p: str) -> str:
    p = p.replace("${API_BASE}", "/api/v1")
    if not p.startswith("/api/") and not p.startswith("/s/"):
        p = "/api/v1" + (p if p.startswith("/") else "/" + p)
    p = re.sub(r"\?.*$", "", p)
    p = re.sub(r"\$\{[^}]+\}", "{param}", p)
    p = re.sub(r"\{[^}]+\}", "{param}", p)
    return p.rstrip("/") or "/"


def extract_console_routes(api_methods: dict[str, dict]) -> list[dict]:
    app_text = read_text("ui/src/App.tsx")
    # Map component name -> file path
    comp_map: dict[str, str] = {}
    for m in re.finditer(r"import\s+(?:\{\s*(\w+)\s*\}|(\w+))\s+from\s+['\"]\./(pages/[^'\"]+)['\"]", app_text):
        cname = m.group(1) or m.group(2)
        comp_map[cname] = f"ui/src/{m.group(3)}.tsx"

    # Build a small import graph for ui/src (non-test files)
    ui_files = [
        f for f in git_files("ui/src/")
        if f.endswith((".ts", ".tsx"))
        and not f.endswith((".test.ts", ".test.tsx", ".d.ts"))
        and "/__tests__/" not in f
        and "/mocks/" not in f
        and "/test/" not in f
    ]
    file_texts = {f: read_text(f) for f in ui_files}

    def resolve_import(src_file: str, spec: str) -> str | None:
        if not spec.startswith("."):
            return None
        base = os.path.normpath(os.path.join(os.path.dirname(src_file), spec))
        for cand in (base, base + ".ts", base + ".tsx", os.path.join(base, "index.ts"), os.path.join(base, "index.tsx")):
            if cand in file_texts:
                return cand
        return None

    direct_api_calls: dict[str, set[str]] = {}
    direct_fetch_paths: dict[str, set[str]] = {}
    imports: dict[str, set[str]] = {}
    api_method_names = set(api_methods.keys())

    for f, txt in file_texts.items():
        if f == "ui/src/api/client.ts":
            direct_api_calls[f] = set()
            direct_fetch_paths[f] = set()
            imports[f] = set()
            continue
        calls = set()
        for full_name in api_method_names:
            if "." in full_name:
                if re.search(rf"\b{re.escape(full_name)}\b", txt):
                    calls.add(full_name)
            else:
                if re.search(rf"\b{re.escape(full_name)}\s*\(", txt):
                    calls.add(full_name)
        direct_api_calls[f] = calls
        raw = set(re.findall(r"['\"`](/api/v\d+/[A-Za-z0-9_/${}.:\-]*)['\"`]", txt))
        direct_fetch_paths[f] = raw
        imps = set()
        for m in re.finditer(r"from\s+['\"](\.[^'\"]+)['\"]", txt):
            r = resolve_import(f, m.group(1))
            if r:
                imps.add(r)
        imports[f] = imps

    def collect_transitive(start_file: str) -> tuple[list[str], list[str]]:
        visited = set()
        stack = [start_file]
        calls = set()
        fetches = set()
        while stack:
            cur = stack.pop()
            if cur in visited or cur not in file_texts:
                continue
            visited.add(cur)
            calls |= direct_api_calls.get(cur, set())
            fetches |= direct_fetch_paths.get(cur, set())
            for nxt in imports.get(cur, ()):
                if nxt not in visited:
                    stack.append(nxt)
        return sorted(calls), sorted(fetches)

    routes = []
    for m in re.finditer(r'<Route\s+(?:index\s+|path="([^"]+)"\s+)element=\{(.+?)\}\s*/>', app_text):
        path = "/" if m.group(1) is None else "/" + m.group(1).lstrip("/")
        elem = m.group(2).strip()
        redir = re.search(r'<Navigate\s+to="([^"]+)"', elem)
        comp_m = re.match(r"<(\w+)", elem)
        if redir:
            routes.append({"route": path, "redirect": redir.group(1)})
        elif comp_m:
            cname = comp_m.group(1)
            cfile = comp_map.get(cname, "")
            t_calls, t_fetches = collect_transitive(cfile) if cfile else ([], [])
            d_calls = sorted(direct_api_calls.get(cfile, set())) if cfile else []
            routes.append({
                "route": path,
                "component": cname,
                "file": cfile,
                "direct_api_calls": d_calls,
                "transitive_api_calls": t_calls,
                "raw_api_paths": t_fetches,
            })
    routes.sort(key=lambda r: r["route"])
    return routes


def extract_api_usage(api_methods: dict[str, dict], server_routes: list[dict]) -> dict:
    ui_prod_files = [
        f for f in git_files("ui/src/")
        if f.endswith((".ts", ".tsx"))
        and f != "ui/src/api/client.ts"
        and not f.endswith((".test.ts", ".test.tsx", ".d.ts"))
        and "/__tests__/" not in f
        and "/mocks/" not in f
        and "/test/" not in f
    ]
    ui_texts = {f: read_text(f) for f in ui_prod_files}

    used = []
    unused = []
    client_norm_paths = set()
    for name, info in sorted(api_methods.items()):
        for p in info["paths"]:
            client_norm_paths.add(normalize_path_pattern(p))
        pat = rf"\b{re.escape(name)}\b" if "." in name else rf"\b{re.escape(name)}\s*\("
        callers = sorted(f for f, txt in ui_texts.items() if re.search(pat, txt))
        entry = {**info, "name": name, "callers": callers}
        if callers:
            used.append(entry)
        else:
            unused.append(entry)

    # Also find raw /api/ paths in non-client UI files
    for f, txt in ui_texts.items():
        for p in re.findall(r"['\"`](/api/v\d+/[A-Za-z0-9_/${}.:\-]*)['\"`]", txt):
            client_norm_paths.add(normalize_path_pattern(p))

    server_unused_by_ui = []
    for r in server_routes:
        np = normalize_path_pattern(r["pattern"])
        if np not in client_norm_paths:
            server_unused_by_ui.append(r)

    return {
        "total_api_client_methods": len(api_methods),
        "used_methods_count": len(used),
        "unused_methods_count": len(unused),
        "unused_methods": unused,
        "used_methods": [{"name": m["name"], "paths": m["paths"], "http_methods": m["http_methods"], "caller_count": len(m["callers"])} for m in used],
        "server_routes_total": len(server_routes),
        "server_routes_not_matched_by_ui_count": len(server_unused_by_ui),
        "server_routes_not_matched_by_ui": server_unused_by_ui,
    }


def extract_form_fields() -> dict:
    """Extract field registry entries from ui/src/forms/registry/*.ts."""
    registry_files = sorted(f for f in git_files("ui/src/forms/registry/") if f.endswith((".ts", ".tsx")))
    objects: dict[str, list[dict]] = {}
    for rf in registry_files:
        txt = read_text(rf)
        obj_name = Path(rf).stem
        modes: dict[str, list[str]] = {}
        cur_mode = None
        for line in txt.splitlines():
            mm = re.match(r"^\s{4}(\w+):\s*\[", line)
            if mm:
                cur_mode = mm.group(1)
                modes.setdefault(cur_mode, [])
                continue
            if cur_mode and re.match(r"^\s{4}\],?\s*$", line):
                cur_mode = None
                continue
            if cur_mode:
                fm = re.match(r"^\s+'([^']+)',?\s*$", line)
                if fm:
                    modes[cur_mode].append(fm.group(1))
        if modes:
            objects[obj_name] = {k: sorted(set(v)) for k, v in sorted(modes.items())}
        else:
            fields = sorted(set(re.findall(r"'(spec\.[^']+|metadata\.[^']+)'", txt)))
            objects[obj_name] = {"all": fields}
    return objects


def extract_browser_storage_keys() -> dict:
    ui_files = [
        f for f in git_files("ui/src/")
        if f.endswith((".ts", ".tsx"))
        and not f.endswith((".test.ts", ".test.tsx"))
        and "/__tests__/" not in f
    ]
    local_keys = defaultdict(list)
    session_keys = defaultdict(list)
    cookie_keys = defaultdict(list)
    url_params = defaultdict(list)

    for f in ui_files:
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            for m in re.finditer(r"localStorage\.(?:getItem|setItem|removeItem)\(\s*['\"`]([^'\"`]+)['\"`]", line):
                local_keys[m.group(1)].append(f"{f}:{idx}")
            for m in re.finditer(r"sessionStorage\.(?:getItem|setItem|removeItem)\(\s*['\"`]([^'\"`]+)['\"`]", line):
                session_keys[m.group(1)].append(f"{f}:{idx}")
            for m in re.finditer(r"document\.cookie\s*=", line):
                cookie_keys["document.cookie"].append(f"{f}:{idx}")
            for m in re.finditer(r"searchParams\.(?:get|set|delete|has)\(\s*['\"]([^'\"]+)['\"]", line):
                url_params[m.group(1)].append(f"{f}:{idx}")
            # Also check const KEY = '...' used with storage
            if "localStorage" in line or "STORAGE_KEY" in line:
                for m in re.finditer(r"const\s+\w*(?:KEY|STORAGE)\w*\s*=\s*['\"]([^'\"]+)['\"]", line):
                    local_keys[m.group(1)].append(f"{f}:{idx}")
        # Multi-line constant detection
        for m in re.finditer(r"const\s+(\w*KEY\w*)\s*=\s*['\"]([^'\"]+)['\"]", txt):
            if f"localStorage" in txt and re.search(rf"localStorage\.\w+\(\s*{re.escape(m.group(1))}\b", txt):
                local_keys[m.group(2)].append(f"{f}:const:{m.group(1)}")
            if f"sessionStorage" in txt and re.search(rf"sessionStorage\.\w+\(\s*{re.escape(m.group(1))}\b", txt):
                session_keys[m.group(2)].append(f"{f}:const:{m.group(1)}")

    return {
        "localStorage": {k: sorted(set(v)) for k, v in sorted(local_keys.items())},
        "sessionStorage": {k: sorted(set(v)) for k, v in sorted(session_keys.items())},
        "cookies": {k: sorted(set(v)) for k, v in sorted(cookie_keys.items())},
        "url_search_params": {k: sorted(set(v)) for k, v in sorted(url_params.items())},
    }


def extract_test_cases() -> dict:
    suites: dict[str, list[dict]] = {}

    # 1. tests/stress/cases/
    stress = []
    for f in sorted(git_files("tests/stress/cases/")):
        txt = read_text(f)
        for m in re.finditer(r"^(?:case_|run_case|desc=|# case:?)\s*['\"]?([A-Za-z0-9_.\-]+)", txt, re.M):
            pass
        # Extract id from filename and first comment/CASE_TITLE
        case_id = Path(f).stem
        title_m = re.search(r"^(?:CASE_TITLE|TITLE|DESC)\s*=\s*['\"]([^'\"]+)['\"]", txt, re.M)
        if not title_m:
            title_m = re.search(r"^#\s*(.+)$", txt, re.M)
        stress.append({
            "id": case_id,
            "file": f,
            "what": title_m.group(1).strip() if title_m else "",
        })
    suites["stress"] = stress

    # 2. tests/system/journeys/
    journeys = []
    for f in sorted(git_files("tests/system/journeys/")):
        if not f.endswith(".py"):
            continue
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            m = re.match(r"def\s+(run_[A-Za-z0-9_]+|test_[A-Za-z0-9_]+)\s*\(", line)
            if m:
                journeys.append({"id": f"{Path(f).stem}::{m.group(1)}", "file": f, "line": idx})
    suites["system_journeys"] = journeys

    # 3. tests/system/ui/
    sys_ui = []
    for f in sorted(git_files("tests/system/ui/")):
        if not f.endswith((".ts", ".js", ".spec.ts", ".spec.js")):
            continue
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            m = re.search(r"\btest(?:\.(?:only|skip))?\(\s*['\"`]([^'\"`]+)['\"`]", line)
            if m:
                sys_ui.append({"id": m.group(1), "file": f, "line": idx})
    suites["system_ui"] = sys_ui

    # 4. tests/ui/src/
    t_ui = []
    for f in sorted(git_files("tests/ui/src/")):
        if not f.endswith((".ts", ".js", ".spec.ts", ".spec.js")):
            continue
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            m = re.search(r"\btest(?:\.(?:only|skip))?\(\s*['\"`]([^'\"`]+)['\"`]", line)
            if m:
                t_ui.append({"id": m.group(1), "file": f, "line": idx})
    suites["tests_ui"] = t_ui

    # 5. ui/src vitest unit tests
    vitest = []
    for f in sorted(git_files("ui/src/")):
        if not f.endswith((".test.ts", ".test.tsx")):
            continue
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            m = re.search(r"\b(?:it|test)(?:\.(?:only|skip))?\(\s*['\"`]([^'\"`]+)['\"`]", line)
            if m:
                vitest.append({"id": m.group(1), "file": f, "line": idx})
    suites["ui_vitest"] = vitest

    # 6. e2e/ Go Ginkgo specs
    e2e = []
    for f in sorted(git_files("e2e/")):
        if not f.endswith("_test.go"):
            continue
        txt = read_text(f)
        for idx, line in enumerate(txt.splitlines(), 1):
            m = re.search(r"\bIt\(\s*\"([^\"]+)\"", line)
            if m:
                e2e.append({"id": m.group(1), "file": f, "line": idx})
            m2 = re.match(r"func\s+(Test[A-Za-z0-9_]+)\s*\(", line)
            if m2:
                e2e.append({"id": m2.group(1), "file": f, "line": idx})
    suites["e2e"] = e2e

    # Detect exact duplicate test titles across suites
    by_norm: dict[str, list[dict]] = defaultdict(list)
    for sname, items in suites.items():
        for item in items:
            norm = re.sub(r"[^a-z0-9]+", " ", item["id"].lower()).strip()
            if len(norm) >= 12:
                by_norm[norm].append({"suite": sname, "id": item["id"], "file": item["file"]})
    overlaps = [
        {"normalized_title": k, "occurrences": v}
        for k, v in sorted(by_norm.items())
        if len(v) > 1
    ]

    return {
        "counts": {k: len(v) for k, v in suites.items()},
        "suites": suites,
        "exact_title_overlaps": overlaps,
    }


def extract_workflows() -> list[dict]:
    wfs = []
    for f in sorted(git_files(".github/workflows/")):
        txt = read_text(f)
        name_m = re.search(r"^name:\s*(.+)$", txt, re.M)
        # Extract on: triggers (top-level keys under on:)
        triggers = []
        in_on = False
        for line in txt.splitlines():
            if re.match(r"^on:\s*$", line):
                in_on = True
                continue
            if re.match(r"^on:\s*(.+)$", line):
                triggers.append(re.match(r"^on:\s*(.+)$", line).group(1).strip())
                in_on = False
                continue
            if in_on:
                if line and not line[0].isspace() and not line.startswith("#"):
                    in_on = False
                else:
                    tm = re.match(r"^  ([a-z_]+):", line)
                    if tm:
                        triggers.append(tm.group(1))
        # Extract jobs
        jobs = []
        in_jobs = False
        for line in txt.splitlines():
            if re.match(r"^jobs:\s*$", line):
                in_jobs = True
                continue
            if in_jobs:
                if line and not line[0].isspace() and not line.startswith("#"):
                    in_jobs = False
                else:
                    jm = re.match(r"^  ([A-Za-z0-9_\-]+):", line)
                    if jm:
                        jobs.append(jm.group(1))
        # Extract published artifacts (docker tags, upload-artifact, gh-pages, releases)
        artifacts = sorted(set(re.findall(r"(?:tags:|name:\s*['\"]?[\w\-]+|upload-artifact|deploy-pages|release|ghcr\.io/[A-Za-z0-9_.\-/]+)", txt)))
        artifacts = [a for a in artifacts if not a.startswith("name:") or "artifact" in a.lower()][:20]
        # More accurate artifact summary
        uses_upload = sorted(set(re.findall(r"actions/upload-artifact@[\w.]+", txt)))
        uses_docker = sorted(set(re.findall(r"docker/build-push-action@[\w.]+", txt)))
        ghcr_refs = sorted(set(re.findall(r"ghcr\.io/[^\s'\"]+", txt)))
        wfs.append({
            "file": f,
            "name": name_m.group(1).strip() if name_m else Path(f).stem,
            "triggers": triggers,
            "jobs": jobs,
            "uploads_artifacts": bool(uses_upload),
            "pushes_docker": bool(uses_docker),
            "ghcr_refs": ghcr_refs,
            "lines": len(txt.splitlines()),
        })
    return wfs


def extract_doc_topics() -> dict:
    doc_files = sorted(
        f for f in git_files("docs/", "website/docs/", "website/blog/", "agents/README.md", "tests/README.md")
        if f.endswith(".md")
    )
    for root_md in ("README.md", "SPEC.md", "AGENTS.md", "CONTRIBUTING.md"):
        if (ROOT / root_md).exists():
            doc_files.append(root_md)
    doc_files = sorted(set(doc_files))

    # Map normalized heading/topic -> files describing it
    topics: dict[str, list[dict]] = defaultdict(list)
    key_topics = [
        "release", "releasing", "upgrade", "upgrading", "troubleshoot", "troubleshooting",
        "deploy", "deployment", "install", "installation", "security", "auth", "oidc",
        "a2a", "messaging", "team", "project", "template", "agenttemplate", "cronjob",
        "session", "share", "sandbox", "hindsight", "memory", "quota", "compaction",
        "standby", "suspend", "persistence", "proxy", "context", "plugin", "mcp",
        "testing", "ui testing", "manual testing", "fork", "dependencies", "agent image",
        "architecture", "configuration", "cli", "metrics", "logs", "logging", "roles",
        "access", "backup", "local dev",
    ]
    topic_files: dict[str, set[str]] = defaultdict(set)

    for f in doc_files:
        txt = read_text(f)
        fname_l = f.lower()
        headings = [m.group(2).strip() for m in re.finditer(r"^(#{1,3})\s+(.+)$", txt, re.M)]
        for kt in key_topics:
            if kt in fname_l or any(kt in h.lower() for h in headings):
                topic_files[kt].add(f)

    # Return sorted dict with counts
    return {
        "total_markdown_files": len(doc_files),
        "topics": {
            kt: sorted(topic_files[kt])
            for kt in sorted(topic_files)
            if topic_files[kt]
        },
        "duplicated_topics": {
            kt: sorted(topic_files[kt])
            for kt in sorted(topic_files)
            if len(topic_files[kt]) > 1
        },
    }


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    api_methods, raw_paths = extract_api_methods()
    server_routes = extract_server_routes()

    console_routes = extract_console_routes(api_methods)
    (OUT_DIR / "console-routes.json").write_text(json.dumps(console_routes, indent=2) + "\n")

    api_usage = extract_api_usage(api_methods, server_routes)
    (OUT_DIR / "api-client-usage.json").write_text(json.dumps(api_usage, indent=2) + "\n")

    form_fields = extract_form_fields()
    (OUT_DIR / "form-fields.json").write_text(json.dumps(form_fields, indent=2) + "\n")

    storage_keys = extract_browser_storage_keys()
    (OUT_DIR / "browser-storage-keys.json").write_text(json.dumps(storage_keys, indent=2) + "\n")

    test_cases = extract_test_cases()
    (OUT_DIR / "test-cases.json").write_text(json.dumps(test_cases, indent=2) + "\n")

    workflows = extract_workflows()
    (OUT_DIR / "workflows.json").write_text(json.dumps(workflows, indent=2) + "\n")

    doc_topics = extract_doc_topics()
    (OUT_DIR / "doc-topics.json").write_text(json.dumps(doc_topics, indent=2) + "\n")

    print("Extracted contracts:")
    print(f"  console-routes.json:       {len(console_routes)} routes")
    print(f"  api-client-usage.json:     {api_usage['total_api_client_methods']} methods ({api_usage['unused_methods_count']} unused), {api_usage['server_routes_total']} server routes ({api_usage['server_routes_not_matched_by_ui_count']} not matched by UI)")
    print(f"  form-fields.json:          {len(form_fields)} objects, {sum(len(fields) for modes in form_fields.values() for fields in modes.values())} mode-field entries")
    print(f"  browser-storage-keys.json: {len(storage_keys['localStorage'])} localStorage, {len(storage_keys['sessionStorage'])} sessionStorage, {len(storage_keys['url_search_params'])} URL params")
    print(f"  test-cases.json:           {test_cases['counts']}, {len(test_cases['exact_title_overlaps'])} exact title overlaps")
    print(f"  workflows.json:            {len(workflows)} workflows")
    print(f"  doc-topics.json:           {doc_topics['total_markdown_files']} md files, {len(doc_topics['duplicated_topics'])} topics in >1 file")


if __name__ == "__main__":
    main()
