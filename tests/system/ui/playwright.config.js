'use strict';

// Playwright config for the J1 dashboard suite.
//
// Four projects: desktop/mobile x light/dark. The matrix is a test of the UI,
// not of the cluster: every project runs the same cases against the same
// fixture, so run.sh guarantees the fixture is re-established between
// projects (CONTRACT.md §8: J1_RESTORE_CMD, or a single-project run when the
// restore hook is unavailable).
//
// workers: 1 — the specs are ordered and stateful (05 mutates the fixture job);
// parallel workers would race on it.

const { defineConfig } = require('@playwright/test');

module.exports = defineConfig({
  testDir: __dirname + '/tests',
  testMatch: /.*\.spec\.js$/,
  testIgnore: process.env.KUBEADP_RUN_OIDC_SPECS === '1' ? undefined : /22-auth-oidc\.spec\.js$/,
  timeout: 180 * 1000,
  expect: { timeout: 10 * 1000 },
  fullyParallel: false,
  workers: 1,
  // The sandboxed pod (gVisor) occasionally kills Chromium renderers under
  // load; a retry restarts the browser and recovers. Enabled only in stub
  // mode, where a pass is a valid outcome. Self-proof must see every case
  // fail, and the cluster suite is expected to run green on the first pass.
  retries: process.env.STUB_PASS === '1' ? 1 : 0,
  reporter: [['list'], ['json', { outputFile: 'test-results/results.json' }]],
  outputDir: 'test-results/artifacts',
  use: {
    baseURL: process.env.BASE_URL || 'http://127.0.0.1:4173',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    actionTimeout: 15 * 1000,
    navigationTimeout: 30 * 1000,
    // The CI pod mounts only 64 MB of /dev/shm; without this flag Chromium
    // exhausts it while the suite runs (stalled IPC, renderer crashes).
    // The pod's cgroup is 3.25 GiB shared with the agent process; the
    // backgrounding flags keep the single visible tab from being throttled
    // by the renderer's own heuristics, and the heap cap bounds the
    // renderer so the cgroup never approaches its limit under GC.
    launchOptions: {
      args: [
        '--disable-dev-shm-usage',
        '--disable-background-timer-throttling',
        '--disable-renderer-backgrounding',
        '--disable-backgrounding-occluded-windows',
        '--js-flags=--max-old-space-size=1024',
      ],
    },
  },
  projects: [
    {
      name: 'desktop-light',
      use: {
        viewport: { width: 1440, height: 900 },
        colorScheme: 'light',
        deviceScaleFactor: 1,
        hasTouch: false,
      },
    },
    {
      name: 'desktop-dark',
      use: {
        viewport: { width: 1440, height: 900 },
        colorScheme: 'dark',
        deviceScaleFactor: 1,
        hasTouch: false,
      },
    },
    {
      name: 'mobile-light',
      use: {
        viewport: { width: 390, height: 844 },
        colorScheme: 'light',
        deviceScaleFactor: 2,
        hasTouch: true,
        isMobile: true,
      },
    },
    {
      name: 'mobile-dark',
      use: {
        viewport: { width: 390, height: 844 },
        colorScheme: 'dark',
        deviceScaleFactor: 2,
        hasTouch: true,
        isMobile: true,
      },
    },
    ...(process.env.KUBEADP_RUN_OIDC_SPECS === '1' && process.env.KUBEADP_OIDC_DASHBOARD_URL
      ? [
          {
            name: 'oidc',
            testMatch: /22-auth-oidc\.spec\.js$/,
            use: {
              baseURL: process.env.KUBEADP_OIDC_DASHBOARD_URL.replace(/\/+$/, ''),
              viewport: { width: 1440, height: 900 },
              colorScheme: 'light',
              deviceScaleFactor: 1,
              hasTouch: false,
            },
          },
        ]
      : []),
  ],
});
