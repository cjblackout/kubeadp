# Mock engine format samples

The design requires every mock output format to be taken from a recorded
sample of the real engine, kept here with the engine version. Formats with
no recorded sample must be marked "unverified" (see `meta.mock_fidelity`
in `tests/system/matrix.yaml`).

**All mock formats are currently unverified.** Real engine binaries
(opencode, claude, antigravity) were not run in phase 1, so no recorded samples
exist. The mock wire formats are derived from how `src/kubeadp-agent`
consumes each engine (`src/kubeadp-agent/src/engine/*.rs`) rather than
from recorded output.

When a recorded sample becomes available, add it as
`<engine>-<version>-<format>.txt` (e.g. `antigravity-<ver>-job-result.txt`) with
the exact engine version in the file name, and update `meta.mock_fidelity`
in `matrix.yaml` (regenerate with `make system-matrix`).
