// Agent and AgentTemplate Storage section, Projects field, and Maximum Update Delay label.
const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const projectLabel = (ctx.projectName || 'desktop').replace(/[^a-z0-9]+/gi, '_');

  await h.step(`ui_storage_agent_create_${projectLabel}`, async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    await expandAllSections(page);

    // Projects field uses the form-field empty text, not "All".
    const projectsBtn = page.locator('#agent-projects');
    await projectsBtn.waitFor({ state: 'visible', timeout: 10000 });
    const projectsText = (await projectsBtn.innerText()).trim();
    h.assert(
      projectsText.includes('Select project...') && !projectsText.includes('All'),
      `Expected #agent-projects empty text to be "Select project...", got "${projectsText}"`,
    );

    // Two blocks: Sessions and Workspace.
    await page.locator('#storage-sessions-size').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-sessions-deletion-policy').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-sessions-class').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-workspace-size').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-workspace-deletion-policy').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-workspace-class').waitFor({ state: 'visible', timeout: 10000 });

    // Maximum Update Delay label replaces Longest Wait Before an Update.
    const updateLabel = await page.locator('label[for="agent-update-max-wait"]').innerText();
    h.assert(
      updateLabel.includes('Maximum Update Delay'),
      `Expected Maximum Update Delay label, got "${updateLabel}"`,
    );
    const placeholder = await page.locator('#agent-update-max-wait').getAttribute('placeholder');
    h.assert(placeholder === '60m', `Expected placeholder "60m", got "${placeholder}"`);
  });

  await h.step(`ui_storage_agent_template_create_${projectLabel}`, async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/templates/create`);
    await expandAllSections(page);

    await page.locator('#storage-sessions-size').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-sessions-deletion-policy').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-workspace-size').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#storage-workspace-deletion-policy').waitFor({ state: 'visible', timeout: 10000 });

    const updateLabel = await page.locator('label[for="updateMaxWait"]').innerText();
    h.assert(
      updateLabel.includes('Maximum Update Delay'),
      `Expected Maximum Update Delay label on template form, got "${updateLabel}"`,
    );
  });
}

module.exports = { runSection };
