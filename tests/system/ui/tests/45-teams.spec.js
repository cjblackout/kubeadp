'use strict';

const { test } = require('./fixtures.js');
const { equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { TeamsPage } = require('../pages/teams.page');

const NS = env.ns;
const TEAM = 'uitest-45-team';
const DISPLAY = '45 Team Display';
const DESC = 'j45 team description';

// Scope the console to the test namespace so the create form renders without a
// namespace field (the team lands in NS).
async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test.describe('45 teams: create a Team and read it back from the object', () => {
  test.setTimeout(180000);

  test('the create form makes a Team and its detail matches the object',
    async ({ runner }) => {
      const p = runner.page;
      const restore = patchAllows(runner, [{ status: 404, re: /uitest-45-/ }]);
      const team = new TeamsPage(runner, p, NS);
      try {
        await scopeNs(runner);
        await team.openCreate();
        await team.fillName(TEAM);
        await team.fillDisplayName(DISPLAY);
        await team.fillDescription(DESC);
        await team.submit('Create');
        await runner.toastText(/created/i);
        await team.openList();
        await team.waitForRow(TEAM);
        await team.openDetail(TEAM);
        // The detail page must show the object the console created.
        const t = await consoleRest.team(NS, TEAM);
        equal(t.status, 200, 'the Team the form created exists');
        equal(t.data.displayName, DISPLAY, 'the detail carries the display name the form set');
        const body = await p.textContent('body');
        includes(body, DISPLAY, 'the detail page shows the display name');
        includes(body, TEAM, 'the detail page shows the team name');
      } finally {
        await team.deleteTeam(TEAM).catch(() => {});
        restore();
      }
    });
});
