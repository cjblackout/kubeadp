'use strict';

// Playwright fixtures shared by every spec. Each test gets:
//   fixture  — the J1 ground-truth manifest (real file or synthesized stub fixture)
//   rest     — independent REST client
//   k8s      — kubectl wrapper
//   runner   — UIRunner bound to the test page (login, theme, hygiene)
//   jobs/jobDetail/jobCreate — page objects for the fixture's job
//
// Hygiene: console errors, page errors, failed requests and >=400 responses are
// collected on the page and fail the test in afterEach (zero-tolerance).

const { test: base } = require('@playwright/test');
const fs = require('fs');
const path = require('path');
const { normalizeDashboardRoutes } = require('../lib/record');
const { env, assertEnv } = require('../lib/env');
const { rest } = require('../lib/rest');
const { k8s } = require('../lib/k8s');
const { loadFixture } = require('../lib/fixture');
const { UIRunner } = require('../lib/pagebase');
const { JobsPage } = require('../pages/jobs.page');
const { JobCreatePage } = require('../pages/jobCreate.page');
const { JobDetailPage } = require('../pages/jobDetail.page');
const { AgentDetailPage } = require('../pages/agentDetail.page');
const { DashboardPage } = require('../pages/dashboard.page');
const { CronjobsPage } = require('../pages/cronjobs.page');
const { SessionsPage } = require('../pages/sessions.page');

let fixtureCache = null;
function fixture() {
  if (!fixtureCache) fixtureCache = loadFixture();
  return fixtureCache;
}

const test = base.extend({
  fixture: async ({}, use) => {
    await use(fixture());
  },

  rest: async ({}, use) => {
    assertEnv();
    await use(rest);
  },

  k8s: async ({}, use) => {
    await use(k8s);
  },

  runner: async ({ page }, use) => {
    // Each Playwright project pins one theme (project name '<device>-<theme>');
    // the runner seeds it for every navigation.
    const project = test.info().project ? test.info().project.name : 'desktop-light';
    // The stub pass mode's visit beacon tags each visit with its project.
    process.env.UI_PLAYWRIGHT_PROJECT = project;
    const theme = /-(light|dark)$/.test(project) ? project.split('-')[1] : 'light';
    const runner = new UIRunner(page, env.token, theme);
    runner.attach();
    await use(runner);
  },

  jobs: async ({ runner, page }, use) => {
    await use(new JobsPage(runner, page));
  },

  jobCreate: async ({ runner, page }, use) => {
    await use(new JobCreatePage(runner, page));
  },

  jobDetail: async ({ runner, page, fixture: fx }, use) => {
    await use(new JobDetailPage(runner, page, fx.namespace, fx.job.name));
  },

  agentDetail: async ({ runner, page, fixture: fx }, use) => {
    await use(new AgentDetailPage(runner, page, fx.namespace, fx.agent.name));
  },

  dashboard: async ({ runner, page }, use) => {
    await use(new DashboardPage(runner, page));
  },

  cronjobs: async ({ runner, page, fixture: fx }, use) => {
    await use(new CronjobsPage(runner, page, fx.namespace));
  },

  sessions: async ({ runner, page, fixture: fx }, use) => {
    await use(new SessionsPage(runner, page, fx.namespace));
  },
});

test.afterEach(async ({ runner }, testInfo) => {
  // zero-console-error / zero-failed-request gate for every test. It throws
  // first, so a failing test never writes a surface record below.
  runner.assertClean();
  writeSurfaceRecord(runner, testInfo);
});

// Write one coverage record for a PASSING test: the console pages (coverage
// kind "dashboard") it visited, normalized to the route patterns of the
// universe in tests/coverage/surfaces.py. The release gate
// (tests/system/coverage.py) counts records whose mode matches the run mode
// ("real" on the cluster, "fake" for offline stub runs); a passing case
// recording a page is what makes the page covered.
function writeSurfaceRecord(runner, testInfo) {
  const dir = process.env.SURFACE_RECORD_DIR;
  if (!dir) return;
  if (testInfo.status !== 'passed') return; // only passing cases count
  const caseName = 'ui-' + path.basename(testInfo.file, '.spec.js');
  const project = testInfo.project ? testInfo.project.name : 'default';
  const { matched, unmatched } = normalizeDashboardRoutes(runner.visitedPaths());
  const consoleFields = runner._consoleFields ? Array.from(runner._consoleFields).sort() : [];
  const rec = {
    mode: process.env.SURFACE_MODE || 'fake',
    case: caseName,
    engine: 'console',
    covered: { dashboard: matched },
    applied: { dashboard: matched },
  };
  if (consoleFields.length) {
    rec.covered.console_field = consoleFields;
    rec.applied.console_field = consoleFields;
  }
  if (unmatched.length) rec.notes = { unmatchedRoutes: unmatched };
  const outDir = path.join(dir, 'console');
  fs.mkdirSync(outDir, { recursive: true });
  fs.writeFileSync(path.join(outDir, `${caseName}.${project}.json`), JSON.stringify(rec, null, 2) + '\n');
}

module.exports = { test, expect: require('@playwright/test').expect, fixture };
