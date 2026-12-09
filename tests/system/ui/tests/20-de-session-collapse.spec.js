'use strict';

// Defect case (UI-12): the orchestrator Sessions drawer keeps a single open
// slot. Opening one session's terminal expands that element and collapses any
// previously-open session, so exactly one terminal is on screen at a time
// (ui/src/components/SessionDrawer.tsx holds one `openSession` value). The
// defect is keeping more than one session expanded at once — opening a second
// session leaves the first one's terminal on screen too.
//
// The drawer is pure client-side interaction state — no API or CR records
// which sessions are expanded — so this case is measured on the dashboard
// only; the API side is exercised for the session rows themselves (they must
// exist and belong to the agent).

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('opening a session terminal collapses the previously-open session (UI-12)', () => {
  test('expanding a second session closes the first so only the new one shows a terminal', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const want = fx.sessionCollapse || {};
    if (!want.collapseOthers) {
      fail('fixture does not require a single open session (UI-12 pre-condition)');
    }
    const ns = fx.namespace;
    const agent = fx.orchestratorAgent || fx.agent.name;
    const agentDetail = new AgentDetailPage(runner, runner.page, ns, agent);

    // ---- API: the sessions exist and belong to the agent ---------------------
    const list = await rest.agentSessions(ns);
    const apiSessions = (list && list.sessions) || [];
    if (apiSessions.length < 2) {
      fail('API reported fewer than two sessions for the agent (pre-condition for the collapse case)');
    }
    equal(apiSessions[0].agentName, agent, 'first session belongs to the agent (API vs fixture)');
    equal(apiSessions[1].agentName, agent, 'second session belongs to the agent (API vs fixture)');

    // ---- dashboard: opening the second session must collapse the first -------
    await agentDetail.open('sessions');
    const m = await agentDetail.sessionCollapse();
    if (m.aAfterFirst !== 'true') {
      fail('first session did not expand when opened (dashboard pre-condition)');
    }
    if (m.bAfterSecond !== 'true') {
      fail('second session did not expand when opened (dashboard pre-condition)');
    }
    equal(m.aAfterSecond, 'false', 'opening a second session collapses the first so only the new terminal shows (dashboard)');
  });
});
