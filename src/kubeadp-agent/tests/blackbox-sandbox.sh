# Black-box cases that need a real sandbox (a mount plan applied in a fresh
# user and mount namespace) and therefore run only on GitHub, where the
# workflow sets KUBEADP_SKIP_SANDBOX to empty so the list is empty and every
# case runs. The hydra gate container runs as root without user namespaces,
# so it falls back to this default list and those cases are skipped there.
#
# Source this file, then skip every id it lists (see run-tests.sh run_test).
# Sourced by both the CLI and the orchestrate black-box suites.
BLACKBOX_SANDBOX_DEFAULT='T196'   # T196: applies the sandbox mount plan for real (unshare user+mount ns)
