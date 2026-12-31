'use strict';

// J43 cron jobs: a cron job's whole day in the newest console. It is created
// through the form, then every value the console shows (detail state chip,
// detail schedule, list rows) is compared against the REST list, and the
// created object is compared against the submitted form values through the CR
// (kubectl). Then: Suspend/Resume through the detail buttons, a manual
// Trigger (which must produce a real Job), and the delete dialog.
//
//   replaces: ui-b/07-teams-projects-cronjobs (Cron Jobs pages)

const { test } = require('./fixtures.js');
const { equal, fail, notIncludes } = require('../lib/assert');

test.describe('J43 cron jobs — create, watch, suspend, trigger, delete', () => {
  test('a cron job whole day', async ({ fixture: fx, rest, k8s, runner, cronjobs: cron }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;

    // The fixture names worker repositories as <project>/<context>; the cron
    // form picks a Project of the agent, so take the first project part.
    const projectParts = [];
    for (const w of fx.projects || []) {
      const proj = String(w.name).split('/')[0];
      if (projectParts.indexOf(proj) === -1) projectParts.push(proj);
    }
    if (!projectParts.length) fail('fixture manifest has no projects (J43 pre-condition missing)');
    const project = projectParts[0];

    const NAME = 'uitest-41-cron';
    const SCHEDULE = '*/30 * * * *';
    const PROMPT = 'cron 41 prompt: touch cron41.txt';

    let triggered = null;
    try {
      // 1. Create through the form; the app lands on the detail page.
      await cron.createCron({ name: NAME, schedule: SCHEDULE, agent, project, prompt: PROMPT });

      // 2. The API view of the created object vs the submitted values.
      const L1 = await rest.cronJobs(ns);
      const created = (L1.cronJobs || []).find((x) => x.name === NAME);
      if (!created) fail('the cron job created through the form is not in the API list');
      equal(created.schedule, SCHEDULE, 'API schedule vs submitted');
      equal(created.timeZone || 'UTC', 'UTC', 'API time zone vs form default');
      equal(created.concurrencyPolicy, 'Forbid', 'API concurrency policy vs form default');
      equal(created.suspend, false, 'API suspend flag after create');
      equal(created.jobTemplate && created.jobTemplate.agentRef && created.jobTemplate.agentRef.name, agent, 'API agentRef vs fixture agent');

      // 3. The CR (kubectl) is the durable record of the submitted values.
      const cr = await k8s.cronJobCR(ns, NAME);
      equal(cr.spec && cr.spec.schedule, SCHEDULE, 'CR schedule vs submitted');
      equal(cr.spec && cr.spec.jobTemplate && cr.spec.jobTemplate.spec && cr.spec.jobTemplate.spec.description, PROMPT, 'CR prompt vs submitted');

      // 4. The detail page vs the API.
      await cron.openDetail(NAME);
      const state0 = await runner.waitFor(() => cron.detailState(), { timeout: 20000, message: 'the detail state chip' });
      equal(state0, created.suspend ? 'Suspended' : 'Enabled', 'detail state chip vs API suspend');
      const dsched = await runner.waitFor(() => cron.detailSchedule(), { timeout: 20000, message: 'the detail schedule' });
      equal(dsched, created.schedule, 'detail schedule vs API');

      // 5. The list vs the API: every row, the columns this case reads.
      const L2 = await rest.cronJobs(ns);
      const rows = await cron.listRows();
      equal(rows.length, (L2.cronJobs || []).length, 'list row count vs API count');
      for (const item of L2.cronJobs || []) {
        const row = rows.find((r) => r.name === item.name);
        if (!row) fail('list row missing for API cron job: ' + item.name);
        equal(row.schedule, item.schedule, 'list schedule vs API: ' + item.name);
        equal(row.state, item.suspend ? 'Suspended' : 'Enabled', 'list state vs API: ' + item.name);
      }

      // 6. Suspend through the detail page; the API and the chip must follow.
      await cron.suspendResumeButton().click({ timeout: 10000 });
      await runner.waitFor(async () => ((await rest.cronJob(ns, NAME)).suspend === true), { timeout: 30000, message: 'the API suspend flag after the Suspend click' });
      await runner.waitFor(async () => ((await cron.detailState()) === 'Suspended'), { timeout: 30000, message: 'the detail chip to turn Suspended' });
      equal(await cron.detailState(), 'Suspended', 'detail chip after suspend');

      // 7. Resume.
      await cron.suspendResumeButton().click({ timeout: 10000 });
      await runner.waitFor(async () => ((await rest.cronJob(ns, NAME)).suspend === false), { timeout: 30000, message: 'the API suspend flag after the Resume click' });
      await runner.waitFor(async () => ((await cron.detailState()) === 'Enabled'), { timeout: 30000, message: 'the detail chip to turn Enabled' });
      equal(await cron.detailState(), 'Enabled', 'detail chip after resume');

      // 8. A manual trigger must produce a real Job labelled with the cron job.
      await cron.triggerButton().click({ timeout: 10000 });
      const found = await runner.waitFor(async () => {
        const j = await rest.nsJobs(ns);
        return (j.jobs || []).find((x) => (x.labels && x.labels['kubeadp.io/cronjob'] === NAME) || String(x.name).startsWith(NAME + '-')) || null;
      }, { timeout: 90000, message: 'the job the trigger created' });
      if (!found) fail('the trigger created no job');
      triggered = found.name;
      equal(found.labels && found.labels['kubeadp.io/cronjob'], NAME, 'triggered job carries the cronjob label');

      // 9. Delete through the detail page; the API and the list must follow.
      await cron.openDetail(NAME);
      await runner.waitFor(() => cron.detailState(), { timeout: 20000, message: 'the detail state chip before delete' });
      await cron.deleteCron();
      let code = null;
      try {
        await rest.cronJob(ns, NAME);
      } catch (e) {
        const mm = /-> (\d{3})/.exec(String(e.message));
        code = mm ? mm[1] : null;
      }
      equal(code, '404', 'deleted cron job is gone from the API');
      const rows2 = await cron.listRows();
      notIncludes(rows2.map((r) => r.name), NAME, 'the list row after delete');
    } finally {
      // Best-effort cleanup so re-runs start clean (the delete above already
      // removed the cron job in the happy path).
      if (triggered) {
        try { await rest.deleteJob(ns, triggered); } catch (e) { /* best effort */ }
      }
      try { await rest.deleteCronJob(ns, NAME); } catch (e) { /* best effort */ }
    }
  });
});
