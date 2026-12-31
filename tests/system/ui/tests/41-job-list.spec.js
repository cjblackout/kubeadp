'use strict';

// The jobs list: many jobs in every state, and the list's own controls —
// filters, sort, pagination, selection over pages, and batch stop / batch
// delete where one job of the batch fails (a job that disappears while the
// dialog is open, and two people on one job). Every value the list shows is
// compared against the REST API (lib/rest.js), the independent source; the UI
// is the system under test, never the source of truth.
//
// replaces (tests/ui, MOVED.md) — the jobs rows / dialogs of these multi-route
// cases; the filter, sort, pagination, selection and batch behaviours have no
// prior tests/ui case and are NEW coverage:
//   ui-b/04-forms-create   — ui_forms_validation_summary_banner,
//                            ui_forms_prefill_and_disabled_reason (the job form)
//   ui-b/25-console-defects — ui_job_form_requires_project_and_model
//   ui-b/21-lists-and-sidebar — ui_unified_list_tables_desktop (the Jobs rows,
//                            Name-sort -> URL sort param),
//                            ui_list_tables_mobile_no_overflow (the Jobs rows)
//   ui-b/20-deletion-confirmations — the job delete dialog (row + batch)
//   ui-a/01-j1-create (tests/system/ui) — the LIST and DELETE parts
// The job detail tab set / transcript / share link are 43-terminals; the job
// Files tab is 40-job-day. Engine parity (ui-b/14) stays open: the fixture is
// single-engine, so a second engine cannot be driven here.
//
// Self-proof: the first step compares every rendered state cell against the
// API phase/worker and fails on the stub's deliberately-wrong 'j3-stub' row.

const { test } = require('./fixtures');
const { equal, includes, fail, deepEqual } = require('../lib/assert');
const { env, uiJobState } = require('../lib/env');

// Poll an API predicate until it returns a truthy value; fail with a labelled
// message on timeout (never a bare Playwright timeout).
async function waitForApi(fn, { timeout = 120000, interval = 1000, message }) {
  const t0 = Date.now();
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() - t0 > timeout) fail(`timeout waiting for ${message}`);
    await new Promise((r) => setTimeout(r, interval));
  }
}

const isTerminal = (j) => j && (j.phase === 'Completed' || j.phase === 'Failed');

