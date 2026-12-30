"""Coverage matrix check (rule 3).

The matrix (tests/system/matrix.yaml) is a table, not a feeling. It has
exactly one row per product surface:

  kind:    controller | worker | crd | cli | dashboard
  surface: "METHOD /pattern" (controller), "METHOD /path" (worker),
           "Kind.spec.field" (crd), command (cli), route (dashboard)

plus the capability it proves and one of:
  cases:  [ids]            the cases that exercise it against truth
  status: unsupported     the product answers this with `expect` (501)
  status: deferred        a Vikunja id (KA-NNN) in `note` explains why

`check(matrix_path, repo_root, case_ids)` returns the list of holes:
  - a product surface (route/CRD field/CLI command/dashboard page)
    missing from the table,
  - a row referencing a case id that does not exist,
  - an unsupported row without its expected 501,
  - a deferred row without a Vikunja id,
  - a row with no cases and no status.
An empty list means the matrix is complete for the current product.
"""

from __future__ import annotations

import json
import os
import re
from typing import Any, Dict, List, Set, Tuple

# ---------------------------------------------------------------------------
# Minimal YAML-subset IO. The matrix is written and read by hand so the
# suite stays stdlib-only. Supported: nested maps by 2-space indent,
# "- " list items (scalar or nested map), plain / quoted scalars, comments.
# ---------------------------------------------------------------------------


def _strip_comment(line: str) -> str:
    out = []
    quote = None
    for ch in line:
        if quote:
            out.append(ch)
            if ch == quote:
                quote = None
            continue
        if ch in "\"'":
            quote = ch
            out.append(ch)
            continue
        if ch == "#":
            break
        out.append(ch)
    return "".join(out).rstrip()


def _scalar(s: str) -> Any:
    s = s.strip()
    if s == "":
        return ""
    if (s.startswith('"') and s.endswith('"')) or (s.startswith("'") and s.endswith("'")):
        return s[1:-1]
    if s == "true":
        return True
    if s == "false":
        return False
    return s


def parse_matrix(text: str) -> Dict[str, Any]:
    """Parse the matrix.yaml subset into nested dicts/lists."""
    raw = []
    for line in text.splitlines():
        stripped = _strip_comment(line.replace("\t", "    "))
        if stripped.strip() == "":
            continue
        indent = len(stripped) - len(stripped.lstrip(" "))
        raw.append((indent, stripped.strip()))

    pos = 0

    def parse_block(indent: int):
        nonlocal pos
        if pos >= len(raw) or raw[pos][0] < indent:
            return {}
        if raw[pos][1].startswith("- "):
            return parse_list(indent)
        return parse_map(indent)

    def parse_map(indent: int):
        nonlocal pos
        result: Dict[str, Any] = {}
        while pos < len(raw) and raw[pos][0] == indent and not raw[pos][1].startswith("- "):
            key, _, rest = raw[pos][1].partition(":")
            key = key.strip()
            rest = rest.strip()
            pos += 1
            if rest == "":
                if pos < len(raw) and raw[pos][0] > indent:
                    result[key] = parse_block(raw[pos][0])
                elif pos < len(raw) and raw[pos][0] == indent and raw[pos][1].startswith("- "):
                    result[key] = parse_list(indent)
                else:
                    result[key] = None
            else:
                result[key] = _scalar(rest)
        return result

    def parse_list(indent: int):
        nonlocal pos
        result: List[Any] = []
        while pos < len(raw) and raw[pos][0] == indent and raw[pos][1].startswith("- "):
            item = raw[pos][1][2:].strip()
            pos += 1
            if ":" in item and not item.startswith(("\"", "'")):
                key, _, rest = item.partition(":")
                obj: Dict[str, Any] = {}
                rest = rest.strip()
                if rest == "":
                    if pos < len(raw) and raw[pos][0] == indent + 4:
                        obj[key.strip()] = parse_block(indent + 4)
                    else:
                        obj[key.strip()] = None
                else:
                    obj[key.strip()] = _scalar(rest)
                while pos < len(raw) and raw[pos][0] == indent + 2 and not raw[pos][1].startswith("- "):
                    sub = parse_map(indent + 2)
                    obj.update(sub)
                result.append(obj)
            else:
                result.append(_scalar(item))
        return result

    top = parse_map(raw[0][0]) if raw else {}
    return top


