'use strict';

// J44 cron jobs: a cron job's whole life in the newest console — created
// through the form, then every value the console shows (detail state chip,
// detail schedule, list rows, the schedule editor, the execution history) is
// compared against the REST API, the independent source of truth. The case
// drives Suspend/Resume, the schedule editor (every preset plus a custom
// expression) against the stored schedule, a manual Run Now (which must
// produce a real Job that shows up in the Execution History and can be opened),
// the delete dialog (deleting the cron job and its jobs), and a table of
// refused values.
//
//   replaces: ui-b/07-teams-projects-cronjobs (Cron Jobs pages),
//             ui-b/04-forms-create (the cron form), ui-b/25-console-defects
//             (cron form refusals), ui-b/21-lists-and-sidebar (the Cron Jobs
//             rows), ui-b/20 (the cron delete dialog)

const { test } = require('./fixtures.js');
const { equal, fail, includes } = require('../lib/assert');

test.describe('J44 cron jobs — create, watch, edit the schedule, run, delete', () => {
  test(
    'a cron job whole life: form, schedule editor, run-now, history, delete with its jobs, refusals',
    // This case drives a long journey (a preset-per-save schedule loop plus a
    // run-now that waits for a real job), so it needs a larger budget.
    { timeout: 420000 },
    async ({ page, fixture: fx, rest, runner, cronjobs: cron }) => {
      // A native beforeunload ("unsaved changes") can fire when navigating away
      // from a dirty create/edit form. The delete confirmation is a custom DOM
      // dialog (not a native alert), so accepting native dialogs is safe here.
      page.on('dialog', (d) => d.accept().catch(() => {}));

      const ns = fx.namespace;
      const agent = fx.agent.name;

      // The fixture names worker repositories as <project>/<context>; the cron
      // form picks a Project of the agent, so take the first project part.
      const projectParts = [];
      for (const w of fx.projects || []) {
        const proj = String(w.name).split('/')[0];
        if (projectParts.indexOf(proj) === -1) projectParts.push(proj);
      }
      if (!projectParts.length) fail('fixture manifest has no projects (pre-condition missing)');
      const project = projectParts[0];

      const NAME = 'uitest-42-cron';
      const SCHEDULE = '*/30 * * * *';
      const PROMPT = 'cron 42 prompt: touch cron42.txt';
      const REFUSE_NAME = NAME + '-refuse';

      let triggered = null;
      try {
        // (0) The list vs the API — the independent source. Every row the
        // console shows must match the API (schedule and state).
        await cron.openList();
        const L0 = await rest.cronJobs(ns);
        const rows0 = await cron.listRows();
        equal(rows0.length, (L0.cronJobs || []).length, 'cron list row count vs API count');
        for (const item of L0.cronJobs || []) {
          const row = rows0.find((r) => r.name === item.name);
          if (!row) fail('the cron list is missing a row for the API cron job ' + item.name);
          equal(row.schedule, item.schedule, 'cron list schedule vs API: ' + item.name);
          equal(row.state, item.suspend ? 'Suspended' : 'Enabled', 'cron list state vs API: ' + item.name);
        }

        // (1) Create through the form; the app lands on the detail page.
        await cron.createCron({ name: NAME, schedule: SCHEDULE, agent, project, prompt: PROMPT });
        const created = await runner.waitFor(
          async () => {
            const l = await rest.cronJobs(ns);
            return (l.cronJobs || []).find((x) => x.name === NAME) || null;
          },
          { timeout: 30000, message: 'the cron job created through the form to appear in the API' },
        );
        equal(created.schedule, SCHEDULE, 'API schedule vs submitted');
        equal(created.suspend, false, 'API suspend flag after create');
        equal(created.concurrencyPolicy || 'Forbid', 'Forbid', 'API concurrency policy vs form default');

        // (2) The detail page vs the API.
        const state0 = await runner.waitFor(() => cron.detailState(), {
          timeout: 20000,
          message: 'the detail state chip',
        });
        equal(state0, 'Enabled', 'detail state chip after create (API suspend is false)');
        equal(await cron.detailSchedule(), SCHEDULE, 'detail schedule vs submitted');

        // (3) Suspend / Resume through the detail buttons; the API and the chip
        // must follow.
        await cron.suspendResumeButton().click({ timeout: 10000 });
        await runner.waitFor(
          async () => ((await rest.cronJob(ns, NAME)).suspend === true),
          { timeout: 30000, message: 'the API suspend flag after Suspend' },
        );
        await runner.waitFor(
          async () => ((await cron.detailState()) === 'Suspended'),
          { timeout: 30000, message: 'the detail chip to turn Suspended' },
        );
        equal(await cron.detailState(), 'Suspended', 'detail chip after suspend');

        await cron.suspendResumeButton().click({ timeout: 10000 });
        await runner.waitFor(
          async () => ((await rest.cronJob(ns, NAME)).suspend === false),
          { timeout: 30000, message: 'the API suspend flag after Resume' },
        );
        await runner.waitFor(
          async () => ((await cron.detailState()) === 'Enabled'),
          { timeout: 30000, message: 'the detail chip to turn Enabled' },
        );
        equal(await cron.detailState(), 'Enabled', 'detail chip after resume');

        // (4) The list vs the API again (the state is back to Enabled).
        await cron.openList();
        const L4 = await rest.cronJobs(ns);
        const rows4 = await cron.listRows();
        equal(rows4.length, (L4.cronJobs || []).length, 'cron list row count vs API count (after suspend/resume)');
        for (const item of L4.cronJobs || []) {
          const row = rows4.find((r) => r.name === item.name);
          if (!row) fail('the cron list is missing a row for the API cron job ' + item.name);
          equal(row.schedule, item.schedule, 'cron list schedule vs API: ' + item.name);
          equal(row.state, item.suspend ? 'Suspended' : 'Enabled', 'cron list state vs API: ' + item.name);
        }

        // (5) The schedule editor, every form, against the stored schedule. The
        // name is immutable on the edit form; each preset and the custom
        // expression must fill the input and be stored verbatim by the API.
        await cron.openEdit(NAME);
        equal(await cron.nameFieldDisabled(), true, 'the name field is immutable on the edit form');
        const presets = [
          { label: 'Every 30 min', cron: '*/30 * * * *' },
          { label: 'Every hour', cron: '0 * * * *' },
          { label: 'Every 6 hours', cron: '0 */6 * * *' },
          { label: 'Daily, 9:00', cron: '0 9 * * *' },
          { label: 'Weekdays, 9:00', cron: '0 9 * * 1-5' },
          { label: 'Mondays, 10:00', cron: '0 10 * * 1' },
          { label: 'First of the month, 10:00', cron: '0 10 1 * *' },
        ];
        for (const pre of presets) {
          await cron.pickPreset(pre.label);
          equal(await cron.scheduleValue(), pre.cron, `preset "${pre.label}" fills the schedule input`);
          await cron.saveChanges();
          equal((await rest.cronJob(ns, NAME)).schedule, pre.cron, `stored schedule after saving preset "${pre.label}"`);
          await cron.openEdit(NAME);
        }
        const CUSTOM = '15 6 * * *';
        await cron.setScheduleInput(CUSTOM);
        equal(await cron.scheduleValue(), CUSTOM, 'a custom schedule is kept in the input');
        await cron.saveChanges();
        equal((await rest.cronJob(ns, NAME)).schedule, CUSTOM, 'stored schedule after saving the custom schedule');

        // (6) Run Now must produce a real Job labelled with the cron job. We are
        // on the detail page after the custom save.
        await runner.waitFor(() => cron.detailState(), {
          timeout: 20000,
          message: 'the detail state chip before run-now',
        });
        await cron.triggerButton().click({ timeout: 10000 });
        const found = await runner.waitFor(
          async () => {
            const j = await rest.nsJobs(ns);
            return (
              (j.jobs || []).find(
                (x) => (x.labels && x.labels['kubeadp.io/cronjob'] === NAME) || String(x.name).startsWith(NAME + '-'),
              ) || null
            );
          },
          { timeout: 90000, message: 'the job the run-now created' },
        );
        if (!found) fail('run-now created no job');
        triggered = found.name;
        equal(found.labels && found.labels['kubeadp.io/cronjob'], NAME, 'the run-now job carries the cronjob label');

        // (7) The Execution History shows the execution, and it can be opened.
        await cron.openDetail(NAME);
        await cron.openHistoryTab();
        await runner.waitFor(
          async () => (await cron.historyJobNames()).length > 0,
          { timeout: 60000, message: 'the execution to appear in the history' },
        );
        equal((await cron.historyJobNames()).includes(triggered), true, 'the triggered job appears in the Execution History');
        await cron.openHistoryExecution(triggered);

        // (8) Delete the cron job; its jobs go with it (verified through the API).
        await cron.openDetail(NAME);
        await cron.openDeleteDialog(NAME);
        const dtext = await cron.deleteDialogText();
        includes(dtext, `Are you sure you want to delete cron job "${NAME}"?`, 'the delete dialog names the cron job');
        includes(dtext, 'This action cannot be undone.', 'the delete dialog warns it cannot be undone');
        await cron.confirmDeleteDialog();
        let code = null;
        try {
          await rest.cronJob(ns, NAME);
        } catch (e) {
          const mm = /-> (\d{3})/.exec(String(e.message));
          code = mm ? mm[1] : null;
        }
        equal(code, '404', 'the deleted cron job is gone from the API');
        // The child Jobs are owned by the cron job (owner reference), so deleting
        // it cascades to them; allow the GC + the job finalizer time to finish.
        await runner.waitFor(
          async () => {
            const left = (await rest.nsJobs(ns)).jobs || [];
            return (
              left.filter(
                (x) => (x.labels && x.labels['kubeadp.io/cronjob'] === NAME) || String(x.name).startsWith(NAME + '-'),
              ).length === 0
            );
          },
          { timeout: 60000, message: 'the cron job and its jobs to be gone after the delete' },
        );

        // (9) Refused values, table-driven: an invalid schedule is refused at
        // its field and in the Required banner, and no cron job is created.
        await cron.openCreate();
        await cron.fillCreateBase({ name: REFUSE_NAME, agent, project, prompt: PROMPT });
        const refused = [
          { value: '0 9 * *', message: 'Expected exactly 5 fields: minute, hour, day, month, weekday.' },
          { value: '61 9 * * *', message: 'Invalid cron expression.' },
        ];
        for (const row of refused) {
          await cron.setScheduleInput(row.value);
          await cron.clickCreate().click({ timeout: 10000 });
          await page.waitForTimeout(400);
          includes(await cron.scheduleHint(), row.message, `refused schedule "${row.value}" shows its field message`);
          includes(await cron.requiredBanner(), 'Schedule', `refused schedule "${row.value}" is named in the Required banner`);
          const names = ((await rest.cronJobs(ns)).cronJobs || []).map((x) => x.name);
          equal(names.includes(REFUSE_NAME), false, `refused schedule "${row.value}" created no cron job`);
        }
        // A valid schedule again, then an empty prompt is its own refusal.
        await cron.pickPreset('Every hour');
        await cron.setPrompt('');
        await cron.clickCreate().click({ timeout: 10000 });
        await page.waitForTimeout(400);
        includes(await cron.requiredBanner(), 'Prompt', 'an empty prompt is named in the Required banner');
        const names2 = ((await rest.cronJobs(ns)).cronJobs || []).map((x) => x.name);
        equal(names2.includes(REFUSE_NAME), false, 'an empty prompt created no cron job');
      } finally {
        // Best-effort cleanup so re-runs start clean.
        if (triggered) {
          try {
            await rest.deleteJob(ns, triggered);
          } catch (e) {
            /* best effort */
          }
        }
        try {
          await rest.deleteCronJob(ns, NAME);
        } catch (e) {
          /* best effort */
        }
      }
    },
  );
});
