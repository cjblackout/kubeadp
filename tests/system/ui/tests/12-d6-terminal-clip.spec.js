'use strict';

// D6 defect journey — UI defect 4: the session terminal's error panel is
// clipped off screen (desktop AND phone).
//
// A session that cannot attach to a terminal shows an error panel (Session
// not found / Session is not running) with Retry and View Log actions inside
// the always-dark terminal box. A correct dashboard keeps every action visible
// inside that box — the defect is the panel overflowing/clipping its actions
// off screen. This runs on every Playwright project (desktop/mobile x
// light/dark): the assertion is a real geometry measurement (each button's
// bounding box vs the container box), compared, per viewport, against the
// fixture requirement that the panel is not clipped.
//
//   terminal-panel-visible -> on the current viewport, every action button in
//                             the terminal error panel sits inside the panel
//                             box (not clipped)

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('D6 agent detail — terminal error panel clipping', () => {
  test('the terminal error panel keeps its actions on screen (desktop and phone)', async ({
    fixture: fx,
    runner,
  }) => {
    const want = fx.terminalPanel;
    if (!want) fail('fixture manifest has no terminalPanel manifest (D6 pre-condition missing)');

    const agentDetail = new AgentDetailPage(runner, runner.page, fx.namespace, fx.orchestratorAgent || fx.agent.name);
    await agentDetail.open('sessions');
    const m = await agentDetail.terminalErrorPanel();

    // The panel must render its actions at all (the surface exists).
    if (m.buttons === 0) {
      fail('terminal error panel shows no action buttons — the empty-state actions are missing');
    }
    // A correct panel keeps every action inside the box on every viewport.
    equal(m.allInViewport, true, `terminal error panel clipped (all ${m.buttons} actions visible)`);
    equal(m.visibleActions, m.buttons, `terminal error panel has ${m.buttons} actions, ${m.visibleActions} inside the box`);
  });
});
