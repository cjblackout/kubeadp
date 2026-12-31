'use strict';

// Journey 46: an AgentTemplate is created through the console and its detail
// page matches the object. The create form visits /templates/create and the
// detail visits /templates/:namespace/:name; the page is compared to the
// template the API returns (its engine), never to the page alone.

const { test } = require('./fixtures.js');
const { equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { TemplatesPage } = require('../pages/templates.page');

const NS = env.ns;

const TPL = 'uitest-46-tpl';
const TPL_ENGINE = 'opencode';

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test.describe('46: an AgentTemplate through the console', () => {
  test.setTimeout(180000);
  test('an AgentTemplate is created and its detail matches the object', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-46-/ }]);
    const tpl = new TemplatesPage(runner, p, NS);
    try {
      await scopeNs(runner);
      await tpl.openCreate();
      await tpl.fillName(TPL);
      await tpl.chooseNamespace(NS);
      await tpl.chooseEngine(TPL_ENGINE);
      await tpl.submit('Create');
      await runner.toastText(/created/i);
      await tpl.openList();
      await tpl.waitForRow(TPL);
      await tpl.openDetail(TPL);
      const t = await consoleRest.template(NS, TPL);
      equal(t.status, 200, 'detail: the template exists in the API');
      equal(t.data.engine, TPL_ENGINE, 'detail: the engine matches the object');
      const body = await p.textContent('body');
      includes(body, TPL, 'detail: the template name is shown');
      includes(body, TPL_ENGINE, 'detail: the engine is shown');
    } finally {
      await tpl.deleteTemplate(TPL).catch(() => {});
      restore();
    }
  });
});
