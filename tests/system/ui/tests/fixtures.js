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
});

test.afterEach(async ({ runner }) => {
  // zero-console-error / zero-failed-request gate for every test
  runner.assertClean();
});

module.exports = { test, expect: require('@playwright/test').expect, fixture };
