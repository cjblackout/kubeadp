#!/usr/bin/env bash
# Entrypoint for shared kubeadp bash test helpers.
_TESTS_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=tests/lib/cleanup.sh
source "${_TESTS_LIB_DIR}/cleanup.sh"
# shellcheck source=tests/lib/wait.sh
source "${_TESTS_LIB_DIR}/wait.sh"
# shellcheck source=tests/lib/crd.sh
source "${_TESTS_LIB_DIR}/crd.sh"
# shellcheck source=tests/lib/surface.sh
source "${_TESTS_LIB_DIR}/surface.sh"
