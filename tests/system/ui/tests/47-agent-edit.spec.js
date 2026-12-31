'use strict';

// Case 47: the agent edit page (/agents/:namespace/:name/edit). The form is
// prefilled from the single agent answer, the name is immutable, and a
// purpose change saved from the form shows up in the answer (round-trip).

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { AgentsPage } = require('../pages/agents.page');
const { fillControl, submitForm } = require('../pages/console-form');

const NS = env.ns;
const TEAM = 'uitest-47-team';
const PROJ = 'uitest-47-proj';
const AGENT = 'uitest-47-opencode';
const PROFILE = 'Uitest 47 original';
const EDITED = 'Uitest 47 edited';

async function pollGone(p, path, what, tries) {
  for (let i = 0; i < tries; i += 1) {
    const r = await consoleRest.get(path);
    if (r.status === 404) return;
    await p.waitForTimeout(3000);
  }
  fail(what + ' not gone after ' + (tries * 3) + 's');
}

async function readProfile() {
  const r = await consoleRest.get('/namespaces/' + NS + '/agents/' + AGENT);
  if (r.status !== 200) return '';
  return ((r.data || {}).spec || {}).profile || '';
}

test.describe('agent edit page — prefill and round-trip (case 47)', () => {
  test('the edit form is prefilled from the answer and a change round-trips', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-47-/ }]);
    const created = { team: false, proj: false, agent: false };
    try {
      await p.addInitScript((ns) => {
        document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
      }, NS);

      let r = await consoleRest.post('/namespaces/' + NS + '/teams', { name: TEAM, displayName: 'Uitest 47 team' });
      if (r.status !== 200 && r.status !== 201) fail('team create: status ' + r.status);
      created.team = true;
      r = await consoleRest.post('/namespaces/' + NS + '/projects', { name: PROJ, displayName: 'Uitest 47 project' });
      if (r.status !== 200 && r.status !== 201) fail('project create: status ' + r.status);
      created.proj = true;
      r = await consoleRest.post('/namespaces/' + NS + '/agents', {
        metadata: { name: AGENT },
        spec: {
          engine: 'opencode',
          projects: [{ name: PROJ }],
          teamRef: { name: TEAM },
          profile: PROFILE,
          maxConcurrentJobs: 5,
        },
      });
      if (r.status !== 200 && r.status !== 201) fail('agent create: status ' + r.status);
      created.agent = true;

      const agents = new AgentsPage(runner, p, NS);
      await agents.openEdit(AGENT);

      const heading = p.getByRole('heading', { name: /Edit Agent/ }).first();
      let htext = '';
      for (let i = 0; i < 30 && htext.indexOf('Edit Agent') < 0; i += 1) {
        htext = (await heading.textContent().catch(() => '')).trim();
        if (htext.indexOf('Edit Agent') < 0) await p.waitForTimeout(500);
      }
      equal(htext, 'Edit Agent: ' + AGENT, 'the edit page heading names the agent');

      const name = p.locator('#agent-name');
      equal((await name.inputValue().catch(() => '')).trim(), AGENT, 'the name field is prefilled from the answer');
      equal(await name.isDisabled(), true, 'the name field is immutable in edit mode');

      const prof = p.locator('#agent-profile');
      let pval = '';
      for (let i = 0; i < 30 && pval !== PROFILE; i += 1) {
        pval = await prof.inputValue().catch(() => '');
        if (pval !== PROFILE) await p.waitForTimeout(500);
      }
      equal(pval, PROFILE, 'the purpose field is prefilled from the answer');

      // round-trip: change the purpose from the form, the answer must show it
      await fillControl(p, 'agent-profile', EDITED, 'purpose');
      if (await agents.submitDisabled()) fail('save is disabled after changing the purpose');
      await submitForm(p, 'Save Changes');
      let after = '';
      for (let i = 0; i < 20 && after !== EDITED; i += 1) {
        after = await readProfile();
        if (after !== EDITED) await p.waitForTimeout(3000);
      }
      equal(after, EDITED, 'the saved purpose is in the answer');

      // restore the original purpose
      await agents.openEdit(AGENT);
      let pval2 = '';
      for (let i = 0; i < 30 && pval2 !== EDITED; i += 1) {
        pval2 = await prof.inputValue().catch(() => '');
        if (pval2 !== EDITED) await p.waitForTimeout(500);
      }
      equal(pval2, EDITED, 'the edit page shows the saved purpose');
      await fillControl(p, 'agent-profile', PROFILE, 'purpose');
      if (await agents.submitDisabled()) fail('save is disabled after restoring the purpose');
      await submitForm(p, 'Save Changes');
      let back = '';
      for (let i = 0; i < 20 && back !== PROFILE; i += 1) {
        back = await readProfile();
        if (back !== PROFILE) await p.waitForTimeout(3000);
      }
      equal(back, PROFILE, 'the restored purpose is in the answer');
    } finally {
      if (created.agent) {
        await consoleRest.del('/namespaces/' + NS + '/agents/' + AGENT);
        await pollGone(p, '/namespaces/' + NS + '/agents/' + AGENT, 'agent ' + AGENT, 20);
        created.agent = false;
      }
      if (created.proj) {
        await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
        await pollGone(p, '/namespaces/' + NS + '/projects/' + PROJ, 'project ' + PROJ, 10);
        created.proj = false;
      }
      if (created.team) {
        await consoleRest.del('/namespaces/' + NS + '/teams/' + TEAM);
        await pollGone(p, '/namespaces/' + NS + '/teams/' + TEAM, 'team ' + TEAM, 10);
        created.team = false;
      }
      restore();
    }
  });
});
