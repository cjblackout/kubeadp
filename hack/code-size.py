#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Size of the handwritten product code, measured in tokens.

Comments, blank lines and formatting do not count, so that fewer comments or
denser lines are no smaller code. Tests, generated files and dependencies are
left out.

  hack/code-size.py <commit>...                    totals by area
  hack/code-size.py --files <base> <commit> [path...]  the changed files, and
      what got worse for a reader: lost comments, long lines, functions that
      follow each other without a blank line (exit 1)
"""
import collections
import io
import re
import subprocess
import sys
import tarfile

SKIP = re.compile(
    r"(^|/)(vendor|node_modules|dist|testdata|tests?|__tests__|mocks?|e2e|fake|website|docs|hack)(/|$)"
    r"|_test\.go$|_tests?\.rs$|\.test\.tsx?$|\.spec\.ts$|zz_generated|\.gen\.ts|generated|openapi.*\.ts$")
CODE = re.compile(r"\.(go|rs|tsx?)$")
CHAR = r"'(?:\\[^\n]{1,10}?|[^'\\\n])'"
STRINGS = {
    "rs": r'b?r(#*)"[\s\S]*?"\1|"(?:\\[\s\S]|[^"\\])*"|' + CHAR,
    "go": r'()`[^`]*`|"(?:\\.|[^"\\\n])*"|' + CHAR,
    "ts": r"""()`(?:\\[\s\S]|[^`\\])*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'""",
}
STRINGS["tsx"] = STRINGS["ts"]
LEXERS = {kind: re.compile(r"(?P<comment>//[^\n]*|/\*[\s\S]*?\*/)|(?P<token>" + text.replace("\\1", "\\3") + r"|\w+|[^\w\s])")
          for kind, text in STRINGS.items()}
RUST_TESTS = re.compile(
    r"(?m)^( *)#\[cfg\((?:test|all\(test[^\n]*)\)\]\n(?: *#\[[^\n]*\n)* *(?:pub(?:\([a-z]+\))? )?mod \w+ \{\n")
LONG_LINE = 140


def area(path):
    if path.endswith(".rs"):
        return "agent (Rust)"
    return "console" if path.startswith("ui/") else "operator (Go)"


def product_code(path, text):
    """The text without the test modules of a Rust file."""
    if not path.endswith(".rs"):
        return text
    out, at = [], 0
    for m in RUST_TESTS.finditer(text):
        if m.start() < at:
            continue
        end = re.compile(r"(?m)^" + m[1] + r"\}\n?").search(text, m.end())
        out.append(text[at:m.start()])
        at = end.end() if end else len(text)
    return "".join(out) + text[at:]


def tokens(path, text):
    """A string counts as one token, whatever its length."""
    return sum(1 for m in LEXERS[path.rsplit(".", 1)[1]].finditer(text) if m["token"])


def read(commit, path):
    shown = subprocess.run(["git", "show", f"{commit}:{path}"], capture_output=True, text=True)
    return product_code(path, shown.stdout) if shown.returncode == 0 else ""


def totals(commit):
    archive = subprocess.run(["git", "archive", commit], capture_output=True, check=True).stdout
    sizes = collections.Counter()
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        for member in tar:
            if member.isfile() and CODE.search(member.name) and not SKIP.search(member.name):
                text = tar.extractfile(member).read().decode("utf-8", "replace")
                sizes[area(member.name)] += tokens(member.name, product_code(member.name, text))
    print(commit, *(f"{name} {n}" for name, n in sorted(sizes.items())), f"sum {sum(sizes.values())}", sep=" | ")


def reading(text):
    lines = text.split("\n")
    comments = sum(1 for line in lines if line.strip().startswith(("//", "*", "/*")))
    long_lines = sum(1 for line in lines if len(line) > LONG_LINE)
    joined = len(re.findall(r"(?m)^\}\n(?:func|(?:pub(?:\([a-z]+\))? )?(?:async )?fn|(?:export )?function) ", text))
    return comments, long_lines, joined


def files(base, commit, paths):
    base = subprocess.run(["git", "merge-base", base, commit], capture_output=True, text=True, check=True).stdout.strip()
    changed = subprocess.run(["git", "diff", "--no-renames", "--name-only", base, commit, "--", *paths],
                             capture_output=True, text=True, check=True).stdout.split("\n")
    old_sum = new_sum = 0
    before, after = [0, 0, 0], [0, 0, 0]
    for path in changed:
        if not CODE.search(path) or SKIP.search(path):
            continue
        old, new = read(base, path), read(commit, path)
        was, now = tokens(path, old), tokens(path, new)
        old_sum, new_sum = old_sum + was, new_sum + now
        before = [a + b for a, b in zip(before, reading(old))]
        after = [a + b for a, b in zip(after, reading(new))]
        print(f"{path:70} {was:7} -> {now:7}")
    share = (new_sum - old_sum) / old_sum if old_sum else 0
    print(f"{'sum':70} {old_sum:7} -> {new_sum:7} ({share:+.1%})")
    print("comment lines %d -> %d, lines over %d characters %d -> %d, functions without a blank line before %d -> %d" % (
        before[0], after[0], LONG_LINE, before[1], after[1], before[2], after[2]))
    lost = after[0] < before[0] * min(1, new_sum / max(1, old_sum)) * 0.8
    worse = lost or after[1] > before[1] or after[2] > before[2]
    if worse:
        print("worse to read: comments that give a reason stay, lines stay short, a blank line separates functions")
    return 1 if worse else 0


if __name__ == "__main__":
    if len(sys.argv) > 3 and sys.argv[1] == "--files":
        sys.exit(files(sys.argv[2], sys.argv[3], sys.argv[4:]))
    if len(sys.argv) < 2 or sys.argv[1].startswith("-"):
        sys.exit(__doc__)
    for ref in sys.argv[1:]:
        totals(ref)
