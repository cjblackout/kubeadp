// Teams and Projects pages: list, detail (members/topology/health), and the
// Project create/detail/edit/delete round-trip.
//
// The list pages are unified tables; in All Namespaces mode they carry a
// Namespace column. ResourceTable renders a <table> on desktop and a compact
// two-line list on mobile viewports (only one layout is in the DOM), so the
// list assertions branch on the rendered layout and check the same facts in
// both: the detail links, the Valid state, and the repository/agent counts.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_teams_list_page', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/teams`);
    await page.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const row = page.locator(`a[href$="/teams/${ns}/core-team"]`);
    await row.first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/Groups of cooperating agents\./.test(body), 'Expected teams subtitle');
    h.assert((await row.count()) > 0, 'Expected a team row linking to the team detail page');
    h.assert(/core-team/.test((await row.first().textContent()) || ''), 'Expected the team group name on the row');
    if ((await page.locator('table').count()) > 0) {
      const headers = (await page.locator('table thead th').allTextContents()).join(' ');
      h.assert(/Name/.test(headers) && /State/.test(headers) && /Members/.test(headers) && /Session Hosts/.test(headers),
        `Expected Name/State/Members/Session Hosts columns in the teams table, got: ${headers}`);
    } else {
      h.assert(/Members/.test(body) && /Healthy/.test(body),
        'Expected the members count and the health state on the mobile team row');
    }
  });

  await h.step('ui_teams_detail_members', async () => {
    await page.goto(`${ctx.baseUrl}/teams/${ns}/core-team`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^core-team$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/3 members/.test(body), 'Expected the member count subtitle');
    h.assert((await page.getByRole('heading', { name: /^Agents$/ }).count()) > 0, 'Expected the Agents table section');
    h.assert((await page.getByRole('heading', { name: /^Topology$/ }).count()) === 0, 'Topology section should be removed');
    h.assert((await page.getByRole('heading', { name: /^Sessions$/ }).count()) > 0, 'Expected the Sessions section');
    h.assert((await page.getByRole('heading', { name: /^Jobs$/ }).count()) > 0, 'Expected the Jobs section');
    // On a phone the table is a list.
    const phone = Boolean(ctx.projectName?.includes('mobile'));
    const table = page.locator(phone ? 'ul[aria-label="Agents"]' : 'table[aria-label="Agents"]');
    await table.waitFor({ state: 'visible', timeout: 10000 });
    if (!phone) {
      const headerText = (await table.locator('thead th').allTextContents()).join(' ');
      h.assert(/Name/i.test(headerText) && /Hosts/i.test(headerText) && /Status/i.test(headerText) && /Engine/i.test(headerText),
        `Expected Name/Hosts/Status/Engine columns in Agents table, got: ${headerText}`);
    }
    h.assert((await table.locator(phone ? 'li' : 'tbody tr').count()) >= 3, 'Expected at least 3 member rows in the Agents table');
    for (const member of ['orch-antigravity', 'worker-opencode', 'worker-claude']) {
      const link = table.locator(`a[href="/agents/${ns}/${member}"]`);
      h.assert((await link.count()) > 0, `Expected a link to member ${member}`);
    }
    const tableText = await table.innerText();
    h.assert(/\bSessions\b/.test(tableText) && /\bJobs\b/.test(tableText),
      'Expected what each agent hosts (Jobs, Sessions) in the Agents table');
    h.assert(/Release retro/.test(body), 'Expected the orchestrator session in the Sessions section');
    h.assert(/Dashboard tests/.test(body), 'Expected the job listed in the Jobs section');
  });

  await h.step('ui_teams_detail_health_and_jobs', async () => {
    const body = await page.locator('body').innerText();
    h.assert(/Healthy/.test(body), 'Expected the team health to be Healthy');
    h.assert(/Running jobs/i.test(body) && /Queued jobs/i.test(body), 'Expected the job stat cards');
    const rowTexts = await page.locator('table[aria-label="Agents"] tbody tr, ul[aria-label="Agents"] > li').allInnerTexts();
    const hasLiveActiveMember = rowTexts.some((t) => /\bLive\b/.test(t) && /\b1\b/.test(t));
    h.assert(hasLiveActiveMember, `Expected a Live member row with 1 active job, got rows: ${JSON.stringify(rowTexts)}`);
  });

  // The same agent must look the same on every page that names it.
  await h.step('ui_agent_facts_agree_across_pages', async () => {
    const engines = ['Antigravity', 'Claude Code', 'OpenCode'];
    const rowText = async (url, agent) => {
      await page.goto(`${ctx.baseUrl}${url}`, { waitUntil: 'domcontentloaded' });
      const row = page.locator('tbody tr, ul[aria-label="Agents"] > li', { has: page.locator(`a[href="/agents/${ns}/${agent}"]`) }).first();
      await row.waitFor({ state: 'visible', timeout: 10000 });
      return row.innerText();
    };
    for (const a of (ctx.fixtures?.agents || []).filter((x) => x.namespace === ns && ['orch-antigravity', 'worker-opencode', 'worker-claude'].includes(x.name))) {
      const want = { opencode: 'OpenCode', 'claude-code': 'Claude Code', antigravity: 'Antigravity' }[a.engine];
      const pages = [
        // The phone layout of the list has no table.
        ...(ctx.projectName?.includes('mobile') ? [] : ['/agents']),
        `/teams/${ns}/core-team`,
        ...(ctx.fixtures.projects || [])
          .filter((p) => p.namespace === ns && (p.agents || []).includes(a.name))
          .map((p) => `/projects/${ns}/${p.name}`),
      ];
      for (const url of pages) {
        // The phone layout labels the count of active jobs in the row.
        const text = (await rowText(url, a.name)).replace(/Active Jobs/g, '');
        const got = engines.filter((e) => text.includes(e));
        h.assert(got.length === 1 && got[0] === want, `${url}: ${a.name} shows engine ${got.join(', ') || 'none'}, expected ${want}`);
        if (url !== '/agents') {
          for (const [host, label] of [['jobs', /\bJobs\b/], ['sessions', /\bSessions\b/]]) {
            h.assert(label.test(text) === a.hosts.includes(host), `${url}: ${a.name} hosts differ from the agent: ${text}`);
          }
        }
      }
    }
  });

  await h.step('ui_detail_pages_fit_and_delete_is_last', async () => {
    const urls = [
      `/teams/${ns}/core-team`,
      `/projects/${ns}/default`,
      `/cronjobs/${ns}/nightly-audit#history`,
      `/agents/${ns}/worker-opencode`,
      `/agents/${ns}/worker-opencode#jobs`,
      '/roles/default/configmap-reader',
    ];
    for (const url of urls) {
      await page.goto('about:blank');
      await page.goto(`${ctx.baseUrl}${url}`, { waitUntil: 'domcontentloaded' });
      const del = page.getByRole('button', { name: 'Delete', exact: true }).first();
      await del.waitFor({ state: 'visible', timeout: 10000 });
      h.assert(await del.evaluate((el) => !el.nextElementSibling), `${url}: Delete is not the last button of its row`);
      if (!ctx.projectName?.includes('mobile')) continue;
      const cut = await page.evaluate(() =>
        [...document.querySelectorAll('main table')]
          .map((t) => t.parentElement)
          .filter((e) => e.scrollWidth > e.clientWidth + 1)
          .map((e) => e.textContent.slice(0, 80)));
      h.assert(cut.length === 0, `${url}: tables wider than the phone: ${cut.join(' | ')}`);
    }
    await page.goto(`${ctx.baseUrl}/projects/${ns}/default`, { waitUntil: 'domcontentloaded' });
    const contexts = page.locator('[aria-label="Contexts list"]');
    await contexts.waitFor({ state: 'visible', timeout: 10000 });
    h.assert(!/https?:/.test(await contexts.innerText()), 'Expected a closed context to show its name and type only');
    await contexts.getByRole('button', { name: 'Expand row' }).first().click();
    h.assert(/https?:/.test(await contexts.innerText()), 'Expected the source of a context after opening it');
  });

  await h.step('ui_session_log_and_files', async () => {
    await page.goto(`${ctx.baseUrl}/agents/${ns}/orch-antigravity#sessions`, { waitUntil: 'domcontentloaded' });
    await page.locator('button[aria-expanded="false"]').filter({ hasText: /Release retro/ }).first().click();
    await page.getByRole('button', { name: 'Log', exact: true }).click();
    const log = page.getByTestId('session-log');
    await log.getByText('Following').waitFor({ state: 'visible', timeout: 10000 });
    await log.locator('.xterm').waitFor({ state: 'visible', timeout: 10000 });
    await log.getByRole('button', { name: 'Follow', exact: true }).click();
    await log.getByText('Paused').waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Files', exact: true }).click();
    await page.getByText('src/', { exact: true }).waitFor({ state: 'visible', timeout: 10000 });
    await page.getByText('README.md', { exact: true }).first().click();
    await page.getByText('# Release retro').waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_teams_create_form', async () => {
    // Teams are computed from Agents; the dashboard has no team create form.
    await page.goto(`${ctx.baseUrl}/teams`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const createBtn = page.getByRole('button', { name: /New Team/i });
    h.assert((await createBtn.count()) === 0, 'Expected no team create form (teams are computed from Agents)');
  });

  await h.step('ui_projects_list_page', async () => {
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const defaultCard = page.locator(`a[href$="/projects/${ns}/default"]`);
    const webAppCard = page.locator(`a[href$="/projects/${ns}/web-app"]`);
    await defaultCard.first().waitFor({ state: 'visible', timeout: 10000 });
    await webAppCard.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(/Default Workspace/.test((await defaultCard.first().textContent()) || ''), 'Expected the default project display name');
    h.assert(/Web App/.test((await webAppCard.first().textContent()) || ''), 'Expected the web-app project display name');
    if ((await page.locator('table').count()) > 0) {
      const headers = (await page.locator('table thead th').allTextContents()).map((t) => t.trim());
      const idx = (label) => headers.indexOf(label);
      const rowFor = (name) => page.locator('tbody tr').filter({ has: page.locator(`a[href$="/projects/${ns}/${name}"]`) });
      const defaultCells = await rowFor('default').first().locator('td').allTextContents();
      const webAppCells = await rowFor('web-app').first().locator('td').allTextContents();
      h.assert(idx('State') >= 0 && idx('Contexts') >= 0 && idx('Agents') >= 0,
        `Expected State/Contexts/Agents columns in the projects table, got: ${headers.join(' | ')}`);
      h.assert((defaultCells[idx('State')] || '').includes('Valid'), `Expected the default project to be Valid, got: ${defaultCells.join(' | ')}`);
      h.assert((defaultCells[idx('Contexts')] || '').trim() === '1', `Expected 1 repository on the default project row, got: ${defaultCells.join(' | ')}`);
      h.assert((defaultCells[idx('Agents')] || '').trim() === '1', `Expected 1 agent on the default project row, got: ${defaultCells.join(' | ')}`);
      h.assert((webAppCells[idx('State')] || '').includes('Valid'), `Expected the web-app project to be Valid, got: ${webAppCells.join(' | ')}`);
      h.assert((webAppCells[idx('Contexts')] || '').trim() === '1', `Expected 1 repository on the web-app project row, got: ${webAppCells.join(' | ')}`);
      h.assert((webAppCells[idx('Agents')] || '').trim() === '2', `Expected 2 agents on the web-app project row, got: ${webAppCells.join(' | ')}`);
    } else {
      const defaultRow = page.locator('li').filter({ has: page.locator(`a[href$="/projects/${ns}/default"]`) });
      const webAppRow = page.locator('li').filter({ has: page.locator(`a[href$="/projects/${ns}/web-app"]`) });
      await defaultRow.first().waitFor({ state: 'visible', timeout: 10000 });
      await webAppRow.first().waitFor({ state: 'visible', timeout: 10000 });
      const defaultText = await defaultRow.first().innerText();
      const webAppText = await webAppRow.first().innerText();
      h.assert(/Valid/.test(defaultText) && /Contexts:\s*1/.test(defaultText) && /Agents:\s*1/.test(defaultText),
        `Expected the Valid state and context and agent counts on the default project row, got: ${defaultText}`);
      h.assert(/Valid/.test(webAppText) && /Contexts:\s*1/.test(webAppText) && /Agents:\s*2/.test(webAppText),
        `Expected the Valid state and context and agent counts on the web-app project row, got: ${webAppText}`);
    }
  });

  await h.step('ui_projects_create_form', async () => {
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('link', { name: 'New Project' }).click();
    await page.waitForURL(`${ctx.baseUrl}/projects/create`, { timeout: 10000 });
    await page.getByRole('heading', { name: /^New Project$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await expandAllSections(page);
    // In All Namespaces mode the create form shows a namespace select; pick
    // the stress namespace so the round-trip lands where the list looks.
    const nsSelect = page.locator('#namespace');
    await nsSelect.waitFor({ state: 'visible', timeout: 10000 });
    await nsSelect.click();
    await page.locator('[role="listbox"] [role="option"]', { hasText: ns }).first().click();
    const nameInput = page.locator('#name');
    const displayInput = page.locator('#project-displayName');
    await nameInput.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await nameInput.count()) > 0, 'Expected the project name field');
    h.assert((await displayInput.count()) > 0, 'Expected the display name field');
    h.assert((await page.getByRole('button', { name: 'Cancel' }).count()) > 0 || (await page.getByRole('link', { name: 'Cancel' }).count()) > 0, 'Expected a Cancel action');
    h.assert((await page.locator('form').getByRole('button', { name: 'Create', exact: true }).count()) > 0, 'Expected a Create button');
    await nameInput.fill('ui-demo');
    await displayInput.fill('UI Demo');
    await page.locator('form').getByRole('button', { name: 'Create', exact: true }).click();
    await page.waitForURL(`${ctx.baseUrl}/projects/${ns}/ui-demo`, { timeout: 10000 });
    await page.getByRole('heading', { name: /^UI Demo$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    const created = page.locator(`a[href$="/projects/${ns}/ui-demo"]`);
    await created.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(/UI Demo/.test((await created.first().textContent()) || ''), 'Expected the created project to appear in the list');
  });

  await h.step('ui_projects_detail_page', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Web App$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await page.getByRole('link', { name: 'Projects', exact: true }).count()) > 0, 'Expected Projects breadcrumb link');
    h.assert((await page.getByRole('button', { name: 'Delete', exact: true }).count()) > 0, 'Expected Delete');
    h.assert((await page.getByRole('link', { name: 'Edit', exact: true }).count()) > 0, 'Expected an Edit link to the unified edit page');
    h.assert((await page.getByRole('button', { name: 'Settings' }).count()) === 0, 'Expected no separate Settings tab (one edit page)');
  });

  await h.step('ui_projects_edit_form', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app/edit`, { waitUntil: 'domcontentloaded' });
    await expandAllSections(page);
    const displayName = page.locator('#project-displayName');
    await displayName.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await displayName.inputValue()) === 'Web App', 'Expected the display name to be pre-filled');
    await displayName.fill('Web App Updated');
    await page.getByRole('button', { name: 'Save Changes' }).click();
    await page.getByRole('heading', { name: /^Web App Updated$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_projects_delete_confirm', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /Web App/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    // Deleting a project asks for confirmation; confirm inside the dialog.
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.waitForURL(`${ctx.baseUrl}/projects`, { timeout: 10000 });
    const webAppLink = page.locator(`a[href$="/projects/${ns}/web-app"]`);
    h.assert((await webAppLink.count()) === 0, 'Expected the deleted project to be gone from the list');
  });
}

module.exports = runSection;
