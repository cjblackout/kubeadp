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

```bash
cd tests/ui
BASE_URL=https://... TOKEN=... node build-mcp.js
```

Run each generated file in `tests/ui/.generated/*.js` with `browser_run_code_unsafe`.

## Offline Check

```bash
node tests/ui/build-mcp.js --check
node --check tests/ui/src/fixtures.js
node --check tests/ui/src/suite.spec.js
```
