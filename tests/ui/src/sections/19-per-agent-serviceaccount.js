// Per-Agent ServiceAccount model: the dashboard never sets spec.serviceAccountName.
// The operator always creates and owns a dedicated account per Agent, so the
// Agent/AgentTemplate forms, detail pages and the registry assembler must not
// offer a Service Account field any more. The Service Accounts management page
// (binding extra rights to operator-owned accounts) is unaffected.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

const STEP_TIMEOUT = 12000;

async function apiRequest(page, ctx, method, apiPath, body) {
  const url = `${ctx.baseUrl}${apiPath}`;
  const headers = {
    Authorization: `Bearer ${ctx.token}`,
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  };
  const opts = { headers, timeout: STEP_TIMEOUT };
  if (body !== undefined) opts.data = body;
  return page.request.fetch(url, { method, ...opts }).catch(() => null);
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;
  const useLiveFixtures = !ctx.fixtures;
  const agentName = 'worker-opencode';
  const tplName = useLiveFixtures ? 'stress-ui-tpl' : 'tpl-default';
  const regName = useLiveFixtures ? 'stress-ui-reg' : 'official-catalog';
  const created = [];

  if (useLiveFixtures) {
    const rTpl = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/agenttemplates/`, {
      metadata: { name: tplName },
      spec: { workspaceDir: '/workspace', engine: 'opencode' },
    });
    if (rTpl && rTpl.ok()) created.push(`/api/v1/namespaces/${ns}/agenttemplates/${tplName}`);

    const rReg = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/registries/`, {
      name: regName,
      spec: { description: 'Per-Agent ServiceAccount UI fixture' },
    });
    if (rReg && rReg.ok()) created.push(`/api/v1/namespaces/${ns}/registries/${regName}`);
  }

  try {
    async function assertNoServiceAccountField(h, route, inputId) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
      await expandAllSections(page, { timeout: STEP_TIMEOUT }).catch(() => {});
      const input = page.locator(`#${inputId}`);
      h.assert((await input.count()) === 0, `Expected no #${inputId} input on ${route}`);
      const label = page.locator('label', { hasText: /^Service Account$/ });
      h.assert((await label.count()) === 0, `Expected no "Service Account" label on ${route}`);
      const body = await page.locator('body').innerText();
      h.assert(!/serviceAccountName/i.test(body), `Expected raw field name to be gone from ${route}`);
    }

    await h.step('ui_agent_create_no_serviceaccount_field', async () => {
      await assertNoServiceAccountField(h, '/agents/create', 'agent-service-account');
    });

    await h.step('ui_agent_edit_no_serviceaccount_field', async () => {
      await assertNoServiceAccountField(h, `/agents/${ns}/${agentName}/edit`, 'agent-service-account');
    });

    await h.step('ui_template_create_no_serviceaccount_field', async () => {
      await assertNoServiceAccountField(h, '/templates/create', 'serviceAccountName');
    });

    await h.step('ui_template_edit_no_serviceaccount_field', async () => {
      await assertNoServiceAccountField(h, `/templates/${ns}/${tplName}/edit`, 'serviceAccountName');
    });

    await h.step('ui_registry_assemble_no_serviceaccount_field', async () => {
      await assertNoServiceAccountField(h, `/registries/${ns}/${regName}/assemble`, 'serviceAccountName');
    });

    await h.step('ui_detail_pages_no_serviceaccount_entry', async () => {
      for (const route of [`/agents/${ns}/${agentName}`, `/templates/${ns}/${tplName}`]) {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
        const entry = page.locator('dt', { hasText: /^Service Account$/ });
        h.assert((await entry.count()) === 0, `Expected no "Service Account" entry on ${route}`);
      }
    });
  } finally {
    for (const apiPath of created.reverse()) {
      await apiRequest(page, ctx, 'DELETE', apiPath);
    }
  }
}

module.exports = runSection;
