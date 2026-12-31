#!/usr/bin/env python3
"""Compares names in the hand-written documentation with the code.

`spec.…` and `status.…` paths must exist in a CRD, CamelCase words in backticks must
occur in the Go, Rust or console sources, bold labels in numbered steps must occur in
the console sources, kubeadp.io keys and Helm values must exist.
"""
import glob
import os
import re
import sys

import yaml

AGENTS_MD_MAX_BYTES = 24000
SKIP = ("/reference/resources/", "/reference/helm-values", "/reference/rest-api", "/reference/command-line", "/upgrade-", "/releases/")


def read(*patterns):
    text = []
    for pattern in patterns:
        for path in glob.glob(pattern, recursive=True):
            if "_test.go" in path or "__tests__" in path or "/node_modules/" in path:
                continue
            with open(path, encoding="utf-8", errors="replace") as fh:
                text.append(fh.read())
    return "\n".join(text)


def known(schema, parts):
    """True when the path can be followed; free-form objects accept everything."""
    while schema.get("type") == "array":
        schema = schema.get("items", {})
    if not parts:
        return True
    if schema.get("x-kubernetes-preserve-unknown-fields") or "properties" not in schema:
        return "properties" not in schema and schema.get("type") in (None, "object") or bool(schema.get("x-kubernetes-preserve-unknown-fields"))
    child = schema["properties"].get(parts[0])
    return child is not None and known(child, parts[1:])


def main():
    crds = []
    for path in glob.glob("deploy/crds/*.yaml"):
        with open(path) as fh:
            crds.append(yaml.safe_load(fh)["spec"]["versions"][0]["schema"]["openAPIV3Schema"])
    with open("charts/kubeadp/values.yaml") as fh:
        values = yaml.safe_load(fh)
    code = read("api/**/*.go", "internal/**/*.go", "cmd/**/*.go", "src/kubeadp-agent/src/**/*.rs", "ui/src/**/*.ts*", "charts/kubeadp/**/*.yaml")
    console = read("ui/src/**/*.ts*")
    problems = []
    for path in sorted(glob.glob("website/docs/**/*.md*", recursive=True)):
        if any(part in path for part in SKIP):
            continue
        with open(path) as fh:
            text = fh.read()
        prose = re.sub(r"```.*?```", "", text, flags=re.S)
        for n, line in enumerate(prose.split("\n"), 1):
            for word in re.findall(r"`([^`]+)`", line):
                name = re.split(r"[:=\s]", word)[0].rstrip(".")
                if re.fullmatch(r"(spec|status)(\.[A-Za-z0-9]+(\[[^\]]*\])?)+", name):
                    parts = re.sub(r"\[[^\]]*\]", "", name).split(".")
                    if not any(known(crd, parts) for crd in crds):
                        problems.append((path, f"field {name}"))
                elif re.fullmatch(r"(controller|server|agent|webhook|rbac|kubeadpConfig|hooks)(\.[A-Za-z0-9]+)+", name):
                    here = values
                    for part in name.split("."):
                        here = here.get(part) if isinstance(here, dict) else None
                        if here is None:
                            break
                    if here is None and name not in code:
                        problems.append((path, f"Helm value {name}"))
                elif re.fullmatch(r"([A-Z][a-z0-9]+){2,}", word) or re.match(r"kubeadp\.io/\w", word):
                    if name not in code:
                        problems.append((path, f"name {word}"))
            # A numbered step names what the reader clicks.
            if re.match(r"\s*\d+\. ", line):
                for label in re.findall(r"\*\*([^*`]+)\*\*", line):
                    # "Do this:" introduces the step and is no label.
                    if not label.endswith(":") and any(part.strip(" .") not in console for part in label.split("→")):
                        problems.append((path, f"console label {label}"))
    for path, what in dict.fromkeys(problems):
        print(f"{path}: {what} does not exist")
    if os.path.isfile("AGENTS.md"):
        size = os.path.getsize("AGENTS.md")
        if size > AGENTS_MD_MAX_BYTES:
            print(f"AGENTS.md: size {size} bytes exceeds the {AGENTS_MD_MAX_BYTES}-byte limit (Antigravity truncates rule files above this size); move descriptions to docs and keep rules and links")
            problems.append(("AGENTS.md", f"size {size} > {AGENTS_MD_MAX_BYTES}"))
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
