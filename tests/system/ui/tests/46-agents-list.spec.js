'use strict';

// Case 46: the agents list (/agents). A suspended agent created through the
// API shows in the list, and every cell of its row (state, engine, jobs,
// sessions, team, projects, age) matches the agents list answer.

const { test } = require('./fixtures.js');
const { fail, equal, match } = require('../lib/assert');
const { env, engineDisplayName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { AgentsPage } = require('../pages/agents.page');

const NS = env.ns;
const TEAM = 'uitest-46-team';
const PROJ = 'uitest-46-proj';
const AGENT = 'uitest-46-opencode';

async function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function pollGone(p, method, path, what, tries) {
  for (let i = 0; i < tries; i += 1) {
    const r = await consoleRest.get(path);
    if (r.status === 404) return;
    await p.waitForTimeout(3000);
  }
  fail(what + ' not gone after ' + (tries * 3) + 's');
}

test.describe('agents list — the row matches the API (case 46)', () => {
  test('a suspended agent row shows what the agents answer reports', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-46-/ }]);
    const created = { team: false, proj: false, agent: false };
    try {
      await p.addInitScript((ns) => {
        document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
      }, NS);

      // 1. the objects, through the API
      let r = await consoleRest.post('/namespaces/' + NS + '/teams', { name: TEAM, displayName: 'Uitest 46 team' });
      if (r.status !== 200 && r.status !== 201) fail('team create: status ' + r.status);
      created.team = true;
      r = await consoleRest.post('/namespaces/' + NS + '/projects', { name: PROJ, displayName: 'Uitest 46 project' });
      if (r.status !== 200 && r.status !== 201) fail('project create: status ' + r.status);
      created.proj = true;
      r = await consoleRest.post('/namespaces/' + NS + '/agents', {
        metadata: { name: AGENT },
        spec: {
          engine: 'opencode',
          projects: [{ name: PROJ }],
          teamRef: { name: TEAM },
          profile: 'Uitest 46 agent',
          maxConcurrentJobs: 5,
        },
      });
      if (r.status !== 200 && r.status !== 201) fail('agent create: status ' + r.status);
      created.agent = true;

      // 2. suspend it and wait until the answer reports it as suspended
      r = await consoleRest.post('/namespaces/' + NS + '/agents/' + AGENT + '/suspend');
      if (r.status !== 200) fail('agent suspend: status ' + r.status);
      let a = null;
      for (let i = 0; i < 10 && !a; i += 1) {
        r = await consoleRest.get('/namespaces/' + NS + '/agents');
        if (ok200(r)) {
          a = ((r.data || {}).agents || []).find((x) => x.name === AGENT) || null;
          if (a && !(a.serverStatus && a.serverStatus.suspended === true)) a = null;
        }
        if (!a) await p.waitForTimeout(3000);
      }
      if (!a) fail('agent suspend status not observed within 30s');

      // 3. the row on the list page
      const agents = new AgentsPage(runner, p, NS);
      await agents.openList();
      await agents.filterByName(AGENT);
      let rowSeen = false;
      for (let i = 0; i < 20 && !rowSeen; i += 1) {
        rowSeen = await agents.hasRow(AGENT);
        if (!rowSeen) await p.waitForTimeout(1000);
      }
      if (!rowSeen) fail('created agent row not shown on the agents page');

      const heads = await p.locator('table[aria-label="Agents"] thead th').allInnerTexts();
      const idx = {};
      heads.forEach((h, i) => { idx[h.trim()] = i; });
      for (const col of ['State', 'Engine', 'Jobs', 'Sessions', 'Team', 'Projects', 'Age']) {
        if (idx[col] === undefined) fail('agents table has no ' + col + ' column');
      }
      const cells = (await agents.row(AGENT).locator('td').allInnerTexts()).map((c) => c.trim());

      const ss = a.serverStatus || {};
      equal(cells[idx['State']], ss.suspended ? 'Suspended' : (ss.ready ? 'Live' : 'Starting'),
        'the state cell matches the agents answer');
      equal(cells[idx['Engine']], engineDisplayName(a.engine || 'opencode'),
        'the engine cell shows the engine display name');
      const hosts = a.hosts || [];
      const jobs = hosts.indexOf('jobs') >= 0
        ? (a.runningJobs === undefined ? '—' : String(a.runningJobs)) + ' / ' + (a.maxConcurrentJobs === undefined ? '∞' : String(a.maxConcurrentJobs))
        : '—';
      equal(cells[idx['Jobs']], jobs, 'the jobs cell matches the agents answer');
      const sessions = hosts.indexOf('sessions') >= 0
        ? (a.sessionsCount === undefined ? '—' : String(a.sessionsCount))
        : '—';
      equal(cells[idx['Sessions']], sessions, 'the sessions cell matches the agents answer');
      equal(cells[idx['Team']], (a.teamRef && a.teamRef.name) || '—', 'the team cell matches the agents answer');
      equal(cells[idx['Projects']], (a.projects || []).map((x) => x.name).join(', ') || '—',
        'the projects cell matches the agents answer');
      match(cells[idx['Age']], /\S/, 'the age cell is filled');
    } finally {
      if (created.agent) {
        await consoleRest.del('/namespaces/' + NS + '/agents/' + AGENT);
        await pollGone(p, 'del', '/namespaces/' + NS + '/agents/' + AGENT, 'agent ' + AGENT, 20);
        created.agent = false;
      }
      if (created.proj) {
        await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
        await pollGone(p, 'del', '/namespaces/' + NS + '/projects/' + PROJ, 'project ' + PROJ, 10);
        created.proj = false;
      }
      if (created.team) {
        await consoleRest.del('/namespaces/' + NS + '/teams/' + TEAM);
        await pollGone(p, 'del', '/namespaces/' + NS + '/teams/' + TEAM, 'team ' + TEAM, 10);
        created.team = false;
      }
      restore();
    }
  });
});
