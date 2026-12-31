# kubeadp Dashboard Playwright Suite (`tests/ui/`)

Covers the React dashboard across desktop (`1440x900`) and mobile (`390x844`), light and dark themes.

> **Architecture.** `src/suite.spec.js` runs all sections (`src/sections/*.js`) under `@playwright/test` using deterministic API fixtures (`src/fixtures.js`) via Playwright route interception (`page.route()`), so the suite runs against the built dashboard alone without a live Kubernetes cluster.

## Running via Playwright Test

```bash
cd tests/ui
npm ci
BASE_URL=http://localhost:2746 npm test
```

## Screenshots and Baselines

Per-page full-page screenshots are captured via `capturePage` (`src/lib/shot.js`) across every route in `src/sections/18-full-route-coverage.js` (with all form sections expanded) and the error/empty states in `src/sections/03-routes-errors-states.js`, for all four Playwright projects (`desktop-light`, `desktop-dark`, `mobile-light`, `mobile-dark`). Volatile elements matching `time, [data-volatile]` are masked and animations are disabled.

Environment variables:

- `SCREENSHOT_DIR`: when set, writes each full-page PNG to `$SCREENSHOT_DIR/<project>/<slug>.png` without requiring baselines.
- `COMPARE_SCREENSHOTS=1`: compares each captured PNG against the committed baseline in `tests/ui/baselines/<project>/<slug>.png` (max diff pixel ratio `0.01`). Fails the step if a baseline is missing (`no baseline (run with UPDATE_SCREENSHOTS=1)`) or exceeds the threshold.
- `UPDATE_SCREENSHOTS=1`: writes/overwrites baselines in `tests/ui/baselines/<project>/<slug>.png`.

```bash
# Write screenshots to a directory (no baseline comparison):
cd tests/ui
BASE_URL=http://localhost:2746 SCREENSHOT_DIR=/tmp/ui-shots npm test

# Record/update baselines for desktop-light, desktop-dark, mobile-light, mobile-dark:
BASE_URL=http://localhost:2746 npm run test:update-baselines

# Run with screenshot baseline comparison enabled:
BASE_URL=http://localhost:2746 npm run test:screenshots
```

## Running via Playwright MCP

For a pod without a browser of its own. `serve-fixtures.js` serves `ui/dist` and the fixtures on an address the browser reaches, `run-mcp.py` runs the generated sections one after the other, each in a browser context of its own.

```bash
cd tests/ui
PORT=18000 node serve-fixtures.js &
export BASE_URL=http://<address of this pod>:18000 MCP_URL=http://<playwright-mcp>:8931/mcp
TOKEN=mock-token node build-mcp.js
python3 run-mcp.py            # all sections, or parts of their names: run-mcp.py 23- login
```

## Offline Check

```bash
node tests/ui/build-mcp.js --check
node --check tests/ui/src/fixtures.js
node --check tests/ui/src/suite.spec.js
```
