'use strict';

// J4 dashboard journey: capacity and queueing. Two surfaces are covered.
//  (1) Queueing — the dashboard's stat cards (Total/Running/Queued/Completed/
//      Failed) must match the job-phase counts computed from the REST /jobs list.
//  (2) Capacity — the agent's provider quota (enforcement mode + the five_hour
//      window usage) shown on the agent-detail Quota tab must match the fixture
//      manifest.
//
//   stat cards  -> Total/Running/Queued/Completed/Failed equal REST phase counts
//   agent quota -> enforcement + five_hour used%/remaining% equal the fixture

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

test.describe('J4 dashboard — capacity & queueing', () => {
  test('dashboard stat cards match job phases and the agent quota matches the fixture', async ({
    fixture: fx,
    rest,
    dashboard,
    agentDetail,
  }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;

    // ================= queueing: dashboard stat cards vs REST phase counts =================
    {
      await dashboard.open();
      const cards = await dashboard.statCards();
      const list = await rest.listJobs();
      const jobs = list.jobs || [];
      const count = (phase) => jobs.filter((j) => j.phase === phase).length;
      const expected = {
        Total: jobs.length,
        Running: count('Running'),
        Queued: count('Queued'),
        Completed: count('Completed'),
        Failed: count('Failed'),
      };
      for (const label of ['Total', 'Running', 'Queued', 'Completed', 'Failed']) {
        if (cards[label] === null) fail(`dashboard stat card "${label}" did not render a numeric value`);
        equal(cards[label], expected[label], `stat card "${label}" (dashboard vs REST phase count)`);
      }
    }

    // ================= capacity: agent provider quota vs fixture =================
    {
      const want = fx.agentQuota;
      if (!want || !want.snapshots || !want.snapshots.length || !want.snapshots[0].windows.length) {
        fail('fixture manifest has no agentQuota snapshot to verify (J4 pre-condition missing)');
      }
      const win = want.snapshots[0].windows[0];
      await agentDetail.open('quota');
      const q = await agentDetail.quotaState();
      const liveQuota = await rest.getAgentQuota(ns, fx.agent.name);
      const liveWin = (liveQuota && liveQuota.snapshots && liveQuota.snapshots[0] && liveQuota.snapshots[0].windows
        ? liveQuota.snapshots[0].windows.find((w) => w.name === 'five_hour') || liveQuota.snapshots[0].windows[0]
        : null) || win;
      if (!q.enforcement) fail('agent quota panel did not render an enforcement badge');
      equal(q.enforcement, want.enforcement, 'agent quota enforcement (dashboard vs fixture)');
      if (!q.hasSnapshot) fail('agent quota panel shows no provider quota snapshot bar');
      equal(q.windowName, win.name, 'agent quota window name (dashboard vs fixture)');
      equal(q.used, Math.round(liveWin.used_percent), 'agent quota five_hour used% (dashboard vs REST)');
      equal(q.remaining, Math.round(liveWin.remaining_percent), 'agent quota five_hour remaining% (dashboard vs REST)');
    }
  });
});
