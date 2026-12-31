#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Check the documentation site: links, anchors, menu coverage, wording.

Checks (standard library only):
  - every relative Markdown link resolves to a file, and its anchor (if any)
    exists in the target page (GitHub-style heading slugs)
  - every in-page ``#anchor`` link resolves to a heading of the same page
  - every absolute site link ``/kubeadp/...`` resolves to a docs page or a
    static file
  - every page under website/docs appears exactly once in the sidebar
    (website/sidebars.ts)
  - no TODO/FIXME/XXX wording outside fenced code blocks
  - word count per page; hand-written pages above 1100 words get a WARNING
    (generated reference pages are exempt from the limit)

Exit code: 1 on any error, 0 otherwise (warnings do not fail the run).
"""

import os
import re
import sys
import unicodedata

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
DOCS = os.path.join(ROOT, "website", "docs")
STATIC = os.path.join(ROOT, "website", "static")
SIDEBAR = os.path.join(ROOT, "website", "sidebars.ts")

WORD_LIMIT = 1100
TODO_RE = re.compile(r"\b(TODO|FIXME|XXX)\b")
MD_LINK_RE = re.compile(r"\[([^\]]*)\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)")
HEADING_RE = re.compile(r"^(#{1,6})\s+(.*)$")
FENCE_RE = re.compile(r"^(```|~~~)")

# Generated reference pages are excluded from the word-count limit.
GENERATED_RE = re.compile(
    r"^reference/(resources/.+|helm-values|command-line|rest-api)\.md$"
)


def slugify(text):
    """GitHub-style heading slug (github-slugger compatible for our text)."""
    # unwrap inline links and images, keep their text
    text = re.sub(r"!\[([^\]]*)\]\([^)]*\)", r"\1", text)
    text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", text)
    # inline code and formatting markers
    text = text.replace("`", "")
    text = re.sub(r"\*{1,2}([^*]*)\*{1,2}", r"\1", text)
    text = re.sub(r"_{1,2}([^_]*)_{1,2}", r"\1", text)
    text = text.strip().lower()
    # drop HTML-like tags
    text = re.sub(r"</?[a-zA-Z][^>]*>", "", text)
    text = unicodedata.normalize("NFKD", text)
    out = []
    for ch in text:
        if ch.isalnum() or ch in " -_":
            out.append(ch)
    slug = re.sub(r"\s+", "-", "".join(out).strip())
    return slug


def code_free_lines(path):
    """Yield (lineno, line, in_code) for a markdown file."""
    in_code = False
    with open(path, encoding="utf-8") as fh:
        for lineno, line in enumerate(fh, 1):
            if FENCE_RE.match(line.strip()):
                in_code = not in_code
                yield lineno, line, in_code
                continue
            yield lineno, line, in_code


def collect_headings(path):
    """Set of heading slugs, counting duplicates like GitHub."""
    slugs = {}
    counts = {}
    for _lineno, line, in_code in code_free_lines(path):
        if in_code:
            continue
        m = HEADING_RE.match(line)
        if not m:
            continue
        base = slugify(m.group(2))
        if not base:
            continue
        n = counts.get(base, 0)
        counts[base] = n + 1
        slugs[base if n == 0 else "{}-{}".format(base, n)] = True
    return slugs


def word_count(path):
    """Words of the page, excluding fenced code blocks."""
    n = 0
    for _lineno, line, in_code in code_free_lines(path):
        if in_code:
            continue
        text = re.sub(r"!\[[^\]]*\]\([^)]*\)", "", line)
        text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", text)
        n += len(text.split())
    return n


def doc_link_target(rel):
    """website path for a /kubeadp/... site link, or None to skip."""
    if rel.startswith("/kubeadp/docs/"):
        base = rel[len("/kubeadp/docs/"):]
        candidates = [
            os.path.join(DOCS, base + ".md"),
            os.path.join(DOCS, base, "index.md"),
        ]
        return candidates
    if rel.startswith("/kubeadp/blog") or rel.startswith("/kubeadp/blog/"):
        return None  # blog content is not in this repository
    if rel == "/kubeadp/" or rel == "/kubeadp":
        return None
    return [os.path.join(STATIC, rel[len("/kubeadp/"):]),
            os.path.join(STATIC, rel[len("/kubeadp/"):], "index.html")]


def check_markdown(path, rel, errors, warnings):
    headings = collect_headings(path)
    words = word_count(path)
    for lineno, line, in_code in code_free_lines(path):
        if in_code:
            continue
        # The site compiles the pages as MDX: a bare < or { is code there.
        cells = re.split(r"(?<!\\)\|", line) if line.lstrip().startswith("|") else [line]
        for cell in cells:
            bare = re.sub(r"(`+).+?\1", "", cell)
            if re.search(r"<(?!/?(br|a|img)\b)|(?<!\\)[{}]", bare):
                errors.append("{}:{}: < or {{ outside of a code span".format(rel, lineno))
        for m in TODO_RE.finditer(line):
            errors.append("{}:{}: wording \"{}\"".format(rel, lineno, m.group(1)))
        for lm in MD_LINK_RE.finditer(line):
            target = lm.group(2).strip()
            if target.startswith(("http://", "https://", "mailto:", "#")):
                if target.startswith("#"):
                    anchor = target[1:]
                    if anchor and anchor not in headings:
                        errors.append(
                            "{}:{}: broken anchor #{}".format(rel, lineno, anchor)
                        )
                continue
            if target.startswith("/kubeadp"):
                cands = doc_link_target(target)
                if cands is not None and not any(os.path.exists(c) for c in cands):
                    errors.append(
                        "{}:{}: broken site link {}".format(rel, lineno, target)
                    )
                continue
            if target.startswith("/"):
                if not os.path.exists(os.path.join(STATIC, target.lstrip("/"))):
                    errors.append("{}:{}: broken file {}".format(rel, lineno, target))
                continue
            # relative link
            file_part, _, anchor = target.partition("#")
            if not file_part:
                if anchor and anchor not in headings:
                    errors.append(
                        "{}:{}: broken anchor #{}".format(rel, lineno, anchor)
                    )
                continue
            target_path = os.path.normpath(
                os.path.join(os.path.dirname(path), file_part)
            )
            if not os.path.exists(target_path):
                errors.append(
                    "{}:{}: broken link {}".format(rel, lineno, target)
                )
                continue
            if anchor and os.path.basename(target_path).endswith(".md"):
                target_headings = collect_headings(target_path)
                if anchor not in target_headings:
                    errors.append(
                        "{}:{}: broken anchor {}#{}".format(
                            rel, lineno, file_part, anchor
                        )
                    )
    return words


def sidebar_ids():
    """Set of docs ids referenced in website/sidebars.ts."""
    with open(SIDEBAR, encoding="utf-8") as fh:
        text = fh.read()
    # category labels and types are no paths and name no page
    return [i for i in re.findall(r"'([a-z0-9][A-Za-z0-9_./-]*)'", text)
            if "/" in i or os.path.exists(os.path.join(DOCS, i + ".md"))]


def main():
    errors = []
    warnings = []
    scope = sys.argv[1] if len(sys.argv) > 1 else ""

    pages = []
    for dirpath, dirnames, filenames in os.walk(DOCS):
        dirnames.sort()
        for fn in sorted(filenames):
            if fn.endswith(".md"):
                full = os.path.join(dirpath, fn)
                rel = os.path.relpath(full, DOCS).replace(os.sep, "/")
                if scope and not (rel == scope or rel.startswith(scope + "/")):
                    continue
                pages.append((rel, full))
    if not pages:
        errors.append("no documentation pages found under website/docs")

    words_by_page = {}
    for rel, full in pages:
        words_by_page[rel] = check_markdown(full, rel, errors, warnings)

    # sidebar coverage: every page exactly once, every menu id a page
    # (only for a full scan; a scoped run cannot see the whole tree)
    if not scope:
        ids = sidebar_ids()
        page_set = {rel[:-len(".md")] for rel, _ in pages}
        id_set = set(ids)
        for dup in sorted({i for i in ids if ids.count(i) > 1}):
            errors.append("sidebar lists \"{}\" more than once".format(dup))
        for missing in sorted(page_set - id_set):
            errors.append("page missing from sidebar: {}".format(missing))
        for unknown in sorted(id_set - page_set):
            errors.append("sidebar entry without a page: {}".format(unknown))

    # word counts
    print("word count per page:")
    for rel in sorted(words_by_page):
        count = words_by_page[rel]
        marker = ""
        if GENERATED_RE.match(rel):
            marker = " (generated)"
        elif count > WORD_LIMIT:
            marker = " WARNING: above {} words".format(WORD_LIMIT)
            warnings.append("{}: {} words".format(rel, count))
        print("  {:>6}  {}{}".format(count, rel, marker))

    if warnings:
        print("\n{} warning(s):".format(len(warnings)))
        for w in warnings:
            print("  WARNING " + w)
    if errors:
        print("\n{} error(s):".format(len(errors)))
        for e in errors:
            print("  ERROR   " + e)
        return 1
    print("\nall checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
