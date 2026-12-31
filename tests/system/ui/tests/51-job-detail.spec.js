'use strict';

// Case 51: the job detail page (/jobs/:namespace/:name). The journey job's
// detail page shows what the job answer reports: the title and state badge,
// the name, job id, project and duration facts, the description, and the
// agent section. If the job no longer exists, the page says so.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env, uiJobState } = require('../lib/env');
const { consoleRest } = require('../pages/console-rest');

const NS = env.ns;

test.describe('job detail page — the facts match the API (case 51)', () => {
  test('the journey job detail shows what the job answer reports', async ({ runner, jobDetail }) => {
    const p = runner.page;
    await p.addInitScript((ns) => {
      document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
    }, NS);

    const j0 = await consoleRest.get('/namespaces/' + NS + '/jobs/' + env.jobName);
    if (j0.status === 404) {
      await runner.goto('/jobs/' + NS + '/' + env.jobName);
      const body = await p.locator('body').innerText().catch(() => '');
      includes(
        body,
        'The job "' + env.jobName + '" in namespace "' + NS + '" does not exist.',
        'the detail page names the missing job',
      );
      return;
    }
    if (j0.status !== 200) fail('job get: status ' + j0.status);
    const job = j0.data || {};

    await jobDetail.open('overview');

    const h2 = p.locator('h2', { hasText: env.jobName }).first();
    equal((await h2.textContent()).trim(), (job.displayName || job.name), 'the detail title matches the job answer');

    const badge = h2.locator('xpath=following-sibling::span[1]');
    const badgeText = (await badge.count()) ? (await badge.innerText()).trim() : '';
    equal(badgeText, uiJobState(job), 'the state badge matches the job answer');

    // wait for the overview grid to render (present in every console build)
    let dur = null;
    for (let i = 0; i < 40 && dur === null; i += 1) {
      dur = await jobDetail.ddText('Duration');
      if (dur === null) await p.waitForTimeout(500);
    }
    if (dur === null) fail('the overview grid did not render');

    equal(await jobDetail.ddText('Name'), job.name, 'the name fact matches the job answer');
    equal(await jobDetail.ddText('Job ID'), job.jobId || '—', 'the job id fact matches the job answer');
    equal(await jobDetail.ddText('Project'), job.project || '—', 'the project fact matches the job answer');
    equal(dur, job.duration || '—', 'the duration fact matches the job answer');
    if (job.description) {
      equal(await jobDetail.descriptionBlock(), job.description, 'the description fact matches the job answer');
    }
    await jobDetail.expectAgentLink(job.agentRef.name);
  });
});
