'use strict';

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { fillControl, submitForm } = require('../pages/console-form');

const NS = env.ns;
const AGENT = env.agentName;
const SESS = 'uitest-60-sess';
const DISPLAY = 'S60';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the session edit form prefills from the API, round-trips the display name, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-60-/ }]);
  try {
    // 1. Create the case's own session through the API.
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
    const body = { name: SESS, displayName: DISPLAY, agentName: AGENT, model: String(models[0].id) };
    if (proj) body.project = proj;
    const cr = await consoleRest.post('/namespaces/' + NS + '/agentsessions', body);
    if (cr.status !== 200 && cr.status !== 201) fail('the session create was refused (status ' + cr.status + ': ' + String(cr.data) + ')');
    let s = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (ok200(g) && g.data) { s = g.data; break; }
      await p.waitForTimeout(2000);
    }
    if (!s) fail('the session was not readable after creation');

    // 2. Open the edit page: the heading names the session, the API values are prefilled, the identity is locked.
    await runner.goto('/sessions/' + NS + '/' + SESS + '/edit');
    let heading = null;
    for (let i = 0; i < 20; i++) {
      const texts = await p.locator('main h1, main h2, main h3').allInnerTexts();
      heading = texts.map((t) => t.trim()).find((t) => t.indexOf('Edit') === 0) || null;
      if (heading) break;
      await p.waitForTimeout(1000);
    }
    if (!heading) fail('the session edit page did not show a form heading');
    equal(heading, 'Edit ' + (s.displayName || s.name), 'the edit heading names the session from the API');
    const dn = p.locator('#session-display-name');
    for (let i = 0; i < 15; i++) {
      if (await dn.count() > 0 && (await dn.inputValue().catch(() => '')) === (s.displayName || '')) break;
      await p.waitForTimeout(1000);
    }
    if (await dn.count() === 0) fail('the session edit form did not show a display name field');
    equal(await dn.inputValue(), s.displayName || '', 'the display name is prefilled from the API');
    equal(await p.locator('#session-agent').isDisabled().catch(() => false), true, 'the agent is locked in the edit form');
    equal(await p.locator('#project').isDisabled().catch(() => false), true, 'the project is locked in the edit form');

    // 3. Change the display name; the saved value reaches the API.
    await fillControl(p, 'session-display-name', DISPLAY + ' edited', 'the session display name');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (ok200(g) && g.data && g.data.displayName === DISPLAY + ' edited') break;
      await p.waitForTimeout(3000);
    }
    const g2 = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
    equal(g2.data && g2.data.displayName, DISPLAY + ' edited', 'the saved display name reaches the API');

    // 4. Re-open the form, restore the original value, and verify the API again.
    await runner.goto('/sessions/' + NS + '/' + SESS + '/edit');
    for (let i = 0; i < 15; i++) {
      if (await dn.count() > 0 && (await dn.inputValue().catch(() => '')) === DISPLAY + ' edited') break;
      await p.waitForTimeout(1000);
    }
    await fillControl(p, 'session-display-name', DISPLAY, 'the session display name');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (ok200(g) && g.data && g.data.displayName === DISPLAY) break;
      await p.waitForTimeout(3000);
    }
    const g3 = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
    equal(g3.data && g3.data.displayName, DISPLAY, 'the restored display name reaches the API');

    // 5. Delete the session from the list; the API then 404s.
    await runner.goto('/sessions');
    const row = p.locator('table[aria-label="Sessions"] tbody tr').filter({ has: p.locator('a[href*="session=' + SESS + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the session row is not shown for the delete step');
    await row.first().locator('button[title="Delete ' + SESS + '"]').first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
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
