# Copyright Contributors to the kubeadp project
"""The command-line self-description matrix.

For the line "every command explains itself and refuses unknown arguments
with code 2".  The matrix walks the command tree of the installed
kubeadp-cli, discovered from the binary itself (a renamed, added or removed
command is covered without a change here) and records, for every command
path, one line per fact:

  BIN missing          the binary is not on the PATH
  P <path>             the command exists (path is the command words joined
                       by spaces; the root command is "-")
  H <path> <rc>        <cmd> --help exits <rc>
  D <path>\t<text>     the first non-empty line of the help output (the
                       command's own description; tab-separated, both sides
                       may hold spaces)
  R <path> <rc> <n>    <cmd> --no-such-flag-xyz exits <rc>; <n> is 1 when
                       the output says "unexpected argument"

The same script runs on a workstation, inside a product pod (kubectl exec)
and inside a job worktree (the mock scenario ``cmd_matrix``), so all three
situations of the "where" dimension compare against the same reference.
POSIX sh: the job worktrees and the agent pods do not promise bash.
"""

MATRIX_SH = r"""
set -u
OUT=.cmd-matrix.txt
BIN=kubeadp-cli
: > "$OUT"
if ! command -v "$BIN" >/dev/null 2>&1; then
  echo "BIN missing" >> "$OUT"
  exit 0
fi
# The tree walk is a fixed number of passes, not a recursion: POSIX sh has
# no local variables, and a recursive walk clobbers the caller's path and
# depth between iterations.
kids() {
  sed -n '/^Commands:/,/^$/p' | awk 'NR > 1 && /^  [a-z][a-zA-Z-]*/ {print $1}' | grep -v '^help$'
}
do_cmd() {
  path="$1"
  if [ -n "$path" ]; then
    helpout=$("$BIN" $path --help 2>&1)
  else
    helpout=$("$BIN" --help 2>&1)
  fi
  rch=$?
  key=$path
  [ -z "$key" ] && key="-"
  echo "P $key" >> "$OUT"
  echo "H $key $rch" >> "$OUT"
  first=$(printf '%s\n' "$helpout" | awk 'NF {print; exit}')
  printf 'D %s\t%s\n' "$key" "$first" >> "$OUT"
}
kids_of() {
  if [ -n "$1" ]; then
    helpout=$("$BIN" $1 --help 2>&1)
  else
    helpout=$("$BIN" --help 2>&1)
  fi
  printf '%s\n' "$helpout" | kids
}
l1=$(kids_of "")
for c in $l1; do do_cmd "$c"; done
: > .q2
for c in $l1; do
  for ch in $(kids_of "$c"); do echo "$c $ch" >> .q2; done
done
while IFS= read -r c; do do_cmd "$c"; done < .q2
: > .q3
while IFS= read -r c; do
  for ch in $(kids_of "$c"); do echo "$c $ch" >> .q3; done
done < .q2
while IFS= read -r c; do do_cmd "$c"; done < .q3
{
  echo "-"
  for c in $l1; do echo "$c"; done
  cat .q2 .q3
} > "$OUT.p"
while IFS= read -r key; do
  if [ "$key" = "-" ]; then
    rout=$("$BIN" --no-such-flag-xyz 2>&1)
  else
    rout=$("$BIN" $key --no-such-flag-xyz 2>&1)
  fi
  rcr=$?
  case "$rout" in
    *"unexpected argument"*) x=1 ;;
    *) x=0 ;;
  esac
  echo "R $key $rcr $x" >> "$OUT"
done < "$OUT.p"
rm -f "$OUT.p" .q2 .q3
"""


def parse(text):
    """Parse the matrix output of MATRIX_SH."""
    res = {"paths": [], "h": {}, "d": {}, "r": {}, "bin_missing": False}
    for line in (text or "").splitlines():
        if line == "BIN missing":
            res["bin_missing"] = True
        elif line.startswith("P "):
            res["paths"].append(line[2:])
        elif line.startswith("H "):
            key, rc = line[2:].rsplit(" ", 1)
            res["h"][key] = int(rc)
        elif line.startswith("D "):
            parts = line[2:].split("\t", 1)
            res["d"][parts[0]] = parts[1] if len(parts) > 1 else ""
        elif line.startswith("R "):
            parts = line[2:].rsplit(" ", 2)
            res["r"][parts[0]] = (int(parts[1]), int(parts[2]))
    return res


def check_matrix(ctx, prefix, text):
    """Assert the matrix: every command explains itself (help exits 0 with a
    description) and refuses an unknown argument with code 2."""
    m = parse(text)
    ctx.assert_true(prefix + ".bin", not m["bin_missing"],
                    "kubeadp-cli is not on the PATH here")
    ctx.assert_true(prefix + ".paths", len(m["paths"]) >= 10,
                    "the walk found only %d commands" % len(m["paths"]))
    for key in m["paths"]:
        ctx.assert_eq(prefix + ".help." + key, m["h"].get(key), 0)
        desc = m["d"].get(key, "")
        ctx.assert_true(prefix + ".desc." + key,
                        bool(desc) and not desc.startswith("Usage"),
                        "the help gives no description: %r" % desc)
        r = m["r"].get(key)
        ctx.assert_true(prefix + ".refuse." + key,
                        r is not None and r[0] == 2 and r[1] == 1,
                        "unknown flag: rc=%r unexpected-arg=%r" % (r and r[0], r and r[1]))


def run_matrix_local():
    """Run MATRIX_SH on this machine (the workstation situation) and return
    its output.  The walk is cached per binary version and script, so a
    battery of lines pays the ~20 s walk once."""
    import hashlib
    import os
    import subprocess
    import tempfile

    binary = os.environ.get("KUBEADP_CLI", "kubeadp-cli")
    ver = subprocess.run([binary, "version"], capture_output=True, text=True,
                         timeout=30).stdout.strip() or "unknown"
    digest = hashlib.sha256((ver + "|" + MATRIX_SH).encode()).hexdigest()[:16]
    cache = os.path.join(tempfile.gettempdir(),
                         "kubeadp-cmd-matrix-%s-%s.txt" % (ver, digest))
    if os.path.exists(cache):
        with open(cache, "r") as f:
            return f.read()
    with tempfile.TemporaryDirectory(prefix="cmd-matrix-") as td:
        subprocess.run(["sh", "-c", MATRIX_SH], cwd=td, timeout=300)
        with open(os.path.join(td, ".cmd-matrix.txt"), "r") as f:
            text = f.read()
    if "BIN missing" not in text:
        with open(cache, "w") as f:
            f.write(text)
    return text
