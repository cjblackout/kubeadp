// Lists: selection with one Actions menu, state dot of a session, labels of the
// row values, suspend beside delete, and namespaces the caller may not read.
const { gotoAndWaitReady } = require('../lib');

const LISTS = [
  { route: '/jobs', noun: 'job', title: 'Jobs', actions: ['Stop Selected', 'Delete Selected'] },
  { route: '/sessions', noun: 'session', title: 'Sessions', actions: ['Start Selected', 'Stop Selected', 'Restart Selected', 'Delete Selected'] },
  { route: '/projects', noun: 'project', title: 'Projects', actions: ['Delete Selected'] },
  { route: '/teams', noun: 'team', title: 'Teams', actions: ['Delete Selected'] },
];

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const phone = (page.viewportSize()?.width ?? 1440) < 640;

  const deletes = [];
  page.on('request', (req) => {
    if (req.method() === 'DELETE') deletes.push(req.url());
  });

  for (const list of LISTS) {
    await h.step(`ui_list_selection_${list.noun}`, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${list.route}`);
      const rows = page.locator(`table[aria-label="${list.title}"], ul[aria-label="${list.title}"]`).first();
      await rows.waitFor({ state: 'visible', timeout: 10000 });
      h.assert((await rows.getByRole('checkbox').count()) === 0, 'Expected no checkboxes before Select');

      await page.getByRole('button', { name: 'Select', exact: true }).click();
      const actions = page.getByRole('button', { name: 'Actions', exact: true });
      h.assert(await actions.isDisabled(), 'Expected Actions disabled while nothing is selected');

      // The input is visually hidden: its label takes the click.
      await rows.getByRole('checkbox', { name: new RegExp(`^Select ${list.noun} `) }).first().check({ force: true });
      await page.getByText(`1 ${list.noun} selected`).waitFor({ state: 'visible', timeout: 10000 });
      await actions.click();
      const items = (await page.getByRole('menuitem').allInnerTexts()).map((s) => s.trim());
      h.assert(JSON.stringify(items) === JSON.stringify(list.actions), `Expected ${list.actions.join(', ')}, got ${items.join(', ')}`);

      const before = deletes.length;
      await page.getByRole('menuitem', { name: 'Delete Selected' }).click();
      const dialog = page.getByRole('alertdialog');
      await dialog.waitFor({ state: 'visible', timeout: 10000 });
      h.assert(/Delete 1 /.test(await dialog.innerText()), 'Expected the dialog to say how many objects are deleted');
      await dialog.getByRole('button', { name: 'Cancel' }).click();
      await dialog.waitFor({ state: 'hidden', timeout: 10000 });
      h.assert(deletes.length === before, 'Expected no delete request after Cancel');

      await page.getByRole('button', { name: 'End Selection', exact: true }).click();
      h.assert((await rows.getByRole('checkbox').count()) === 0, 'Expected no checkboxes after End Selection');
    });
  }

  await h.step('ui_session_state_is_a_dot', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions`);
    const dot = page.getByRole('img', { name: 'Running', exact: true }).first();
    await dot.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await dot.getAttribute('title')) === 'Running', 'Expected the state as the tooltip of the dot');
    h.assert((await page.getByRole('columnheader', { name: 'State' }).count()) === 0, 'Expected no State column');
    const [dotBox, nameBox] = [await dot.boundingBox(), await page.getByRole('link', { name: 'Release retro' }).first().boundingBox()];
    h.assert(dotBox && nameBox && dotBox.x + dotBox.width <= nameBox.x, 'Expected the dot left of the name');
  });

  await h.step('ui_suspend_beside_delete', async () => {
    for (const route of ['/agents', '/cronjobs']) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
      const suspend = page.getByRole('button', { name: /^(Suspend|Resume) / }).first();
      await suspend.waitFor({ state: 'visible', timeout: 10000 });
      const next = await suspend.evaluate((el) => el.nextElementSibling?.getAttribute('aria-label') || '');
      h.assert(/^Delete /.test(next), `${route}: expected Delete directly right of Suspend, got "${next}"`);
    }
  });

  await h.step('ui_list_row_values_are_labelled', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    const row = page.locator(phone ? 'ul[aria-label="Agents"] > li' : 'table[aria-label="Agents"] > tbody > tr').first();
    await row.waitFor({ state: 'visible', timeout: 10000 });
    for (const label of ['engine', 'hosts', 'jobs', 'sessions', 'age']) {
      h.assert((await row.getByTestId(`fact-${label}`).count()) === 1, `Expected one labelled value for ${label}`);
    }
  });
}

module.exports = runSection;
