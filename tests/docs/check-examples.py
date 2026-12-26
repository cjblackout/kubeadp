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
# Required by the controller, not by the schema.
NEEDED = {"Job": [("project",)], "CronJob": [("jobTemplate", "spec", "project")]}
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
    print(f"{checked} examples checked, {bad} problems")
    return 1 if bad or not checked else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1] if len(sys.argv) > 1 else "."))
