'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { fillControl, submitForm } = require('../pages/console-form');

const NS = env.ns;
const TEAM = 'uitest-62-team';
const DISPLAY = 'Uitest 62';
const DESC = 'original 62 desc';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the team edit form prefills from the API, round-trips the display name, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-62-/ }]);
  try {
    // 1. Create the case's own team through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/teams', { name: TEAM, displayName: DISPLAY, description: DESC });
    if (cr.status !== 200 && cr.status !== 201) fail('the team create was refused (status ' + cr.status + ': ' + String(cr.data) + ')');
    let t = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      if (ok200(g) && g.data) { t = g.data; break; }
      await p.waitForTimeout(2000);
    }
    if (!t) fail('the team was not readable after creation');

    // 2. Open the edit page: the heading names the team, the API values are prefilled, the name is locked.
    await runner.goto('/teams/' + NS + '/' + TEAM + '/edit');
    let heading = null;
    for (let i = 0; i < 20; i++) {
      const texts = await p.locator('main h1, main h2, main h3').allInnerTexts();
      heading = texts.map((x) => x.trim()).find((x) => x.indexOf('Edit') === 0) || null;
      if (heading) break;
      await p.waitForTimeout(1000);
    }
    if (!heading) fail('the team edit page did not show a form heading');
    equal(heading, 'Edit ' + TEAM, 'the edit heading names the team');
    const name = p.locator('#name');
    for (let i = 0; i < 15; i++) {
      if (await name.count() > 0 && (await name.inputValue().catch(() => '')) === TEAM) break;
      await p.waitForTimeout(1000);
    }
    if (await name.count() === 0) fail('the team edit form did not show a name field');
    equal(await name.inputValue(), TEAM, 'the team name is prefilled');
    equal(await name.isDisabled(), true, 'the team name is locked in the edit form');
    const dn = p.locator('#team-displayName');
    for (let i = 0; i < 15; i++) {
      if (await dn.count() > 0 && (await dn.inputValue().catch(() => '')) === (t.displayName || '')) break;
      await p.waitForTimeout(1000);
    }
    if (await dn.count() === 0) fail('the team edit form did not show a display name field');
    equal(await dn.inputValue(), t.displayName || '', 'the display name is prefilled from the API');
    equal(await p.locator('#team-description').inputValue().catch(() => ''), t.description || '', 'the description is prefilled from the API');

    // 3. Change the display name; the saved value reaches the API.
    await fillControl(p, 'team-displayName', DISPLAY + ' edited', 'the team display name');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      if (ok200(g) && g.data && g.data.displayName === DISPLAY + ' edited') break;
      await p.waitForTimeout(3000);
    }
    const g2 = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
    equal(g2.data && g2.data.displayName, DISPLAY + ' edited', 'the saved display name reaches the API');

    // 4. Re-open the form, restore the original value, and verify the API again.
    await runner.goto('/teams/' + NS + '/' + TEAM + '/edit');
    for (let i = 0; i < 15; i++) {
      if (await dn.count() > 0 && (await dn.inputValue().catch(() => '')) === DISPLAY + ' edited') break;
      await p.waitForTimeout(1000);
    }
    await fillControl(p, 'team-displayName', DISPLAY, 'the team display name');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
      if (ok200(g) && g.data && g.data.displayName === DISPLAY) break;
      await p.waitForTimeout(3000);
    }
    const g3 = await consoleRest.get('/namespaces/' + NS + '/teams/' + TEAM);
    equal(g3.data && g3.data.displayName, DISPLAY, 'the restored display name reaches the API');

    // 5. Delete the team from the list; the API then 404s.
    await runner.goto('/teams');
    const row = p.locator('table[aria-label="Teams"] tbody tr').filter({ has: p.locator('a[href="/teams/' + NS + '/' + TEAM + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the team row is not shown for the delete step');
    await row.first().locator('button[title="Delete ' + TEAM + '"]').first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
    if (await dlg.count() === 0) fail('the team delete dialog did not appear');
    includes((await dlg.innerText()).replace(/\s+/g, ' '), 'This action cannot be undone.', 'the delete dialog warns it is final');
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
