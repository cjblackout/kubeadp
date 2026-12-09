'use strict';

// Defect case (UI-9): a quota refresh that yields no data. Refreshing the
// provider quota must return the fresh snapshots (with the five_hour/weekly
// windows) so the quota panel keeps showing the usage bars; a refresh that
// returns no snapshots drops them and leaves the user blind to their quota.
// The fixture's `quotaRefresh` is the ground truth for the post-refresh quota
// (identical five_hour window to agentQuota).

const { test } = require('./fixtures.js');
const { equal, fail, includes } = require('../lib/assert');

test.describe('quota refresh without data (J6-08)', () => {
  test('refreshing the provider quota keeps the five_hour usage on API and Quota tab', async ({
    fixture: fx,
    rest,
    agentDetail,
  }) => {
    const want = fx.quotaRefresh || fx.agentQuota;
    if (!want || !want.snapshots || !want.snapshots.length) {
      fail('fixture has no quotaRefresh snapshots to verify (UI-9 pre-condition missing)');
    }
    const win = want.snapshots[0].windows.find((w) => w.name === 'five_hour') || want.snapshots[0].windows[0];
    const ns = fx.namespace;
    const agent = fx.agent.name;

    // ---- API: the refresh response must carry the five_hour window -----------
    const apiRefresh = await rest.refreshAgentQuota(ns, agent);
    if (!apiRefresh || !Array.isArray(apiRefresh.snapshots) || !apiRefresh.snapshots.length) {
      fail('API quota refresh returned no snapshots (user is blind to their quota after refresh)');
    }
    const apiSnap = apiRefresh.snapshots[0];
    const apiWindows = (apiSnap.windows || []).map((w) => w.name);
    includes(apiWindows.join(','), win.name, 'API refresh windows include the five_hour window');
    equal(apiSnap.engine, want.snapshots[0].engine, 'API refresh snapshot engine vs fixture');

    // ---- dashboard: after clicking Refresh the Quota tab keeps the bars -------
    await agentDetail.open('quota');
    const after = await agentDetail.quotaRefreshState();
    const liveQuota = await rest.getAgentQuota(ns, agent);
    const liveWin = (liveQuota && liveQuota.snapshots && liveQuota.snapshots[0] && liveQuota.snapshots[0].windows
      ? liveQuota.snapshots[0].windows.find((w) => w.name === 'five_hour') || liveQuota.snapshots[0].windows[0]
      : null) || win;
    if (!after.hasSnapshot) {
      fail('Quota tab lost its snapshot after refresh (usage bars dropped)');
    }
    equal(after.windowName, win.name, 'post-refresh quota window name (dashboard vs fixture)');
    equal(after.used, Math.round(liveWin.used_percent), 'post-refresh five_hour used% (dashboard vs REST)');
    equal(after.remaining, Math.round(liveWin.remaining_percent), 'post-refresh five_hour remaining% (dashboard vs REST)');
  });
});
