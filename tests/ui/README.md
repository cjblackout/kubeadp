# kubeadp Dashboard Playwright Suite (`tests/ui/`)

Covers the React dashboard across desktop (`1440x900`) and mobile (`390x844`), light and dark themes.

> **Status.** The sections sign in with the bearer token seeded the way the app reads it, and a case that ends on the sign-in screen fails. Many cases still only check that a page renders, and the suite creates no fixtures of its own (per-engine agents, jobs in every state, Teams and Projects pages are not built yet and are listed as known defects). The dashboard system suite in `tests/system/ui` is the browser gate that runs against real fixtures; this suite becomes a gate once it creates its own fixtures and asserts every control.

## Running via Playwright MCP

```bash
cd tests/ui
BASE_URL=https://... TOKEN=... node build-mcp.js
```

Run each generated file in `tests/ui/.generated/*.js` with `browser_run_code_unsafe`.

## Running via Playwright Test

```bash
cd tests/ui
npm ci
BASE_URL=https://... TOKEN=... npx playwright test
```

## Offline Check

```bash
node tests/ui/build-mcp.js --check
```
