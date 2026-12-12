'use strict';

// D5 defect journey — UI defect 3: a login flow started without a link.
//
// Every engine has a native login (KA-123), so starting an OAuth/device flow
// must hand the user something to act on: an authorization link (and/or a
// verification code) plus the engine's instructions. The Auth tab shows these
// right after "Start OAuth Flow". The J6-03 system case asserts the auth/start
// endpoint; here the dashboard's post-start panel is compared against the
// fixture manifest and the REST endpoint — the defect is a start that produces
// neither a link nor a code.
//
//   auth-link-dashboard -> after Start OAuth Flow the panel shows a link and/or
//                          a code plus the engine instructions (fixture)
//   auth-link-rest      -> the REST auth/start response carries oauth_url/code,
//                          as the fixture requires
//   auth-status         -> the auth/status endpoint says unauthenticated

const { test } = require('./fixtures.js');
const { equal, fail, match } = require('../lib/assert');
const { engineDisplayName } = require('../lib/env');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('D5 agent detail — login flow link', () => {
  test('starting the login flow yields a link and instructions for the user', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const ns = fx.namespace;
    const agent = fx.authAgent || fx.agent.name;
    const agentDetail = new AgentDetailPage(runner, runner.page, ns, agent);
    const wantAuth = fx.auth;
    if (!wantAuth) fail('fixture manifest has no auth manifest (D5 pre-condition missing)');

    try {
      // ================= REST auth/status =================
    const status = await rest.agentWorkerAuthStatus(ns, agent);
    if (status.authenticated) {
      fail(`REST auth/status reports authenticated=true; the fresh agent must be unauthenticated so the flow can run`);
    }

    // ================= REST auth/start =================
    if (wantAuth.engine === 'opencode') {
      let errStatus = 0;
      try {
        await rest.startAgentWorkerAuth(ns, agent, {});
        fail(`REST auth/start for opencode should fail with 501 unsupported`);
      } catch (e) {
        errStatus = e.status || 0;
      }
      equal(errStatus, 501, `opencode auth/start returns 501 unsupported`);
      return;
    }
    const start = await rest.startAgentWorkerAuth(ns, agent, {});
    const hasLink = !!(start.oauth_url || start.url);
    const hasCode = !!start.code;
    if (!hasLink && !hasCode) {
      fail(`REST auth/start returned neither oauth_url nor code — user has nothing to act on`);
    }
    if (hasLink) {
      const link = start.oauth_url || start.url;
      equal(typeof link, 'string', `auth/start link type (REST vs expectation)`);
      match(link, /^http/, `auth/start link is a real URL (REST vs expectation)`);
    }
    if (wantAuth.oauth_url) {
      equal(start.oauth_url || start.url, wantAuth.oauth_url, `auth/start link (REST vs fixture)`);
    }
    if (wantAuth.code) {
      equal(start.code, wantAuth.code, `auth/start code (REST vs fixture)`);
    }

    // Cancel the REST-started flow so the dashboard's Start OAuth Flow does not hit auth_in_progress.
    await rest.cancelAgentWorkerAuth(ns, agent).catch(() => {});

    // ================= dashboard Auth tab =================
    await agentDetail.open('auth');
    const state = await agentDetail.authState();
    if (!state.hadStart) fail('Auth tab has no "Start OAuth Flow" button — the interactive flow is missing');
    const dashLink = state.url;
    const dashCode = state.code;
    if (!dashLink && !dashCode) {
      fail('after Start OAuth Flow the panel shows neither a link nor a code — the login flow started without anything to act on');
    }
    if (dashLink) {
      equal(dashLink, wantAuth.oauth_url, `auth/start link (dashboard vs fixture)`);
    }
    if (dashCode) {
      equal(dashCode, wantAuth.code, `auth/start code (dashboard vs fixture)`);
    }
    if (wantAuth.prompt) {
      if (state.prompt === null) fail('after Start OAuth Flow the panel shows no instructions text');
      equal(state.prompt.replace(/\s+/g, ' ').trim(), wantAuth.prompt.replace(/\s+/g, ' ').trim(), `auth/start instructions (dashboard vs fixture)`);
    }
    if (state.engine) {
      equal(state.engine, engineDisplayName(wantAuth.engine), `auth/start engine (dashboard vs fixture)`);
    }

    // sub-check: the dashboard and the REST endpoint agree on the link
    const restLink = start.oauth_url || start.url;
    if (dashLink && restLink) {
      equal(dashLink, restLink, `auth/start link (dashboard vs REST)`);
    }
    } finally {
      await rest.cancelAgentWorkerAuth(ns, agent).catch(() => {});
    }
  });
});
