'use strict';

// D7 defect journey — UI defect 5: the empty default workspace is listed as a
// project.
//
// An agent with no named project still checks out a default workspace it can
// run jobs in, but that checkout is NOT a tracked project. The Projects tab
// (and the /worker/projects endpoint) must therefore not list it. The defect
// is a dashboard that surfaces the default workspace as if it were a project a
// user could pick — mirror of the system case J6-04.
//
// On the dashboard we walk every project card that is rendered and require
// none to be named after the default workspace; at the REST layer we require
// the same of /worker/projects. The fixture documents the workspace name and
// its expected absence from the listing, so both comparisons are against an
// independent ground truth and the stub (which lists it) fails.

const { test } = require('./fixtures.js');
const { equal, fail, notIncludes } = require('../lib/assert');

test.describe('D7 agent detail — default workspace is not a project', () => {
  test('no project card (and no REST project) is the default workspace', async ({
    fixture: fx,
    rest,
    agentDetail,
  }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;
    const ws = fx.workspace;
    if (!ws || !ws.name) fail('fixture manifest has no workspace manifest (D7 pre-condition missing)');

    // ================= dashboard project cards =================
    await agentDetail.open('projects');
    const entries = await agentDetail.projectEntries();

    // The default workspace, if wrongly listed, appears as a project named
    // after it (the stub lists "workspace" / "/workspace"). A correct dashboard
    // never renders it, and the empty state ("No tracked projects found on
    // worker.") is fine too.
    const names = entries.map((e) => e.name);
    notIncludes(names.join('\n'), ws.name, 'default workspace listed as a project (dashboard)');

    // ================= REST worker projects endpoint =================
    const list = await rest.getAgentWorkerProjects(ns, agent);
    const rows = Array.isArray(list) ? list : (list.projects || []);
    const restNames = rows.map((r) => r.name);
    notIncludes(restNames.join('\n'), ws.name, 'default workspace listed as a project (REST)');
  });
});
