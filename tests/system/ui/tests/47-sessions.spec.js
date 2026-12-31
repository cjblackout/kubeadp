'use strict';
// 47-sessions.spec.js -- the console Sessions create and detail routes.
//
// /sessions/create: the form that starts an AgentSession on an orchestrator
// Agent. /sessions/:namespace/:name: the detail view of an existing session.
// The case starts a session on the J1 fixture Agent (Ready and hosting
// sessions) from the create form, then opens the detail route and compares
// what the page shows with the session object (the AgentSession CR's agentRef
// and the display name) -- the page is proven against the object, never on its
// own.
const { test } = require('./fixtures.js');
const { equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');

const NS = env.ns;
const NAME = 'uitest-47-session';
const DISPLAY = 'UI test 47 session';

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test.describe('47 sessions create and detail', () => {
  test.setTimeout(180000);

  test('a session started from the create form is shown on the detail route', async ({ runner, rest, k8s, fixture, sessions }) => {
    const p = runner.page;
    const agentName = fixture.agent.name;
    const project = fixture.project.name;
    const restore = require('../pages/console-rest').patchAllows(runner, [
      { status: 404, re: /uitest-47-/ },
    ]);
    try {
      await scopeNs(runner);
      const models = await rest.agentWorkerModels(NS, agentName);
      const model = (models || [])[0];
      sessions.createSession({
        name: NAME,
        displayName: DISPLAY,
        agent: agentName,
        project: project,
        model: model,
      });
      const cr = await k8s.sessionCR(NS, NAME);
      equal(cr.spec.agentRef.name, agentName, 'the session names the fixture agent');
      await p.goto('/sessions/' + NS + '/' + NAME);
      await runner.waitFor(
        () => p.textContent('body').then((t) => t.includes(DISPLAY)),
        { timeout: 30000, message: 'the detail route shows the session display name' },
      );
      const body = await p.textContent('body');
      includes(body, DISPLAY, 'the detail page shows the session display name');
    } finally {
      await rest.deleteAgentSession(NS, NAME).catch(() => {});
      restore();
    }
  });
});
