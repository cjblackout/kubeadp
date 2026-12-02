# kubeadp Production Verification Suites

Two complementary suites verify every release against production:

1. **Stress Suite (`tests/stress/`)**: `bash tests/stress/run.sh`
2. **Dashboard UI Suite (`tests/ui/`)**: `cd tests/ui && npm ci && node build-mcp.js` then run each `tests/ui/.generated/*.js` via Playwright MCP (`browser_run_code_unsafe`), or `npx playwright test`.

## Offline Self-Check

```bash
make stress-selfcheck
```
