'use strict';

// playwright.walk.config.js — Step B real-browser walk as a Playwright suite.
//
// The project matrix supplies device x theme (desktop/mobile x light/dark);
// walk.spec.js derives them from the project name. The role (viewer/operator/
// admin) and the 4 side-by-side shards are supplied by run-real.sh through the
// SHARD / ROLE env vars (each SHARD process runs this whole 4-project matrix).
//
// Each shard runs an independent set of routes, so the four projects may run in
// parallel; routes within a shard are independent too (direct navigation).

const { defineConfig } = require('@playwright/test');

module.exports = defineConfig({
  testDir: __dirname,
  testMatch: /walk\.spec\.js$/,
  timeout: 15 * 60 * 1000,          // < 15 min per shard per project
  expect: { timeout: 10 * 1000 },
  fullyParallel: true,
  workers: 4,
  retries: 0,
  reporter: [['list'], ['json', { outputFile: '../test-results-walk/results.json' }]],
  outputDir: '../test-results-walk/artifacts',
  use: {
    baseURL: process.env.BASE_URL || 'http://127.0.0.1:2746',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    actionTimeout: 15 * 1000,
    navigationTimeout: 30 * 1000,
    launchOptions: {
      args: [
        '--no-sandbox',
        '--disable-dev-shm-usage',
        '--disable-background-timer-throttling',
        '--disable-renderer-backgrounding',
        '--disable-backgrounding-occluded-windows',
        '--js-flags=--max-old-space-size=1024',
      ],
    },
  },
  projects: [
    { name: 'desktop-light', use: { viewport: { width: 1440, height: 900 }, colorScheme: 'light', deviceScaleFactor: 1, hasTouch: false } },
    { name: 'desktop-dark', use: { viewport: { width: 1440, height: 900 }, colorScheme: 'dark', deviceScaleFactor: 1, hasTouch: false } },
    { name: 'mobile-light', use: { viewport: { width: 390, height: 844 }, colorScheme: 'light', deviceScaleFactor: 2, hasTouch: true, isMobile: true } },
    { name: 'mobile-dark', use: { viewport: { width: 390, height: 844 }, colorScheme: 'dark', deviceScaleFactor: 2, hasTouch: true, isMobile: true } },
  ],
});
