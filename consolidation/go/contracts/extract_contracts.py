#!/usr/bin/env python3
"""Extract behavioural contracts of the Go operator, server, CLI, CRDs and chart."""

import filecmp
import json
import os
import re
import sys
from pathlib import Path

import yaml

REPO_ROOT = Path(__file__).resolve().parents[3]
OUT_DIR = Path(__file__).resolve().parent


def walk_files(roots, exts=None, skip_tests=True, skip_vendor=True):
    for root in roots:
        p = REPO_ROOT / root
        if p.is_file():
            yield p
            continue
        if not p.exists():
            continue
        for dirpath, dirnames, filenames in os.walk(p):
            if skip_vendor and "vendor" in dirnames:
                dirnames.remove("vendor")
            for fn in sorted(filenames):
                if skip_tests and fn.endswith("_test.go"):
                    continue
                if exts and not any(fn.endswith(e) for e in exts):
                    continue
                yield Path(dirpath) / fn


def rel(path):
    return str(path.relative_to(REPO_ROOT))


def flatten_schema(schema, prefix="", required_set=None):
    out = {}
    if not isinstance(schema, dict):
        return out
    req = set(schema.get("required") or [])
    props = schema.get("properties") or {}
    for k, v in sorted(props.items()):
        fpath = f"{prefix}.{k}" if prefix else k
        info = {}
        for key in ("type", "format", "default", "enum", "pattern", "minimum", "maximum",
                    "minLength", "maxLength", "minItems", "maxItems", "nullable"):
            if key in v:
                info[key] = v[key]
        if k in req:
            info["required"] = True
        if "x-kubernetes-preserve-unknown-fields" in v:
            info["preserveUnknownFields"] = v["x-kubernetes-preserve-unknown-fields"]
        if "x-kubernetes-validations" in v:
            info["validations"] = [
                {"rule": r.get("rule"), "message": r.get("message")}
                for r in v["x-kubernetes-validations"]
                if isinstance(r, dict)
            ]
        out[fpath] = info
        if v.get("type") == "object" and "properties" in v:
            out.update(flatten_schema(v, fpath, req))
        elif v.get("type") == "object" and isinstance(v.get("additionalProperties"), dict):
            ap = v["additionalProperties"]
            out.update(flatten_schema(ap, f"{fpath}.*", None))
        elif v.get("type") == "array" and isinstance(v.get("items"), dict):
            items = v["items"]
            item_info = {}
            for key in ("type", "format", "enum", "pattern", "minimum", "maximum", "minLength", "maxLength"):
                if key in items:
                    item_info[key] = items[key]
            if item_info:
                out[f"{fpath}[]"] = item_info
            if "properties" in items:
                out.update(flatten_schema(items, f"{fpath}[]", None))
    return out


def extract_crds():
    chart_dir = REPO_ROOT / "charts/kubeadp/crds"
    deploy_dir = REPO_ROOT / "deploy/crds"
    crds = {}
    diff_lines = []

    chart_files = sorted(f.name for f in chart_dir.glob("*.yaml"))
    deploy_files = sorted(f.name for f in deploy_dir.glob("*.yaml"))
    only_chart = sorted(set(chart_files) - set(deploy_files))
    only_deploy = sorted(set(deploy_files) - set(chart_files))
    if only_chart:
        diff_lines.append(f"Only in charts/kubeadp/crds: {only_chart}")
    if only_deploy:
        diff_lines.append(f"Only in deploy/crds: {only_deploy}")
    for fn in sorted(set(chart_files) & set(deploy_files)):
        same = filecmp.cmp(chart_dir / fn, deploy_dir / fn, shallow=False)
        diff_lines.append(f"{fn}: {'IDENTICAL' if same else 'DIFFERENT'}")

    for fn in chart_files:
        doc = yaml.safe_load((chart_dir / fn).read_text())
        if not doc or doc.get("kind") != "CustomResourceDefinition":
            continue
        name = doc["metadata"]["name"]
        spec = doc["spec"]
        versions = {}
        for ver in spec.get("versions", []):
            vname = ver["name"]
            schema = (ver.get("schema") or {}).get("openAPIV3Schema") or {}
            versions[vname] = {
                "served": ver.get("served", False),
                "storage": ver.get("storage", False),
                "subresources": ver.get("subresources", {}),
                "additionalPrinterColumns": [
                    c.get("name") for c in (ver.get("additionalPrinterColumns") or [])
                ],
                "fields": flatten_schema(schema),
            }
        crds[name] = {
            "group": spec.get("group"),
            "kind": spec.get("names", {}).get("kind"),
            "plural": spec.get("names", {}).get("plural"),
            "shortNames": spec.get("names", {}).get("shortNames", []),
            "scope": spec.get("scope"),
            "versions": versions,
        }

    (OUT_DIR / "crds.json").write_text(json.dumps(crds, indent=2, sort_keys=True) + "\n")
    (OUT_DIR / "crds_diff.txt").write_text("\n".join(diff_lines) + "\n")


