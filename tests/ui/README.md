# kubeadp Dashboard Playwright Suite (`tests/ui/`)

Covers the React dashboard across desktop (`1440x900`) and mobile (`390x844`), light and dark themes.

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