test(
  'the jobs list shows every job correctly: filters, sort, pages, selection and batch actions',
  // This case creates ~20 jobs and drives many list operations, so it needs a
  // longer budget than the default.
  { timeout: 300000 },
  async ({ page, fixture: fx, rest, runner, jobs, jobCreate }) => {
  const ns = fx.namespace;
  const agent = fx.agent.name;
  const isDesktop = (await page.viewportSize()).width >= 768;

  // Jobs this case creates; cleaned up at the end regardless of outcome.
  const mine = [];
  const make = (name) => {
    mine.push(name);
    return name;
  };
  const cleanup = async () => {
    for (const n of mine) {
      await rest.deleteJob(ns, n).catch(() => {});
    }
  };

  try {
    // -- 1. every rendered job's state cell matches the API --------------------
    // The independent source is the all-ns REST list; the UI state cell is the
    // console's state function of the API phase + worker status.
    const list0 = await rest.listJobs();
    const apiByName = new Map(list0.jobs.map((j) => [`${j.namespace}/${j.name}`, j]));
    await jobs.open();
    await jobs.waitForRows();
    const shown = await jobs.listedJobs();
    for (const s of shown) {
      const apiJob = apiByName.get(`${s.ns}/${s.name}`);
      if (!apiJob) {
        fail(`list shows ${s.ns}/${s.name} which the API list does not return`);
      }
      const uiState = await jobs.stateInRow(s.ns, s.name);
      equal(uiState, uiJobState(apiJob), `state cell for ${s.ns}/${s.name} vs API phase/worker`);
    }

    // -- 2. many jobs: create a batch so the list spans the states -------------
    const BATCH = 12;
    for (let i = 1; i <= BATCH; i += 1) {
      const name = make(`uitest41-b${String(i).padStart(2, '0')}`);
      await rest.createJob(ns, {
        name,
        description: 'uitest41 list case batch job',
        agentRef: { name: agent },
      });
    }
    // A dedicated job brought to a terminal phase: its stop is the
    // deterministic "one that fails" of the batch-stop case.
    const c1 = make('uitest41-c1');
    await rest.createJob(ns, {
      name: c1,
      description: 'uitest41 list case stop-failure job',
      agentRef: { name: agent },
    });
    await waitForApi(
      async () => {
        const j = await rest.job(ns, c1);
        return isTerminal(j) ? j : null;
      },
      { message: `${c1} to reach a terminal phase` },
    );

    // Re-read the list: every rendered job still matches the API (the new
    // batch jobs appear in the states the API reports).
    await jobs.open();
    await jobs.waitForRows();
    const shown2 = await jobs.listedJobs();
    const list2 = await rest.listJobs();
    const api2 = new Map(list2.jobs.map((j) => [`${j.namespace}/${j.name}`, j]));
    for (const s of shown2) {
      const apiJob = api2.get(`${s.ns}/${s.name}`);
      if (!apiJob) fail(`list shows ${s.ns}/${s.name} which the API list does not return`);
      const uiState = await jobs.stateInRow(s.ns, s.name);
      equal(uiState, uiJobState(apiJob), `state cell for ${s.ns}/${s.name} after batch vs API`);
    }

    // -- 3. filters: state, name, agent, label selector ------------------------
    // Each filtered UI list is compared against the same filter through the API.
    const namesOf = (rows) => rows.map((r) => r.name).sort();

    // 3a. state filter: the terminal job c1 appears under its own state, and no
    // job the API does not report in that state is shown (the set of in-flight
    // jobs is still moving, so this checks precision + the known member rather
    // than a full set snapshot).
    const c1State = uiJobState(await rest.job(ns, c1));
    await jobs.open();
    await jobs.openFilter(/State/);
    await jobs.chooseFilterOption(c1State);
    const filtered = await jobs.listedJobs();
    equal(
      filtered.some((j) => j.ns === ns && j.name === c1),
      true,
      `state filter "${c1State}" shows the terminal job ${c1}`,
    );
    const apiState = new Set(
      (await rest.listJobsQ({ state: c1State })).jobs.map((j) => `${j.namespace}/${j.name}`),
    );
    deepEqual(
      filtered.filter((j) => !apiState.has(`${j.ns}/${j.name}`)),
      [],
      `state filter "${c1State}" shows only jobs the API reports in that state`,
    );

    // 3b. name filter = substring match on name (the API's name filter).
    await jobs.open();
    await jobs.setNameFilter('uitest41-b');
    const nameFiltered = await jobs.listedJobs();
    const apiName = (await rest.listJobsQ({ name: 'uitest41-b' })).jobs;
    deepEqual(namesOf(nameFiltered), apiName.map((j) => j.name).sort(), 'name filter UI rows vs API');

    // 3c. agent filter = the API's kubeadp.io/agent label filter.
    await jobs.open();
    await jobs.openFilter(/Agent/);
    await jobs.chooseFilterOption(agent);
    const agentFiltered = await jobs.listedJobs();
    const apiAgent = (await rest.listJobsQ({ labelSelector: `kubeadp.io/agent=${agent}` })).jobs;
    deepEqual(namesOf(agentFiltered), apiAgent.map((j) => j.name).sort(), 'agent filter UI rows vs API');

    // 3d. an invalid label selector is refused at the field, and the API
    // refuses the same selector with a 400 (independent source).
    await jobs.open();
    await jobs.setLabelFilter('not a selector');
    const labelErr = await jobs.labelErrorText();
    includes(labelErr, 'Not a label selector', 'invalid label selector shows the field error');
    const badSel = await rest.listJobsRaw({ labelSelector: 'not a selector' });
    equal(badSel.status, 400, 'API rejects the invalid label selector with 400');

    // 3e. a valid label selector filters (cleared afterwards).
    await jobs.setLabelFilter(`kubeadp.io/agent=${agent}`);
    const labelFiltered = await jobs.listedJobs();
    const apiLabel = (await rest.listJobsQ({ labelSelector: `kubeadp.io/agent=${agent}` })).jobs;
    deepEqual(namesOf(labelFiltered), apiLabel.map((j) => j.name).sort(), 'valid label selector UI rows vs API');

    // -- 4. sort by Name (desktop table) ---------------------------------------
    if (isDesktop) {
      await jobs.open();
      await jobs.setNameFilter('uitest41-b');
      const sortRes = await jobs.sortColumn('Name');
      equal(sortRes, 'ascending', 'Name column aria-sort after clicking it');
      includes(page.url(), 'sort=name', 'URL carries the sort param after clicking Name');
      const uiOrder = (await jobs.listedJobs()).map((r) => r.name);
      const apiOrder = (await rest.listJobsQ({ name: 'uitest41-b', sortBy: 'name', sortOrder: 'asc' })).jobs.map(
        (j) => j.name,
      );
      deepEqual(uiOrder, apiOrder, 'Name-sorted UI order vs API sortBy=name asc');
    }

    // -- 5. pagination (desktop table): page size 10 over the 12 batch jobs ----
    if (isDesktop) {
      await jobs.open();
      await jobs.setNameFilter('uitest41-b');
      await jobs.setPageSize(10);
      const pag = (await rest.listJobsQ({ name: 'uitest41-b', limit: 10, offset: 0 })).pagination;
      if (!pag || typeof pag.totalCount !== 'number') {
        fail('API /jobs returned no pagination object for a page-size-10 query over the batch');
      }
      equal(await jobs.pageRangeText(), `1-10 of ${pag.totalCount}`, 'pagination range text vs API totalCount');
      const page1 = (await jobs.listedJobs()).map((r) => r.name).sort();
      const api1 = (await rest.listJobsQ({ name: 'uitest41-b', limit: 10, offset: 0 })).jobs.map((j) => j.name).sort();
      deepEqual(page1, api1, 'page 1 UI rows vs API limit/offset slice');
      equal(await jobs.isNextDisabled(), false, 'Next enabled while hasMore');
      await jobs.nextPage().click();
      await jobs.waitForListSettle();
      const page2 = (await jobs.listedJobs()).map((r) => r.name).sort();
      const api2slice = (await rest.listJobsQ({ name: 'uitest41-b', limit: 10, offset: 10 })).jobs.map((j) => j.name).sort();
      deepEqual(page2, api2slice, 'page 2 UI rows vs API limit/offset slice');
      equal(await jobs.isNextDisabled(), true, 'Next disabled on the last page');
      equal(await jobs.isPrevDisabled(), false, 'Previous enabled off the first page');
    }

    // -- 6. selection over pages (desktop table) -------------------------------
    if (isDesktop) {
      await jobs.open();
      await jobs.setNameFilter('uitest41-b');
      await jobs.setPageSize(10);
      const rows1 = await jobs.listedJobs();
      await jobs.toggleSelect(rows1[0].ns, rows1[0].name);
      await jobs.toggleSelect(rows1[1].ns, rows1[1].name);
      equal(await jobs.batchBarText(), '2 jobs selected', 'batch bar after selecting two on page 1');
      await jobs.nextPage().click();
      await jobs.waitForListSettle();
      const rows2 = await jobs.listedJobs();
      await jobs.toggleSelect(rows2[0].ns, rows2[0].name);
      equal(await jobs.batchBarText(), '3 jobs selected', 'selection survives the page change (3 across pages)');
      await jobs.clearSelection().click();
      await page.waitForTimeout(400);
      equal(await jobs.batchBarText(), null, 'Clear empties the selection');
    }

    // -- 7. batch stop of several, one of which fails --------------------------
    // A burst of fresh jobs queues up: the worker runs them one at a time, so
    // several are non-terminal (Queued/Pending) — the "stop succeeds" side. c1
    // is terminal — its stop is the deterministic "one that fails".
    // Select c1 first: filter to it so it is guaranteed visible, then select.
    await jobs.open();
    await jobs.setNameFilter('uitest41-c');
    await jobs.toggleSelect(ns, c1);
    // The burst of fresh jobs queues up: the worker runs them one at a time, so
    // several are non-terminal (Queued/Pending) — the "stop succeeds" side.
    const burst = [];
    for (let i = 1; i <= 5; i += 1) {
      const name = make(`uitest41-q${String(i).padStart(2, '0')}`);
      await rest.createJob(ns, { name, description: 'uitest41 batch-stop burst', agentRef: { name: agent } });
      burst.push(name);
    }
    // Pick two that are still waiting (Queued/Pending, not Running): a waiting
    // job's stop is accepted and it cannot complete before the stop, so the
    // outcome (and the toast count) is deterministic.
    const burstJobs = await Promise.all(burst.map((n) => rest.job(ns, n)));
    const stopSucc = burstJobs
      .filter((j) => j.phase === 'Queued' || j.phase === 'Pending')
      .slice(0, 2)
      .map((j) => j.name);
    if (stopSucc.length < 2) {
      fail(`the burst left ${stopSucc.length} waiting job(s); two are needed for the batch-stop case`);
    }
    // Filter to the burst (the c1 selection survives the filter change) and
    // select two of its non-terminal jobs.
    await jobs.setNameFilter('uitest41-q');
    for (const n of stopSucc) await jobs.toggleSelect(ns, n);
    await jobs.stopSelected().click();
    await jobs.waitForDialog();
    includes(await jobs.dialogText(), 'Stop Jobs', 'batch stop dialog title');
    includes(await jobs.dialogText(), 'Running and waiting jobs will be stopped', 'batch stop dialog message');
    await jobs.confirmDialog('Stop All').click();
    await page.waitForTimeout(1500);
    // The independent outcome: c1's stop was refused (it is terminal) so it is
    // unchanged; the two waiting jobs' stops were accepted. The toast states
    // that exact split.
    const c1After = await rest.job(ns, c1);
    equal(uiJobState(c1After), c1State, 'the terminal job is unchanged by the refused stop');
    includes(
      (await page.locator('body').innerText()) || '',
      '2 succeeded, 1 failed',
      'batch stop toast: the two waiting jobs stopped, the terminal job failed',
    );

    // -- 8. batch delete where one job disappears while the dialog is open -----
    const d1 = make('uitest41-d1');
    const d2 = make('uitest41-d2');
    await rest.createJob(ns, { name: d1, description: 'uitest41 delete case d1', agentRef: { name: agent } });
    await rest.createJob(ns, { name: d2, description: 'uitest41 delete case d2', agentRef: { name: agent } });
    await jobs.open();
    await jobs.setNameFilter('uitest41-d');
    await jobs.toggleSelect(ns, d1);
    await jobs.toggleSelect(ns, d2);
    equal(await jobs.batchBarText(), '2 jobs selected', 'batch bar before delete');
    await jobs.deleteSelected().click();
    await jobs.waitForDialog();
    includes(await jobs.dialogText(), 'Delete Jobs', 'batch delete dialog title');
    includes(await jobs.dialogText(), 'cannot be undone', 'batch delete dialog message');
    // While the dialog is open, d1 disappears (deleted through the API).
    await rest.deleteJob(ns, d1);
    await jobs.confirmDialog('Delete All').click();
    await page.waitForTimeout(1500);
    // d2 was deleted by the batch; d1 was already gone (its delete is refused).
    const d1Gone = await rest.job(ns, d1).then(() => false).catch(() => true);
    const d2Gone = await rest.job(ns, d2).then(() => false).catch(() => true);
    equal(d2Gone, true, 'the batch delete removed d2 (API)');
    equal(d1Gone, true, 'd1 is gone (deleted while the dialog was open)');
    includes((await page.locator('body').innerText()) || '', '1 succeeded, 1 failed', 'batch delete partial-failure toast (one job vanished mid-dialog)');

    // -- 9. two people on one job ----------------------------------------------
    // Person A (this page) opens the stop dialog on e1 and leaves it open.
    // Person B (a second, independently logged-in browser context) deletes e1
    // through their own UI. A's confirm then hits the vanished job.
    const e1 = make('uitest41-e1');
    await rest.createJob(ns, { name: e1, description: 'uitest41 two-people job', agentRef: { name: agent } });
    await jobs.open();
    await jobs.setNameFilter('uitest41-e');
    await jobs.toggleSelect(ns, e1);
    await jobs.stopSelected().click();
    await jobs.waitForDialog();
    // Person B: a fresh context with its own login and its own hygiene.
    const browser = page.context().browser();
    const ctx2 = await browser.newContext();
    const bErrors = [];
    const page2 = await ctx2.newPage();
    page2.on('console', (m) => { if (m.type() === 'error') bErrors.push(m.text()); });
    page2.on('pageerror', (e) => bErrors.push(String(e)));
    page2.on('requestfailed', (r) => bErrors.push(`requestfailed ${r.url()}`));
    const token = env.token;
    await ctx2.addInitScript((t) => {
      try { localStorage.setItem('kubeadp.token', t); } catch (e) {}
    }, token);
    await page2.goto(`${env.baseUrl}/jobs`, { waitUntil: 'domcontentloaded' });
    // B finds e1 in their own list and batch-deletes it (selection + the batch
    // bar exist on both the desktop table and the phone cards).
    await page2.locator(`a[href="/jobs/${ns}/${e1}"]`).first().waitFor({ state: 'visible', timeout: 30000 });
    await page2
      .locator(`label:has(input[type=checkbox][aria-label="Select job ${e1}"])`)
      .first()
      .click();
    await page2.getByRole('button', { name: 'Delete Selected' }).first().click();
    await page2.locator('[role=alertdialog], [role=dialog]').last().waitFor({ state: 'visible', timeout: 8000 });
    await page2
      .locator('[role=alertdialog] button, [role=dialog] button', { hasText: 'Delete All' })
      .first()
      .click();
    await page2.waitForTimeout(1500);
    // A confirms the stop on the now-vanished job.
    await jobs.confirmDialog('Stop All').click();
    await page.waitForTimeout(1500);
    const e1Gone = await rest.job(ns, e1).then(() => false).catch(() => true);
    equal(e1Gone, true, 'person B deleted the job (API)');
    includes((await page.locator('body').innerText()) || '', '0 succeeded, 1 failed', "person A's stop of the deleted job fails");
    equal(bErrors.length, 0, `person B's context stayed clean: ${bErrors.slice(0, 3).join(' | ')}`);
    await ctx2.close().catch(() => {});

    // -- 10. every refused value of the job form, at its field -----------------
    // Table-driven: each row leaves one field wrong, submits, and checks the
    // exact message at that field, that no create POST fired, and (for the name
    // rule) that the API refuses the same value.
    const postHits = { n: 0 };
    page.on('request', (req) => {
      if (req.method() === 'POST' && /\/api\/v1\/namespaces\/[^/]+\/jobs(\?|$)/.test(req.url())) {
        postHits.n += 1;
      }
    });

    const fillBase = async ({ prompt, agent: withAgent, project, model }) => {
      await jobCreate.open();
      if (prompt) await jobCreate._setReactValue('#description', 'uitest41 form case');
      if (withAgent) await jobCreate._pickOptionContaining('agent', agent);
      if (project) await jobCreate._pickOptionContaining('project', '');
      if (model) await jobCreate._pickOptionContaining('job-model', '');
    };
    const submit = async () => {
      await page.getByRole('button', { name: /^Create$/ }).first().click();
      await page.waitForTimeout(700);
    };
    const formText = async () => ((await page.locator('main, form, body').first().innerText()) || '').replace(/\s+/g, ' ');

    // A required field that is left empty is named in the form's "Required:"
    // banner (the newest console's refusal message). The banner names the field
    // whenever that field is empty, so each row leaves its field empty and
    // checks the banner names it.
    const getRequiredBanner = async () =>
      page.evaluate(() => {
        const el = Array.from(document.querySelectorAll('*')).find(
          (e) => /Required:/.test(e.innerText || '') && (e.innerText || '').length < 120,
        );
        return el ? el.innerText.replace(/\s+/g, ' ').trim() : '';
      });
    const rows = [
      { label: 'Prompt', fill: { prompt: false, agent: true, project: false, model: false } },
      { label: 'Agent', fill: { prompt: true, agent: false, project: false, model: false } },
      { label: 'Project', fill: { prompt: true, agent: true, project: false, model: false } },
      { label: 'Model', fill: { prompt: true, agent: true, project: true, model: false } },
    ];
    for (const row of rows) {
      postHits.n = 0;
      await fillBase(row.fill);
      await submit();
      const banner = await getRequiredBanner();
      includes(banner, 'Required:', `${row.label} refused: the Required banner is shown`);
      includes(banner, row.label, `${row.label} is named in the Required banner (its field is empty)`);
      equal(postHits.n, 0, `${row.label} refused: no create POST fired`);
    }

    // The name rule: a set-but-invalid object name is refused at its field
    // (the lowercase/digits/hyphens message) and the API refuses the same name
    // (independent source for the name rule).
    postHits.n = 0;
    await fillBase({ prompt: true, agent: true, project: true, model: true });
    await page.getByRole('button', { name: /set\s*[ -]?name/i }).first().click();
    await jobCreate._setReactValue('input[aria-label="Name"]', 'Bad_Name!');
    await submit();
    includes(await formText(), 'Lowercase letters, digits and hyphens only.', 'the invalid name is refused at its field');
    equal(postHits.n, 0, 'invalid name refused: no create POST fired');
    const badName = await rest.createJobRaw(ns, {
      name: 'Bad_Name!',
      description: 'uitest41 invalid name probe',
      agentRef: { name: agent },
    });
    if (badName.status < 400) {
      fail(`API accepted the invalid job name Bad_Name! with status ${badName.status}`);
    }
  } finally {
    await cleanup();
  }
});
