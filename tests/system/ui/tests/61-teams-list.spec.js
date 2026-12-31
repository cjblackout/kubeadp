'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const TEAM = 'uitest-61-team';
const DISPLAY = 'Uitest 61';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

// Port of ui/src/utils/teamHealth.ts.
function teamHealth(t) {
  const members = t.members || [];
  if (members.length === 0) return 'Incomplete';
  const notReady = members.filter((m) => !m.ready).length;
  const invalid = (t.conditions || []).some((c) => (c.type === 'Valid' || c.type === 'TeamValid') && c.status === 'False');
  if (t.status) return t.status;
  if (notReady > 0) return 'Unavailable';
  return !invalid && t.valid ? 'Healthy' : 'Incomplete';
}

// Port of the console's team policy label.
function teamPolicyLabel(t) {
  const a2a = t.spec && t.spec.a2a;
  if (a2a === undefined || a2a === null) return 'Default';
  if (a2a.enabled === false) return 'Disabled';
  return 'Enabled';
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the teams list shows the team the API reports, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-61-/ }]);
  try {
    // 1. Create the case's own team through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/teams', { name: TEAM, displayName: DISPLAY, description: 'team 61 desc' });
    if (cr.status !== 200 && cr.status !== 201) fail('the team create was refused (status ' + cr.status + ': ' + String(cr.data) + ')');
    let t = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      if (ok200(g) && g.data) { t = g.data; break; }
      await p.waitForTimeout(2000);
    }
    if (!t) fail('the team was not readable after creation');
    equal(t.group, TEAM, 'the API returns the team under its group');

    // 2. Open the page and find the row of the created team.
    await runner.goto('/teams');
    const heading = p.locator('h2', { hasText: 'Teams' }).first();
    for (let i = 0; i < 15; i++) {
      if (await heading.count() > 0) break;
      await p.waitForTimeout(1000);
    }
    if (await heading.count() === 0) fail('the teams page did not show its heading');
    const filter = p.locator('input[placeholder="Filter teams by name or namespace"]');
    if (await filter.count() > 0) await filter.fill(TEAM);
    const row = p.locator('table[aria-label="Teams"] tbody tr').filter({ has: p.locator('a[href="/teams/' + NS + '/' + TEAM + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the created team row is not shown on the teams page');

    // 3. Every column of the row against the API answer.
    const head = await p.locator('table[aria-label="Teams"] thead th').allInnerTexts();
    const idx = {};
    head.forEach((h, i) => { idx[h.trim()] = i; });
    ['Name', 'State', 'Members', 'Session Hosts', 'Policy', 'Age'].forEach((col) => {
      if (idx[col] === undefined) fail('the teams table has no ' + col + ' column');
    });
    const cells = await row.first().locator('td').allInnerTexts();
    equal(cells[idx['Name']].trim(), DISPLAY, 'the Name cell shows the display name from the API');
    equal(cells[idx['State']].trim(), teamHealth(t), 'the State cell matches the health computed from the API');
    equal(cells[idx['Members']].trim(), String((t.members || []).length), 'the Members cell counts the API members');
    equal(cells[idx['Session Hosts']].trim(), String((t.members || []).filter((m) => (m.hosts || []).indexOf('sessions') >= 0).length), 'the Session Hosts cell counts the API session hosts');
    equal(cells[idx['Policy']].trim(), teamPolicyLabel(t), 'the Policy cell matches the API a2a setting');
    match(cells[idx['Age']], /\S/, 'the Age cell is filled');

    // 4. Delete through the row button; the dialog names the team; the API then 404s.
    const del = row.first().locator('button[title="Delete ' + TEAM + '"]');
    if (await del.count() === 0) fail('the team row offers no delete button');
    await del.first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
    if (await dlg.count() === 0) fail('the team delete dialog did not appear');
    const dt = (await dlg.innerText()).replace(/\s+/g, ' ');
    includes(dt, 'Are you sure you want to delete team "' + TEAM + '"?', 'the delete dialog names the team');
    includes(dt, 'This action cannot be undone.', 'the delete dialog warns it is final');
    await dlg.locator('button', { hasText: 'Delete' }).last().click();
    let gone = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      if (g.status === 404) { gone = g; break; }
      await p.waitForTimeout(2000);
    }
    if (!gone) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      equal(g.status, 404, 'the team is gone from the API after the delete');
    }
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/teams/' + TEAM);
    restore();
  }
});
