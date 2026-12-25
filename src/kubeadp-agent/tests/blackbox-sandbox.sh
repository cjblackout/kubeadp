# Black-box cases that need a real sandbox (a mount plan applied in a fresh
# user and mount namespace) and therefore run only on GitHub, where the
# workflow sets KUBEADP_RUN_SANDBOX_CASES=1 so the skip list stays empty and
# every case runs. The hydra gate container runs as root without user
# namespaces, so it falls back to this default list and those cases are
# skipped there (spelled out in run-tests.sh).
#
# Source this file, then skip every id it lists (see run-tests.sh run_test).
# Sourced by both the CLI and the orchestrate black-box suites.
#
# T196: applies the sandbox mount plan for real in a fresh user+mount
#       namespace (sandbox launcher / KAGENT), fail-closed without user
#       namespaces.
# T197: applies a real mount plan via KAGENT sandbox-exec to verify ro_binds
#       credential renewal (in-place and by rename), which needs a user
#       namespace.
BLACKBOX_SANDBOX_DEFAULT='T196 T197'
