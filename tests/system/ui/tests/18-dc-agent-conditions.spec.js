'use strict';

// Defect case (UI-10): the Agent page must surface its health conditions —
// specifically missing global instructions (J6-13) and invisible mounts
// (J6-14). The overview "Conditions" section must report each with its real
// outcome (status chip + reason), never claim a health failure is fine. The
// fixture's `conditions` are the ground truth: an agent whose global
// instructions did not load (InstructionsLoaded False/Missing) and whose
// mounted files or env vars are hidden from jobs (MountsVisible
// False/Invisible). A dashboard that flips either to True (or omits the
// section entirely) leaves the user blind to the failure.

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { conditionLabel, reasonLabel } = require('../lib/conditions');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('agent health conditions surface on the Agent page (J6-13/J6-14)', () => {
  test('missing global instructions and invisible mounts show as False conditions on API and overview', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const want = fx.conditions;
    if (!want || !want.length) {
      fail('fixture has no conditions to verify (UI-10 pre-condition missing)');
    }
    const ns = fx.namespace;
    const agent = fx.conditionsAgent || fx.agent.name;
    const agentDetail = new AgentDetailPage(runner, runner.page, ns, agent);

    // ---- API: the agent must report its real health -------------------------
    const apiAgent = await rest.agent(ns, agent);
    const apiConds = (apiAgent.conditions || []).map((c) => ({ type: c.type, status: c.status, reason: c.reason }));
    if (!apiConds.length) {
      fail('agent API reports no health conditions (user is blind to the agent health)');
    }
    const apiMissing = want.find((w) => w.type === 'InstructionsLoaded');
    const apiMount = want.find((w) => w.type === 'MountsVisible');
    if (!apiMissing || !apiMount) {
      fail('fixture conditions do not include InstructionsLoaded and MountsVisible (UI-10 pre-condition)');
    }
    const apiMissingRow = apiConds.find((c) => c.type === 'InstructionsLoaded');
    const apiMountRow = apiConds.find((c) => c.type === 'MountsVisible');
    if (!apiMissingRow || !apiMountRow) {
      fail('agent API is missing the global-instructions/mounts health condition');
    }
    equal(apiMissingRow.status, apiMissing.status, 'global-instructions condition status (API vs fixture)');
    equal(apiMissingRow.reason, apiMissing.reason, 'global-instructions condition reason (API vs fixture)');
    equal(apiMountRow.status, apiMount.status, 'mounts condition status (API vs fixture)');
    equal(apiMountRow.reason, apiMount.reason, 'mounts condition reason (API vs fixture)');

    // ---- dashboard: the overview Conditions section must match --------------
    await agentDetail.open('overview');
    const shown = await agentDetail.conditionsState();
    if (!shown.length) {
      fail('Agent overview shows no Conditions section (missing global instructions / invisible mounts hidden)');
    }
    const shownMissing = shown.find((c) => c.label.indexOf(conditionLabel('InstructionsLoaded')) >= 0);
    const shownMount = shown.find((c) => c.label.indexOf(conditionLabel('MountsVisible')) >= 0);
    if (!shownMissing) {
      fail('Agent overview does not surface the global-instructions health condition');
    }
    if (!shownMount) {
      fail('Agent overview does not surface the mounts health condition');
    }
    // A False/Missing global-instructions condition renders as 'configured but
    // unreadable'; a True one renders as 'loaded' (the defect hides the failure).
    equal(shownMissing.status, apiMissing.status, 'global-instructions condition status (dashboard vs fixture)');
    equal(shownMissing.reason, reasonLabel(apiMissing.reason), 'global-instructions condition reason (dashboard vs fixture)');
    equal(shownMount.status, apiMount.status, 'mounts condition status (dashboard vs fixture)');
    equal(shownMount.reason, reasonLabel(apiMount.reason), 'mounts condition reason (dashboard vs fixture)');
  });
});
