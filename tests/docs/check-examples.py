#!/usr/bin/env python3
"""Checks the YAML examples of the documentation against the CRD schemas.

Every fenced yaml block with a kubeadp.io object is checked for unknown fields,
missing required fields, wrong types and values outside an enum. A block that shows
the state before an upgrade is skipped with `{/* example: old */}` above it.
"""
import glob
import re
import sys

import yaml

FENCE = re.compile(r"^([ \t]*)```ya?ml[^\n]*\n(.*?)^\1```", re.M | re.S)
# Required by the controller or server for a real run, not always by the CRD schema.
NEEDED = {
    "Job": [("agentRef",), ("project",), ("model",)],
    "CronJob": [
        ("jobTemplate", "spec", "agentRef"),
        ("jobTemplate", "spec", "project"),
        ("jobTemplate", "spec", "model"),
    ],
    "AgentSession": [("agentRef",), ("project",), ("model",)],
}
# kubectl subcommands where bare job/jobs/cronjob/cronjobs match batch/v1 instead of kubeadp.io.
BARE_KUBECTL = re.compile(
    r"\bkubectl\s+(?:-[A-Za-z-]+\s+\S+\s+)*"
    r"(?:get|describe|delete|annotate|edit|patch|watch|logs|wait|label)\s+"
    r"(?:[a-z0-9._-]+,)*"
    r"(?<![a-z0-9._-])(jobs?|cronjobs?)(?![a-z0-9._-])"
)
CODE_SPAN = re.compile(r"`([^`\n]+)`")
BASH_FENCE = re.compile(r"^([ \t]*)```(?:bash|sh|shell|console)?[^\n]*\n(.*?)^\1```", re.M | re.S)
TYPES = {"object": dict, "array": list, "string": str, "boolean": bool, "integer": int, "number": (int, float)}


def schemas(root):
    found = {}
    for path in glob.glob(f"{root}/charts/kubeadp/crds/*.yaml"):
        with open(path) as fh:
            crd = yaml.safe_load(fh)
        for version in crd["spec"]["versions"]:
            found[crd["spec"]["names"]["kind"]] = version["schema"]["openAPIV3Schema"]
    return found


def problems(value, schema, path):
    if schema.get("x-kubernetes-int-or-string") or schema.get("x-kubernetes-preserve-unknown-fields"):
        return
    want = TYPES.get(schema.get("type"))
    if want and (not isinstance(value, want) or (isinstance(value, bool) and want is not bool)):
        yield f"{path}: is not of type {schema['type']}"
        return
    if "enum" in schema and value not in schema["enum"]:
        yield f"{path}: {value!r} is not one of {schema['enum']}"
    if isinstance(value, list):
        for i, item in enumerate(value):
            yield from problems(item, schema.get("items", {}), f"{path}[{i}]")
    if isinstance(value, dict):
        props, extra = schema.get("properties"), schema.get("additionalProperties")
        for key in schema.get("required", []):
            # The API server fills in a default before it checks.
            if key not in value and "default" not in (props or {}).get(key, {}):
                yield f"{path}.{key}: is required"
        for key, item in value.items():
            if props and key in props:
                yield from problems(item, props[key], f"{path}.{key}")
            elif isinstance(extra, dict):
                yield from problems(item, extra, f"{path}.{key}")
            elif props is not None and not extra:
                yield f"{path}.{key}: unknown field"


def main(root):
    known, bad, checked = schemas(root), 0, 0
    files = [f for p in ("*.md", "docs/**/*.md", "website/docs/**/*.md", "charts/kubeadp/*.md", "deploy/**/*.md")
             for f in glob.glob(f"{root}/{p}", recursive=True)]
    for path in sorted(files):
        with open(path) as fh:
            text = fh.read()
        for match in FENCE.finditer(text):
            line = text.count("\n", 0, match.start()) + 1
            if text[: match.start()].rstrip().endswith("{/* example: old */}"):
                continue
            indent = match.group(1)
            block = "\n".join(l.removeprefix(indent) for l in match.group(2).split("\n"))
            try:
                docs = [d for d in yaml.safe_load_all(block) if isinstance(d, dict)]
            except yaml.YAMLError as err:
                if "kubeadp.io/" in block:
                    bad += 1
                    print(f"{path}:{line}: not valid YAML: {str(err).splitlines()[0]}")
                continue
            for doc in docs:
                schema = known.get(doc.get("kind"))
                if schema is None or not str(doc.get("apiVersion", "")).startswith("kubeadp.io/"):
                    continue
                checked += 1
                for key, item in doc.items():
                    if key in ("apiVersion", "kind", "metadata", "status"):
                        continue
                    for text_ in problems(item, schema["properties"].get(key, {"properties": {}, "type": "object"}), key):
                        bad += 1
                        print(f"{path}:{line}: {doc['kind']}: {text_}")
                for keys in NEEDED.get(doc["kind"], []):
                    value = doc.get("spec")
                    for key in keys:
                        value = value.get(key) if isinstance(value, dict) else None
                    if not value:
                        bad += 1
                        print(f"{path}:{line}: {doc['kind']}: spec.{'.'.join(keys)}: is needed for a run")
        # Check kubectl commands in fenced shell blocks and inline code spans for bare job/jobs/cronjob/cronjobs.
        for match in BASH_FENCE.finditer(text):
            if text[: match.start()].rstrip().endswith("{/* example: old */}"):
                continue
            block_start = text.count("\n", 0, match.start()) + 1
            for offset, line_text in enumerate(match.group(2).splitlines(), start=1):
                if line_text.lstrip().startswith("#"):
                    continue
                m = BARE_KUBECTL.search(line_text)
                if m:
                    bad += 1
                    print(f"{path}:{block_start + offset}: bare kubectl resource {m.group(1)!r} (use {m.group(1)}.kubeadp.io)")
        # Strip fenced blocks before checking inline code spans.
        no_fences = re.sub(r"```.*?```", lambda x: "\n" * x.group(0).count("\n"), text, flags=re.S)
        for match in CODE_SPAN.finditer(no_fences):
            m = BARE_KUBECTL.search(match.group(1))
            if m:
                line = no_fences.count("\n", 0, match.start()) + 1
                bad += 1
                print(f"{path}:{line}: bare kubectl resource {m.group(1)!r} in code span (use {m.group(1)}.kubeadp.io)")
    print(f"{checked} examples checked, {bad} problems")
    return 1 if bad or not checked else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else "."))