def dump_matrix(doc: Dict[str, Any]) -> str:
    """Emit the matrix.yaml subset."""
    lines: List[str] = []

    def emit_scalar(v: Any) -> str:
        if v is None:
            return ""
        if isinstance(v, bool):
            return "true" if v else "false"
        return str(v)

    def emit_map(m: Dict[str, Any], indent: int) -> None:
        pad = "  " * indent
        for k, v in m.items():
            if isinstance(v, dict):
                lines.append("%s%s:" % (pad, k))
                emit_map(v, indent + 1)
            elif isinstance(v, list):
                lines.append("%s%s:" % (pad, k))
                emit_list(v, indent)
            else:
                lines.append("%s%s: %s" % (pad, k, emit_scalar(v)))

    def emit_list(items: List[Any], key_indent: int) -> None:
        pad = "  " * (key_indent + 1)
        for it in items:
            if isinstance(it, dict):
                first = True
                for k, v in it.items():
                    prefix = pad + "- " if first else pad + "  "
                    first = False
                    if isinstance(v, (dict, list)):
                        lines.append("%s%s:" % (prefix, k))
                        if isinstance(v, dict):
                            emit_map(v, key_indent + 2)
                        else:
                            emit_list(v, key_indent + 1)
                    else:
                        lines.append("%s%s: %s" % (prefix, k, emit_scalar(v)))
            else:
                lines.append("%s- %s" % (pad, emit_scalar(it)))

    emit_map(doc, 0)
    return "\n".join(lines) + "\n"


# ---------------------------------------------------------------------------
# Product surface extraction (all stdlib, read-only).
# ---------------------------------------------------------------------------

RULE_RE = re.compile(
    r"Method:\s*http\.Method(\w+),\s*Pattern:\s*\"([^\"]+)\",\s*Resource:\s*\"([^\"]+)\""
)


def controller_routes(repo: str) -> List[Tuple[str, str]]:
    """(method, pattern) from internal/server/authz.go's RouteAuthzTable."""
    path = os.path.join(repo, "internal", "server", "authz.go")
    routes = []
    seen = set()
    with open(path) as f:
        for line in f:
            m = RULE_RE.search(line)
            if m:
                key = (m.group(1), m.group(2))
                if key not in seen:
                    seen.add(key)
                    routes.append(key)
    if not routes:
        raise RuntimeError("no rules found in %s" % path)
    return routes


def worker_routes(repo: str) -> List[Tuple[str, str]]:
    """(method, path) from src/kubeadp-agent/docs/routes.json."""
    path = os.path.join(repo, "src", "kubeadp-agent", "docs", "routes.json")
    with open(path) as f:
        data = json.load(f)
    routes = [(r["method"], r["path"]) for r in data]
    if not routes:
        raise RuntimeError("no routes in %s" % path)
    return routes


def crd_spec_fields(repo: str) -> Dict[str, List[str]]:
    """kind -> [top-level spec fields] for every CRD in charts/kubeadp/crds."""
    crd_dir = os.path.join(repo, "charts", "kubeadp", "crds")
    out: Dict[str, List[str]] = {}
    for fn in sorted(os.listdir(crd_dir)):
        if not fn.endswith(".yaml"):
            continue
        lines = open(os.path.join(crd_dir, fn)).read().splitlines()
        kind = None
        start = None
        for i, l in enumerate(lines):
            # `names.kind` (4-space) is the resource kind (Agent, Job, ...);
            # the top-level `kind:` is always CustomResourceDefinition.
            m = re.match(r"^    kind: (\w+)$", l)
            if m:
                kind = m.group(1)
            if re.match(r"^          spec:$", l) and i + 1 < len(lines) and re.match(
                r"^            (description:|properties:|type:)", lines[i + 1]
            ):
                start = i
                break
        if kind is None or start is None:
            raise RuntimeError("could not locate schema spec in %s" % fn)
        fields = []
        for l in lines[start + 1:]:
            if re.match(r"^        \S", l) or re.match(r"^          [a-zA-Z]", l):
                break
            m = re.match(r"^              ([a-zA-Z][a-zA-Z0-9]*):$", l)
            if m:
                fields.append(m.group(1))
        if not fields:
            raise RuntimeError("no spec fields found in %s" % fn)
        out[kind] = fields
    if not out:
        raise RuntimeError("no CRDs found in %s" % crd_dir)
    return out


