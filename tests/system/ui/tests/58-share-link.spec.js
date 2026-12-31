'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const SESS = 'uitest-58-sess';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

test('a session share link opens the terminal view and revocation takes effect immediately', async ({ runner, rest }) => {
  const p = runner.page;
  const restore = patchAllows(runner, [
    { status: 404, re: /\/s\// },
    { status: 401, re: /\/s\// },
    { status: 403, re: /\/s\// },
    { status: 404, re: /uitest-58-/ },
  ]);
  let token = '';
  try {
    // (1) Read the agent the session belongs to and a model of it.
    const ar = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName);
    if (!ok200(ar)) fail('fixture agent not readable (status ' + ar.status + ')');
    const agent = ar.data;
    const proj = (agent.projects && agent.projects[0] && agent.projects[0].name) || '';
    let modelId = '';
    for (let i = 0; i < 15; i++) {
      const mr = await consoleRest.get('/namespaces/' + NS + '/agents/' + env.agentName + '/worker/models');
      if (ok200(mr) && mr.data) {
        const list = Array.isArray(mr.data) ? mr.data : mr.data.models || [];
        if (list.length) {
          modelId = String(list[0].id);
          break;
        }
      }
      await p.waitForTimeout(4000);
    }
    if (!modelId) fail('no model reported for the fixture agent after 60s');

    // (2) Create the session and enable its share link through the API.
    const body = { name: SESS, displayName: 'S58', agentName: env.agentName, model: modelId };
    if (proj) body.project = proj;
    const sr = await consoleRest.post('/namespaces/' + NS + '/agentsessions', body);
    if (sr.status !== 200 && sr.status !== 201) fail('session create refused (status ' + sr.status + ')');
    const sh = await consoleRest.post('/namespaces/' + NS + '/agentsessions/' + SESS + '/share', {
      enabled: true,
      readOnly: true,
    });
    if (!ok200(sh)) fail('share enable refused (status ' + sh.status + ')');

    // (3) The API reports the share URL; the token is the last path segment.
    let share = null;
    for (let i = 0; i < 30; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESS);
      if (ok200(g) && g.data && g.data.status && g.data.status.share && g.data.status.share.url) {
        share = g.data.status.share;
        break;
      }
      await p.waitForTimeout(3000);
    }
    if (!share || !share.url) fail('share URL not reported by the API after 90s');
    const m = /\/s\/([^/?#]+)/.exec(share.url);
    if (!m) fail('share URL has no token path: ' + share.url);
    token = m[1];

    const info = await rest.shareInfo(token);
    equal(info.status, 200, 'share info answered for the token');
    const si = JSON.parse(info.body);
    equal(si.sessionName, SESS, 'share info session vs API');
    equal(si.namespace, NS, 'share info namespace vs API');
    equal(si.agentName, env.agentName, 'share info agent vs API');
    equal(si.readOnly, true, 'share info read-only flag vs submitted');

    // (4) The share page opens the terminal view with the API's facts.
    await runner.goto('/s/' + token);
    let terminal = false;
    let unavailable = false;
    for (let i = 0; i < 60; i++) {
      const t = await p.locator('body').innerText().catch(() => '');
      terminal = t.indexOf('Terminal') >= 0;
      unavailable = t.indexOf('Share Link Unavailable') >= 0;
      if (terminal || unavailable) break;
      await p.waitForTimeout(1000);
    }
    equal(unavailable, false, 'share page opens instead of the unavailable state');
    equal(terminal, true, 'share page shows the terminal view');
    const pageText = await p.locator('body').innerText();
    includes(pageText, SESS, 'share page shows the session name');
    includes(pageText, NS, 'share page shows the namespace');
    includes(pageText, env.agentName, 'share page shows the agent name');
    includes(pageText, 'Read-Only', 'share page shows the read-only badge');

    // (5) Revocation takes effect: the same link no longer resolves.
    const dr = await consoleRest.del('/namespaces/' + NS + '/agentsessions/' + SESS + '/share');
    if (!ok200(dr)) fail('share delete refused (status ' + dr.status + ')');
    await runner.goto('/s/' + token);
    let revoked = false;
    for (let i = 0; i < 30; i++) {
      const t = await p.locator('body').innerText().catch(() => '');
      revoked = t.indexOf('Share Link Unavailable') >= 0;
      if (revoked) break;
      await p.waitForTimeout(1000);
    }
    equal(revoked, true, 'revoked share link shows the unavailable state');
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/agentsessions/' + SESS + '/share');
    await consoleRest.del('/namespaces/' + NS + '/agentsessions/' + SESS);
    restore();
  }
});