def extract_routes():
    authz_text = (REPO_ROOT / "internal/server/authz.go").read_text()
    rule_re = re.compile(
        r'\{Method:\s*http\.Method(\w+),\s*Pattern:\s*"([^"]+)",\s*Resource:\s*"([^"]+)",\s*Verb:\s*"([^"]+)"(?:,\s*Subresource:\s*"([^"]*)")?\}'
    )
    authz_map = {}
    for m in rule_re.finditer(authz_text):
        method = m.group(1).upper()
        pattern = m.group(2)
        authz_map[(method, pattern)] = {
            "resource": m.group(3),
            "verb": m.group(4),
            "subresource": m.group(5) or "",
        }

    # Parse server.go route registrations with prefix tracking
    server_text = (REPO_ROOT / "internal/server/server.go").read_text()
    routes_found = []
    prefix_stack = []
    lines = server_text.splitlines()
    route_re = re.compile(r'r\.(Get|Post|Put|Patch|Delete|Handle|HandleFunc)\("([^"]+)",\s*([^)]+)\)')
    route_group_re = re.compile(r'r\.Route\("([^"]+)",\s*func')
    for idx, line in enumerate(lines, 1):
        stripped = line.strip()
        if stripped.startswith("//"):
            continue
        gm = route_group_re.search(line)
        if gm:
            prefix_stack.append((gm.group(1), line.count("{") - line.count("}")))
            continue
        rm = route_re.search(line)
        if rm:
            method = rm.group(1).upper()
            subpath = rm.group(2)
            handler = rm.group(3).strip()
            prefix = "".join(p for p, _ in prefix_stack)
            full_path = (prefix + subpath).replace("//", "/")
            if not full_path.startswith("/"):
                full_path = "/" + full_path
            # Look up authz rule (with/without trailing slash)
            az = authz_map.get((method, full_path))
            if az is None and full_path.endswith("/"):
                az = authz_map.get((method, full_path.rstrip("/")))
            if az is None and not full_path.endswith("/"):
                az = authz_map.get((method, full_path + "/"))
            routes_found.append({
                "method": method,
                "path": full_path,
                "handler": handler,
                "source_line": f"internal/server/server.go:{idx}",
                "authz": az,
            })
        # Simple brace tracking for r.Route blocks
        if prefix_stack:
            delta = line.count("{") - line.count("}")
            if delta != 0:
                p, depth = prefix_stack[-1]
                depth += delta
                if depth <= 0:
                    prefix_stack.pop()
                else:
                    prefix_stack[-1] = (p, depth)

    # Also include any RouteAuthzTable entries directly
    table_entries = []
    for (method, pattern), az in sorted(authz_map.items(), key=lambda x: (x[0][1], x[0][0])):
        table_entries.append({
            "method": method,
            "path": pattern,
            "resource": az["resource"],
            "verb": az["verb"],
            "subresource": az["subresource"],
        })

    data = {
        "authz_table": table_entries,
        "server_routes": sorted(routes_found, key=lambda x: (x["path"], x["method"])),
    }
    (OUT_DIR / "routes.json").write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")


