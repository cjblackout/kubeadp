'use strict';

// Case 49: the cron job detail page (/cronjobs/:namespace/:name). A fresh
// cron created through the API is opened in the console; every fact the
// detail page shows (expression, time zone, policy, deadline, counters,
// agent, description) must match the cron job answer, and deleting it from
// the page takes it away from the answer.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const CronjobsPage = require('../pages/cronjobs.page');

const NS = env.ns;
const NAME = 'uitest-49-cron';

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

test.describe('cron job detail page — the facts match the API (case 49)', () => {
  test('a fresh cron detail shows what the cron job answer reports', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-49/ }]);
    let created = false;
    try {
      await p.addInitScript((ns) => {
        document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
      }, NS);

      const ag = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName);
      if (ag.status !== 200) fail('agent get: status ' + ag.status);
      const attached = ((ag.data || {}).projects) || [];
      const proj = attached.length > 0 ? attached[0].name : undefined;

      let models = [];
      for (let i = 0; i < 15 && models.length === 0; i += 1) {
        const m = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName + '/worker/models');
        if (ok200(m) && m.data) {
          models = Array.isArray(m.data) ? m.data : (m.data.models || []);
        }
        if (models.length === 0) await p.waitForTimeout(4000);
      }
      if (models.length === 0) fail('no models reported for the journey agent within 60s');

      const body = {
        name: NAME,
        schedule: '0 0 1 1 *',
        timeZone: 'Europe/Berlin',
        concurrencyPolicy: 'Allow',
        maxRetainedJobs: 3,
        startingDeadlineSeconds: 300,
        displayName: 'U49',
        description: 'uitest 49 prompt',
        agentRef: { name: env.agentName },
        project: proj,
        model: String(models[0].id),
      };
      const cr = await consoleRest.post('/namespaces/' + NS + '/cronjobs', body);
      if (cr.status !== 200 && cr.status !== 201) fail('cron create: status ' + cr.status);
      created = true;
      const c0 = await consoleRest.get('/namespaces/' + NS + '/cronjobs/' + NAME);
      if (c0.status !== 200) fail('cron get: status ' + c0.status);
      const c = c0.data || {};

      const cron = new CronjobsPage(runner, p, NS);
      await cron.openDetail(NAME);

      let haveFacts = false;
      for (let i = 0; i < 40 && !haveFacts; i += 1) {
        haveFacts = (await p.locator('dt', { hasText: 'Cron Expression' }).count()) > 0;
        if (!haveFacts) await p.waitForTimeout(500);
      }
      const facts = await readFacts(p);

      equal(facts['Cron Expression'], c.schedule, 'the cron expression matches the answer');
      equal(facts['Time Zone'], c.timeZone || 'UTC', 'the time zone matches the answer');
      equal(facts['Concurrency Policy'], c.concurrencyPolicy, 'the concurrency policy matches the answer');
      if (c.startingDeadlineSeconds !== undefined) {
        equal(facts['Start Deadline'], String(c.startingDeadlineSeconds) + 's', 'the start deadline matches the answer');
      }
      equal(facts['Total Executions'], String(c.totalExecutions || 0), 'the execution counter matches the answer');
      equal(facts['Running Jobs'], String(c.active || 0), 'the running job counter matches the answer');
      if (c.lastScheduleTime === undefined) {
        equal(facts['Last Scheduled'], '—', 'the last scheduled fact is empty for a fresh cron');
      }
      if (c.maxRetainedJobs !== undefined && c.maxRetainedJobs > 0) {
        equal(facts['Retained Jobs'], String(c.totalExecutions || 0) + '/' + c.maxRetainedJobs, 'the retained jobs counter matches the answer');
      }
      if (c.jobTemplate && c.jobTemplate.description) {
        equal(facts['Description'], c.jobTemplate.description, 'the description matches the answer');
      }

      const badge = (await p.locator('h2').first().locator('xpath=following::span[1]').innerText().catch(() => '')).trim();
      equal(badge, c.suspend ? 'Suspended' : 'Enabled', 'the state badge matches the answer');
      const agentLink = p.getByRole('heading', { name: 'Agent', exact: true }).first().locator('xpath=following::a[1]');
      includes((await agentLink.innerText().catch(() => '')), env.agentName, 'the agent section links the journey agent');

      await cron.openHistoryTab();

      // delete it from the page; the answer must not report it any more
      await cron.openDeleteDialog(NAME);
      includes(await cron.deleteDialogText(), 'Its jobs are deleted as well.', 'the delete dialog warns about the jobs');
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
