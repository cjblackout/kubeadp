# kubeadp Dashboard Playwright Suite (`tests/ui/`)

Covers the React dashboard across desktop (`1440x900`) and mobile (`390x844`), light and dark themes.

> **Architecture.** `src/suite.spec.js` runs all sections (`src/sections/*.js`) under `@playwright/test` using deterministic API fixtures (`src/fixtures.js`) via Playwright route interception (`page.route()`), so the suite runs against the built dashboard alone without a live Kubernetes cluster.

## Running via Playwright Test

```bash
cd tests/ui
npm ci
BASE_URL=http://localhost:2746 npm test
```

## Screenshot Baselines

Screenshot comparison is toggled by `COMPARE_SCREENSHOTS=1` so the suite passes before baselines are recorded:

```bash
# Record/update baselines for desktop-light, desktop-dark, mobile-light, mobile-dark:
cd tests/ui
BASE_URL=http://localhost:2746 npm run test:update-baselines

# Run with screenshot comparison enabled:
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