def extract_conditions():
    cond_types = set()
    cond_reasons = set()
    type_reason_pairs = set()

    # Match Type: "Foo" / ConditionType = "Foo"
    const_re = re.compile(r'(Condition\w+|Reason\w+)\s*=\s*"([^"]+)"')
    cond_lit_re = re.compile(r'metav1\.Condition\{[^}]*Type:\s*("([^"]+)"|[A-Za-z0-9_.]+)[^}]*Reason:\s*("([^"]+)"|[A-Za-z0-9_.]+)', re.S)
    set_cond_re = re.compile(r'setCondition\([^,]+,\s*("([^"]+)"|[A-Za-z0-9_.]+),\s*[^,]+,\s*("([^"]+)"|[A-Za-z0-9_.]+)')
    cond_struct_re = re.compile(r'Type:\s*"([A-Z][A-Za-z0-9]+)",\s*Status:\s*metav1\.Condition\w+,\s*Reason:\s*"([A-Za-z0-9]+)"')

    consts = {}
    for p in walk_files(["api", "internal", "cmd"], exts=[".go"]):
        text = p.read_text(errors="replace")
        for m in const_re.finditer(text):
            name, val = m.group(1), m.group(2)
            consts[name] = val
            if name.startswith("Condition"):
                cond_types.add(val)
            elif name.startswith("Reason"):
                cond_reasons.add(val)

    def resolve(tok):
        tok = tok.strip()
        if tok.startswith('"') and tok.endswith('"'):
            return tok[1:-1]
        base = tok.split(".")[-1]
        return consts.get(base, tok)

    for p in walk_files(["api", "internal", "cmd"], exts=[".go"]):
        text = p.read_text(errors="replace")
        for m in cond_lit_re.finditer(text):
            t = resolve(m.group(1))
            r = resolve(m.group(3))
            type_reason_pairs.add((t, r))
            if t and t[0].isupper() and '"' not in t:
                cond_types.add(t)
            if r and r[0].isupper() and '"' not in r:
                cond_reasons.add(r)
        for m in set_cond_re.finditer(text):
            t = resolve(m.group(1))
            r = resolve(m.group(3))
            type_reason_pairs.add((t, r))
        for m in cond_struct_re.finditer(text):
            type_reason_pairs.add((m.group(1), m.group(2)))
            cond_types.add(m.group(1))
            cond_reasons.add(m.group(2))

    # Also pull Condition* constants from api/v1alpha1 specifically
    by_type = {}
    for t, r in sorted(type_reason_pairs):
        by_type.setdefault(t, set()).add(r)

    result = {
        "constants": dict(sorted(consts.items())),
        "types": sorted(cond_types),
        "reasons": sorted(cond_reasons),
        "type_reason_pairs": {k: sorted(v) for k, v in sorted(by_type.items())},
    }
    (OUT_DIR / "conditions.json").write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")


def extract_events():
    events = set()
    ev_re = re.compile(r'\.Eventf?\([^,]+,\s*[^,]+,\s*(?:corev1\.)?EventType(\w+),\s*("([^"]+)"|[A-Za-z0-9_.]+)(?:,\s*("([^"]+)"|[A-Za-z0-9_.]+))?')
    ev_old_re = re.compile(r'\.Eventf?\([^,]+,\s*(?:corev1\.)?EventType(\w+),\s*("([^"]+)"|[A-Za-z0-9_.]+)')
    for p in walk_files(["internal", "cmd"], exts=[".go"]):
        text = p.read_text(errors="replace")
        for m in ev_re.finditer(text):
            etype = m.group(1)
            reason = m.group(3) if m.group(3) else m.group(2)
            action = m.group(5) if m.group(5) else (m.group(4) or "")
            events.add(f"{etype}\t{reason}\t{action}\t{rel(p)}")
        for m in ev_old_re.finditer(text):
            etype = m.group(1)
            reason = m.group(3) if m.group(3) else m.group(2)
            events.add(f"{etype}\t{reason}\t\t{rel(p)}")
    (OUT_DIR / "events.txt").write_text("\n".join(sorted(events)) + "\n")


def extract_metadata_keys():
    key_re = re.compile(r'"(kubeadp\.io/[A-Za-z0-9_.\-/]+)"')
    keys = {}
    for p in walk_files(["api", "internal", "cmd", "charts", "deploy"], exts=[".go", ".yaml", ".yml", ".tpl"]):
        text = p.read_text(errors="replace")
        for m in key_re.finditer(text):
            k = m.group(1)
            keys.setdefault(k, set()).add(rel(p))
        # Also unquoted in yaml
        if p.suffix in (".yaml", ".yml", ".tpl"):
            for m in re.finditer(r'(kubeadp\.io/[A-Za-z0-9_.\-]+)', text):
                k = m.group(1)
                keys.setdefault(k, set()).add(rel(p))

    out = {k: sorted(v) for k, v in sorted(keys.items())}
    (OUT_DIR / "metadata_keys.json").write_text(json.dumps(out, indent=2, sort_keys=True) + "\n")


def extract_metrics():
    metrics = []
    vec_re = re.compile(
        r'prometheus\.New(Gauge|Counter|Histogram|Summary)(?:Vec)?\(\s*prometheus\.\w+Opts\{([^}]*)\}(?:,\s*\[\]string\{([^}]*)\})?',
        re.S,
    )
    for p in walk_files(["internal", "cmd"], exts=[".go"]):
        text = p.read_text(errors="replace")
        for m in vec_re.finditer(text):
            mtype = m.group(1).lower()
            opts = m.group(2)
            labels_raw = m.group(3) or ""
            nm = re.search(r'Name:\s*"([^"]+)"', opts)
            ns = re.search(r'Namespace:\s*"([^"]+)"', opts)
            sub = re.search(r'Subsystem:\s*"([^"]+)"', opts)
            hlp = re.search(r'Help:\s*"([^"]+)"', opts)
            name = "_".join(x for x in [ns.group(1) if ns else "", sub.group(1) if sub else "", nm.group(1) if nm else ""] if x)
            labels = re.findall(r'"([^"]+)"', labels_raw)
            if name:
                metrics.append({
                    "name": name,
                    "type": mtype,
                    "labels": labels,
                    "help": hlp.group(1) if hlp else "",
                    "file": rel(p),
                })
    metrics.sort(key=lambda x: x["name"])
    (OUT_DIR / "metrics.json").write_text(json.dumps(metrics, indent=2, sort_keys=True) + "\n")


