'use strict';

// J3 dashboard journey: the agent-detail Projects tab. The agent's projects are
// shown on the agent detail page (one row per Project: name link plus the
// repository names as Contexts) and the worker /projects endpoint serves the
// per-repository view. Every dashboard value is compared against the fixture
// manifest (independent ground truth); the dashboard and the REST endpoint must
// also agree with each other. The fixture names the worker repositories as
// <project>/<context>; the newest dashboard no longer renders source/path/
// branch/job count, so those stay REST-side comparisons only.
//
//   projects   -> each row's name and contexts equal the fixture projects, and
//                 the REST /worker/projects list agrees

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

test.describe('J3 agent detail — projects', () => {
  test('project rows and the worker projects endpoint match the fixture', async ({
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

    // The fixture names worker repositories as <project>/<context>. The
    // dashboard lists the agent's Projects, so map each Project to the ordered
    // set of its context names (first occurrence wins).
    const projectParts = [];
    const contextsFor = {};
    for (const w of want) {
      const parts = String(w.name).split('/');
      const proj = parts[0];
      const ctx = parts.slice(1).join('/');
      if (!contextsFor[proj]) {
        contextsFor[proj] = [];
        projectParts.push(proj);
      }
      if (ctx && contextsFor[proj].indexOf(ctx) === -1) contextsFor[proj].push(ctx);
    }

    // ================= dashboard project rows =================
    const entries = await agentDetail.projectEntries();
    if (entries.length !== projectParts.length) {
      fail(`projects pane shows ${entries.length} project(s), fixture has ${projectParts.length}; names=${JSON.stringify(entries.map((e) => e.name))}`);
    }
    for (let i = 0; i < projectParts.length; i++) {
      const e = entries[i];
      const proj = projectParts[i];
      equal(e.name, proj, `project[${i}] name (dashboard vs fixture)`);
      const shown = e.contexts ? e.contexts.split(',').map((s) => s.trim()).filter(Boolean) : [];
      const wantCtx = contextsFor[proj];
      const same = shown.length === wantCtx.length
        && shown.slice().sort().join('\n') === wantCtx.slice().sort().join('\n');
      if (!same) fail(`project[${i}] contexts (dashboard vs fixture): dashboard="${e.contexts}" fixture=${JSON.stringify(wantCtx)}`);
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

    // sub-check: every dashboard project names a project part present in the
    // REST worker projects list (dashboard names carry no <context> part)
    for (const e of entries) {
      if (!rows.some((r) => r.name === e.name || String(r.name).indexOf(e.name + '/') === 0)) {
        fail(`dashboard project "${e.name}" has no REST /worker/projects entry (REST names=${JSON.stringify(rows.map((r) => r.name))})`);
      }
    }
  });
});
