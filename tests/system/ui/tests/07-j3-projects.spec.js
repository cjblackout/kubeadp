'use strict';

// J3 dashboard journey: the agent-detail Projects tab. The worker's tracked
// projects are shown on the agent detail page and served by the worker /projects
// endpoint. Each project's fields are compared against the fixture manifest
// (independent ground truth); the dashboard and the REST endpoint must also agree
// with each other.
//
//   projects   -> each card's name/source/path/branch @ head/job-count equals the
//                 fixture project, and the REST /worker/projects list agrees

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

test.describe('J3 agent detail — projects', () => {
  test('project cards and the worker projects endpoint match the fixture', async ({
    fixture: fx,
    rest,
    agentDetail,
  }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;
    const want = fx.projects;
    if (!want || !want.length) fail('fixture manifest has no projects to verify (J3 pre-condition missing)');

    // Load the agent detail page on the Projects tab.
    await agentDetail.open('projects');

    // ================= dashboard project cards =================
    const entries = await agentDetail.projectEntries();
    if (entries.length !== want.length) {
      fail(`projects pane shows ${entries.length} project(s), fixture has ${want.length}; names=${JSON.stringify(entries.map((e) => e.name))}`);
    }
    for (let i = 0; i < want.length; i++) {
      const e = entries[i];
      const w = want[i];
      equal(e.name, w.name, `project[${i}] name (dashboard vs fixture)`);
      if (w.source) equal(e.source, w.source, `project[${i}] source (dashboard vs fixture)`);
      if (w.path) equal(e.path, w.path, `project[${i}] path (dashboard vs fixture)`);
      if (w.branch) {
        const expBranch = w.head ? `${w.branch} @ ${String(w.head).slice(0, 8)}` : w.branch;
        equal(e.branchLine, expBranch, `project[${i}] branch line (dashboard vs fixture)`);
      }
      if (w.jobs_count !== undefined) equal(e.jobsCount, w.jobs_count, `project[${i}] job count (dashboard vs fixture)`);
    }

    // ================= REST worker projects endpoint =================
    const list = await rest.getAgentWorkerProjects(ns, agent);
    const rows = Array.isArray(list) ? list : (list.projects || []);
    if (rows.length !== want.length) {
      fail(`REST /worker/projects lists ${rows.length} project(s), fixture has ${want.length}; names=${JSON.stringify(rows.map((r) => r.name))}`);
    }
    for (let i = 0; i < want.length; i++) {
      const r = rows[i % rows.length];
      const w = want[i];
      equal(r.name, w.name, `project[${i}] name (REST vs fixture)`);
      if (w.source) equal(r.source, w.source, `project[${i}] source (REST vs fixture)`);
      if (w.path) equal(r.path, w.path, `project[${i}] path (REST vs fixture)`);
      if (w.jobs_count !== undefined) equal(r.jobs_count, w.jobs_count, `project[${i}] job count (REST vs fixture)`);
    }

    // sub-check: the dashboard and the REST endpoint agree on the project names
    for (let i = 0; i < want.length; i++) {
      equal(entries[i % entries.length].name, rows[i % rows.length].name, `project[${i}] name (dashboard vs REST)`);
    }
  });
});
