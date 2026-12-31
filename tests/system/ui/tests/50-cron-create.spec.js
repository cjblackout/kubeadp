'use strict';

// Case 50: the cron job create form (/cronjobs/create). Every setting the
// form offers (name, schedule, time zone, agent, project, model, display
// name, retained jobs, start deadline, skip-on-failure, prompt) is set, the
// form is submitted, and every value the API then reports for the created
// cron matches the input; deleting the cron from its detail page takes it
// away.

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { checkControl } = require('../pages/console-form');
const CronjobsPage = require('../pages/cronjobs.page');

const NS = env.ns;
const NAME = 'uitest-50-cron';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function readFacts(p) {
  return p.evaluate(() => {
    const out = {};
    document.querySelectorAll('dt').forEach((dt) => {
      const label = (dt.textContent || '').trim();
      if (!label || Object.prototype.hasOwnProperty.call(out, label)) return;
      const row = dt.parentElement;
      const dd = row ? row.querySelector('dd') : null;
      out[label] = dd ? (dd.textContent || '').trim() : '';
    });
    return out;
  });
}

test.describe('cron job create form — the API matches the inputs (case 50)', () => {
  test('a cron created from the form matches its inputs', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-50/ }]);
    let created = false;
    try {
      await p.addInitScript((ns) => {
        document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
      }, NS);

      // what the pickers will offer (the same answers the form itself uses)
      const ag = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName);
      if (ag.status !== 200) fail('agent get: status ' + ag.status);
      const attached = ((ag.data || {}).projects) || [];
      const plist = await consoleRest.get('/namespaces/' + NS + '/projects');
      const projects = ok200(plist) && plist.data && plist.data.projects ? plist.data.projects : [];
      const pmap = {};
      projects.forEach((x) => { pmap[x.displayName || x.name] = x.name; });
      let models = [];
      for (let i = 0; i < 15 && models.length === 0; i += 1) {
        const m = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName + '/worker/models');
        if (ok200(m) && m.data) {
          models = Array.isArray(m.data) ? m.data : (m.data.models || []);
        }
        if (models.length === 0) await p.waitForTimeout(4000);
      }
      if (models.length === 0) fail('no models reported for the journey agent within 60s');
      const modelId = String(models[0].id);

      const cron = new CronjobsPage(runner, p, NS);
      await cron.openCreate();
      await cron._setReactValue('#name', NAME);
      await cron._setReactValue('#schedule', '0 0 2 1 *');

      const dn = p.locator('#displayName');
      if ((await dn.count()) > 0) await dn.fill('Uitest 50');
      const mrj = p.locator('#maxRetainedJobs');
      if ((await mrj.count()) > 0) await mrj.fill('3');
      const sds = p.locator('#startingDeadlineSeconds');
      if ((await sds.count()) > 0) await sds.fill('300');
      const sof = p.locator('#skipOnFailure');
      if ((await sof.count()) > 0) await checkControl(p, 'skipOnFailure', true, 'skip on failure');

      const tz = await cron._pickOptionContaining('timeZone', 'Europe/Berlin').catch(() => null);
      const expectedTz = tz || 'UTC';

      const agentPicked = await cron._pickOptionContaining('agent', env.agentName).catch(() => null);
      if (agentPicked === null) fail('the agent picker offers no journey agent');

      let expectedProject = null;
      if ((await p.locator('#project').count()) > 0) {
        const firstAttached = attached.length > 0 ? projects.find((x) => x.name === attached[0].name) || null : null;
        const label = firstAttached ? (firstAttached.displayName || firstAttached.name) : null;
        const projPicked = await cron._pickOptionContaining('project', label).catch(() => null);
        if (projPicked === null) fail('the project picker offers no project');
        expectedProject = pmap[projPicked] || projPicked;
      }

      let expectedModel = null;
      if ((await p.locator('#job-model').count()) > 0) {
        const modelPicked = await cron._pickOptionContaining('job-model', '').catch(() => null);
        if (modelPicked === null) fail('the model picker offers no model');
        if (modelPicked.indexOf(modelId) < 0) fail('the first offered model is not the first model of the answer: ' + modelPicked);
        expectedModel = modelId;
      }

      await cron._setReactValue('#description', 'uitest 50 prompt');

      const createBtn = p.getByRole('button', { name: 'Create', exact: true }).first();
      let enabled = false;
      for (let i = 0; i < 10 && !enabled; i += 1) {
        enabled = await createBtn.isEnabled().catch(() => false);
        if (!enabled) await p.waitForTimeout(1000);
      }
      if (!enabled) fail('create is disabled after filling the form');
      await createBtn.click();

      let arrived = false;
      for (let i = 0; i < 15 && !arrived; i += 1) {
        arrived = p.url().indexOf('/cronjobs/' + NS + '/' + NAME) >= 0;
        if (!arrived) await p.waitForTimeout(2000);
      }
      if (!arrived) fail('create did not reach the detail page, current url ' + p.url());
      created = true;

      const c0 = await consoleRest.get('/namespaces/' + NS + '/cronjobs/' + NAME);
      if (c0.status !== 200) fail('cron get after create: status ' + c0.status);
      const c = c0.data || {};
      const jt = c.jobTemplate || {};
      const jts = jt.spec || {};
      equal(c.name, NAME, 'the created name matches the input');
      equal(c.schedule, '0 0 2 1 *', 'the created schedule matches the input');
      equal(c.timeZone || 'UTC', expectedTz, 'the created time zone matches the input');
      equal(jts.displayName, 'Uitest 50', 'the created display name matches the input');
      equal(c.maxRetainedJobs, 3, 'the created retained jobs limit matches the input');
      equal(c.startingDeadlineSeconds, 300, 'the created start deadline matches the input');
      equal(c.skipOnFailure, true, 'the created skip-on-failure flag matches the input');
      equal(jts.description, 'uitest 50 prompt', 'the created prompt matches the input');
      equal((jt.agentRef || {}).name, env.agentName, 'the created agent matches the input');
      if (expectedProject) equal(jts.project, expectedProject, 'the created project matches the input');
      if (expectedModel) equal(jts.model, expectedModel, 'the created model matches the input');

      // the detail page echoes the answer
      let haveFacts = false;
      for (let i = 0; i < 40 && !haveFacts; i += 1) {
        haveFacts = (await p.locator('dt', { hasText: 'Cron Expression' }).count()) > 0;
        if (!haveFacts) await p.waitForTimeout(500);
      }
      const facts = await readFacts(p);
      equal(facts['Cron Expression'], '0 0 2 1 *', 'the detail cron expression matches the input');
      equal(facts['Time Zone'], expectedTz, 'the detail time zone matches the input');

      // delete it from the detail page
      await cron.openDeleteDialog(NAME);
      await cron.confirmDeleteDialog();
      let gone = false;
      for (let i = 0; i < 10 && !gone; i += 1) {
        gone = (await consoleRest.get('/namespaces/' + NS + '/cronjobs/' + NAME)).status === 404;
        if (!gone) await p.waitForTimeout(2000);
      }
      if (!gone) fail('cron ' + NAME + ' still reported after delete');
    } finally {
      if (created) {
        const g = await consoleRest.get('/namespaces/' + NS + '/cronjobs/' + NAME);
        if (g.status !== 404) await consoleRest.del('/namespaces/' + NS + '/cronjobs/' + NAME);
      }
      restore();
    }
  });
});
