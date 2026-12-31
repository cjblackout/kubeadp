'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env, engineDisplayName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const AGENT = env.agentName;
const SESS = 'uitest-59-sess';
const DISPLAY = 'S59';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the sessions list shows the session the API reports, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-59-/ }]);
  try {
    // 1. Create the case's own session through the API on the fixture agent.
    const ag = await consoleRest.get('/namespaces/' + NS + '/agents/' + AGENT);
    if (!ok200(ag)) fail('the agent read for the session case was refused (status ' + ag.status + ')');
    const proj = ag.data && ag.data.projects && ag.data.projects[0] && ag.data.projects[0].name;
    let models = null;
    for (let i = 0; i < 15; i++) {
      const m = await consoleRest.get('/namespaces/' + NS + '/agents/' + AGENT + '/worker/models');
      const list = ok200(m) && m.data ? (Array.isArray(m.data) ? m.data : m.data.models) : null;
      if (list && list.length > 0) { models = list; break; }
      await p.waitForTimeout(4000);
    }
    if (!models) fail('no models were offered for ' + AGENT + ' within 60s');
    const model = String(models[0].id);
    const body = { name: SESS, displayName: DISPLAY, agentName: AGENT, model };
    if (proj) body.project = proj;
    const cr = await consoleRest.post('/namespaces/' + NS + '/agentsessions', body);
    if (cr.status !== 200 && cr.status !== 201) fail('the session create was refused (status ' + cr.status + ': ' + String(cr.data) + ')');

    // 2. The controller brings the session up; poll until its phase is stable.
    let s = null;
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (ok200(g) && g.data) s = g.data;
      if (s && s.phase === 'Running') break;
      await p.waitForTimeout(6000);
    }
    if (!s) fail('the session was not readable after creation');
    if (s.phase !== 'Running') fail('the session did not reach Running within 120s (last phase: ' + String(s.phase) + ')');

    // 3. Open the page and find the row of the created session.
    await runner.goto('/sessions');
    const heading = p.locator('h2', { hasText: 'Sessions' }).first();
    for (let i = 0; i < 15; i++) {
      if (await heading.count() > 0) break;
      await p.waitForTimeout(1000);
    }
    if (await heading.count() === 0) fail('the sessions page did not show its heading');
    const filter = p.locator('input[placeholder="Filter sessions by name"]');
    if (await filter.count() > 0) await filter.fill(SESS);
    const row = p.locator('table[aria-label="Sessions"] tbody tr').filter({ has: p.locator('a[href*="session=' + SESS + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the created session row is not shown on the sessions page');

    // 4. Every column of the row against the API answer.
    const head = await p.locator('table[aria-label="Sessions"] thead th').allInnerTexts();
    const idx = {};
    head.forEach((h, i) => { idx[h.trim()] = i; });
    ['Name', 'State', 'Project', 'Engine', 'Agent', 'Age'].forEach((col) => {
      if (idx[col] === undefined) fail('the sessions table has no ' + col + ' column');
    });
    const cells = await row.first().locator('td').allInnerTexts();
    equal(cells[idx['Name']].trim(), DISPLAY, 'the Name cell shows the display name from the API');
    equal(cells[idx['State']].trim(), 'Running', 'the State cell matches the phase the API reports');
    equal(cells[idx['Project']].trim(), proj || '—', 'the Project cell matches the API');
    includes(cells[idx['Engine']], engineDisplayName(s.engine || 'opencode'), 'the Engine cell names the engine from the API');
    includes(cells[idx['Engine']], model, 'the Engine cell names the model from the API');
    equal(cells[idx['Agent']].trim(), AGENT, 'the Agent cell names the agent from the API');
    match(cells[idx['Age']], /\S/, 'the Age cell is filled');

    // 5. Delete through the row button; the dialog names the effect; the API then 404s.
    const del = row.first().locator('button[title="Delete ' + SESS + '"]');
    if (await del.count() === 0) fail('the session row offers no delete button');
    await del.first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
    if (await dlg.count() === 0) fail('the session delete dialog did not appear');
    const dt = (await dlg.innerText()).replace(/\s+/g, ' ');
    includes(dt, 'The folder of the session is deleted', 'the delete dialog names the folder effect');
    includes(dt, DISPLAY, 'the delete dialog names the session');
    await dlg.locator('button', { hasText: 'Delete' }).last().click();
    let gone = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (g.status === 404) { gone = g; break; }
      await p.waitForTimeout(2000);
    }
    if (!gone) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      equal(g.status, 404, 'the session is gone from the API after the delete');
    }
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/agentsessions/' + SESS);
    restore();
  }
});
