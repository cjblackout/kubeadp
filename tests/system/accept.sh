#!/usr/bin/env bash
# accept.sh <ref> [message]: merges the result of a job into the current branch, but only when every check passes.
# The merge and the checks happen in a temporary worktree; the branch moves at the end, or not at all.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)" || exit 2
[ $# -ge 1 ] || { echo "usage: accept.sh <ref> [message]" >&2; exit 2; }
[ -z "$(git status --porcelain --untracked-files=no)" ] || { echo "REFUSED: uncommitted changes"; exit 1; }
ref=$1; message=${2:-"Merge $ref"}; base=$(git rev-parse HEAD)
work=$(mktemp -d); tree="$work/tree"
root=$PWD; trap 'cd "$root"; git worktree remove --force "$tree" 2>/dev/null; rm -rf "${work:?}"' EXIT
git worktree add -q --detach "$tree" "$base" || exit 2
git -C "$tree" merge -q --no-edit -m "$message" "$ref" > "$work/merge" 2>&1 || {
  echo "REFUSED: conflict"; git -C "$tree" diff --name-only --diff-filter=U; exit 1; }
cd "$tree" || exit 2
check() { local name=$1; shift; "$@" > "$work/$name" 2>&1; echo $? > "$work/$name.rc"; }
check rules python3 -m unittest discover -s tests/system/runner -p 'test_*.py' &
check lint python3 tests/system/runner/lint.py &
check self-proof python3 tests/system/runner/run.py --self-proof --workdir "$work/proof" --report-dir "$work/report" &
wait
rc=0
for name in rules lint self-proof; do
  if [ "$(cat "$work/$name.rc")" = 0 ]; then echo "CHECK $name PASS"; else
    echo "CHECK $name FAIL"; grep -E "^(FAIL|ERROR|Assertion|[A-Za-z]+Error)|R[0-9]-|self-proof:" "$work/$name" | sort | uniq -c | sort -rn | head -12; rc=1; fi
done
[ $rc = 0 ] || { echo "REFUSED: the branch did not move"; exit 1; }
git diff --stat "$base" HEAD | tail -1
echo "Read before you push (RULES.md): the new scenarios"
git diff "$base" HEAD -- tests/system/model/rows | grep -E '^\+@c\.scenario' | sed 's/^+/  /'
new=$(git rev-parse HEAD); cd - > /dev/null && git merge -q --ff-only "$new" && echo "ACCEPTED $(git log --oneline -1)"