def cli_commands(repo: str) -> List[str]:
    path = os.path.join(repo, "src", "kubeadp-agent", "docs", "cli-reference.md")
    cmds = []
    top = False
    with open(path) as f:
        for line in f:
            if line.startswith("## "):
                top = line.strip() == "## Top-Level Commands"
            m = re.match(r"^\| `([a-z0-9-]+)` \|", line)
            if top and m:
                cmds.append(m.group(1))
    if not cmds:
        raise RuntimeError("no CLI commands found in %s" % path)
    return cmds


def dashboard_pages(repo: str) -> List[str]:
    path = os.path.join(repo, "ui", "src", "App.tsx")
    pages = []
    with open(path) as f:
        for line in f:
            m = re.search(r'path="([^"]+)"', line)
            if m and m.group(1) != "*":
                pages.append(m.group(1))
    if not pages:
        raise RuntimeError("no dashboard pages found in %s" % path)
    return pages


# ---------------------------------------------------------------------------
# The gate itself.
# ---------------------------------------------------------------------------

SURFACE_KINDS = ("controller", "worker", "crd", "cli", "dashboard")


def _covered(doc: Dict[str, Any], kind: str) -> Set[str]:
    """Surfaces of `kind` that some row claims."""
    out: Set[str] = set()
    for row in doc.get("rows", []):
        if row.get("kind") == kind and row.get("surface"):
            out.add(row["surface"])
    return out


def check(matrix_path: str, repo: str, case_ids: Set[str], strict_cases: bool = True) -> List[str]:
    if not os.path.exists(matrix_path):
        return ["matrix file missing: %s" % matrix_path]
    with open(matrix_path) as f:
        doc = parse_matrix(f.read())

    holes: List[str] = []
    rows = doc.get("rows")
    if not isinstance(rows, list) or not rows:
        return ["matrix has no rows"]

    covered = {k: _covered(doc, k) for k in SURFACE_KINDS}

    # 1. every product surface must appear in the table.
    for method, pattern in controller_routes(repo):
        if "%s %s" % (method, pattern) not in covered["controller"]:
            holes.append("controller route not in matrix: %s %s" % (method, pattern))
    for method, path in worker_routes(repo):
        if "%s %s" % (method, path) not in covered["worker"]:
            holes.append("worker route not in matrix: %s %s" % (method, path))
    for kind, fields in crd_spec_fields(repo).items():
        for field in fields:
            if kind + ".spec." + field not in covered["crd"]:
                holes.append("CRD field not in matrix: %s.spec.%s" % (kind, field))
    for cmd in cli_commands(repo):
        if cmd not in covered["cli"]:
            holes.append("CLI command not in matrix: %s" % cmd)
    for page in dashboard_pages(repo):
        if page not in covered["dashboard"]:
            holes.append("dashboard page not in matrix: %s" % page)

    # 2. every row is well-formed and references only real cases.
    for row in rows:
        kind, surface = row.get("kind"), row.get("surface")
        if not kind or not surface:
            holes.append("row missing kind/surface: %r" % (row,))
            continue
        cases = row.get("cases") or []
        if strict_cases:
            for c in cases:
                if c not in case_ids:
                    holes.append("%s %s references unknown case %s" % (kind, surface, c))
        status = row.get("status")
        if status == "unsupported" and not row.get("expect"):
            holes.append("%s %s: unsupported requires the expected response (501)" % (kind, surface))
        if status == "deferred" and not re.search(r"KA-\d+", str(row.get("note") or "")):
            holes.append("%s %s: deferred requires a Vikunja id (KA-\\d+) in note" % (kind, surface))
        if not cases and status not in ("deferred", "unsupported"):
            holes.append("%s %s: no case proves this surface (not deferred/unsupported)" % (kind, surface))

    return holes