def extract_env_vars():
    envs = set()
    rx_get = re.compile(r'os\.(?:Getenv|LookupEnv)\("([A-Z0-9_]+)"\)')
    rx_ev = re.compile(r'Name:\s*"([A-Z][A-Z0-9_]{2,})"')
    rx_k = re.compile(r'\b(KUBEADP_[A-Z0-9_]+|A2A_[A-Z0-9_]+|AGENT_ORCHESTRATE_[A-Z0-9_]+|OPENCODE_[A-Z0-9_]+)\b')
    for p in walk_files(["api", "internal", "cmd", "charts/kubeadp/templates"], exts=[".go", ".yaml", ".tpl"]):
        text = p.read_text(errors="replace")
        for m in rx_get.finditer(text):
            envs.add(m.group(1))
        for m in rx_k.finditer(text):
            envs.add(m.group(1))
        if p.suffix == ".go" and "EnvVar" in text:
            for m in rx_ev.finditer(text):
                if "_" in m.group(1):
                    envs.add(m.group(1))
    (OUT_DIR / "env_vars.txt").write_text("\n".join(sorted(envs)) + "\n")


def extract_cli_flags():
    flags = []
    rx = re.compile(r'\.(String|StringVar|Bool|BoolVar|Int|IntVar|Int64|Duration|DurationVar|StringSlice|StringArray)(?:P)?\(\s*(?:&[A-Za-z0-9_.]+\s*,\s*)?"([^"]+)"(?:,\s*(?:"[^"]*"\s*,\s*)?([^,\n)]+))?')
    for p in walk_files(["cmd"], exts=[".go"]):
        text = p.read_text(errors="replace")
        for idx, line in enumerate(text.splitlines(), 1):
            for m in rx.finditer(line):
                ftype = m.group(1)
                fname = m.group(2)
                flags.append(f"{fname}\t{ftype}\t{rel(p)}:{idx}")
    flags.sort()
    (OUT_DIR / "cli_flags.txt").write_text("\n".join(flags) + "\n")


def flatten_yaml(obj, prefix=""):
    out = {}
    if isinstance(obj, dict):
        if not obj and prefix:
            out[prefix] = {}
        for k, v in obj.items():
            key = f"{prefix}.{k}" if prefix else str(k)
            if isinstance(v, dict) and v:
                out.update(flatten_yaml(v, key))
            else:
                out[key] = v
    else:
        out[prefix] = obj
    return out


def extract_chart_values():
    vpath = REPO_ROOT / "charts/kubeadp/values.yaml"
    data = yaml.safe_load(vpath.read_text()) or {}
    flat = flatten_yaml(data)
    (OUT_DIR / "chart_values.json").write_text(json.dumps(flat, indent=2, sort_keys=True) + "\n")


def extract_k8s_objects():
    items = set()
    # Look for ObjectMeta Name patterns in controller builders
    rx = re.compile(r'ObjectMeta\{\s*Name:\s*([^,\n]+)')
    kind_rx = re.compile(r'(&(?:appsv1|corev1|rbacv1|networkingv1|batchv1|admissionv1)\.[A-Za-z]+)\{')
    for p in walk_files(["internal/controller", "internal/a2a"], exts=[".go"]):
        text = p.read_text(errors="replace")
        lines = text.splitlines()
        for i, line in enumerate(lines):
            km = kind_rx.search(line)
            if km:
                window = "\n".join(lines[i:i + 8])
                nm = rx.search(window)
                if nm:
                    items.add(f"{km.group(1).lstrip('&')}\t{nm.group(1).strip()}\t{rel(p)}:{i+1}")
    (OUT_DIR / "k8s_objects.txt").write_text("\n".join(sorted(items)) + "\n")


def main():
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    extract_crds()
    extract_routes()
    extract_conditions()
    extract_events()
    extract_metadata_keys()
    extract_metrics()
    extract_env_vars()
    extract_cli_flags()
    extract_chart_values()
    extract_k8s_objects()
    print("Extracted all contracts to", OUT_DIR)


if __name__ == "__main__":
    main()
