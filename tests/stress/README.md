# kubeadp Production Stress Suite (`tests/stress/`)

End-to-end bash + `kubectl` + `curl` + `jq` + `python3` stress suite that runs against a live cluster in the isolated `kubeadp-stress` namespace.

## Running

```bash
bash tests/stress/run.sh
bash tests/stress/run.sh --only jobs
bash tests/stress/run.sh --list
bash tests/stress/run.sh --dry-run
```

The access cases bind the ClusterRole `view` in the stress namespace: install the chart with `controller.access.grantableRoles={view}` (or `grantAny=true`). The audit cases need `kubeadpConfig.a2a.audit.enabled=true`.

## Safety

- All resources are created inside `kubeadp-stress` (cleaned up on exit/SIGINT/SIGTERM).
- Uses an in-namespace `mock-llm` (`python:3.12-slim` + `tests/stress/mock-llm/mock.py`) so no external LLM provider calls are made.
- `known-defects.txt` tracks open defects as `xfail`; an `xfail` that passes fails the run (`XPASS`).

## Adding a Case

Add a function `case_<area>_<nn>_<slug>() { ... }` with a one-line `# Description` comment above it in `tests/stress/cases/NN-area.sh`.
