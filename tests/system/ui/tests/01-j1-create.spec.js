'use strict';

// J1 dashboard journey, step 1: create a job through the form, then prove the
// new job exists and is displayed correctly in the list.
//
// Truth sources: the form submit hits the real API (independent: REST + CR via
// kubectl); the list row is compared against the REST list and the CR.

const { test, fixture } = require('./fixtures');
const { newSuiteJobName } = require('../lib/env');
const { equal, includes } = require('../lib/assert');

const DESC = 'j1 dashboard suite job created through the form';

test.describe('J1 create job via form', () => {
  test('creates a job, shows it in the list, and deletes it again', async ({
    fixture: fx,
    rest,
    k8s,
    runner,
    jobs,
    jobCreate,
  }) => {
    const ns = fx.namespace;
    const agentName = fx.agent.name;
    const jobName = newSuiteJobName();

    // The agent must exist (independent: REST agent list).
    const agents = await rest.agents(ns);
    const agent = (agents.agents || []).find((a) => a.name === agentName);
    if (!agent) throw new Error(`agent ${agentName} not found in namespace ${ns}`);

    // ---- create through the form ------------------------------------------
    await jobCreate.open();
    const created = await jobCreate.create({
      name: jobName,
      description: DESC,
      agentLabel: `${ns}/${agentName}`,
      namespaceLabel: ns,
    });

    // the app navigated to the new job's detail page
    if (!created.navigated) {
      // read the error toast if any, to make the failure actionable
      const toasts = await runner.page
        .locator('.fixed.bottom-4.right-4 span')
        .allInnerTexts()
        .catch(() => []);
      throw new Error(`create did not navigate (url=${created.url}); toasts=${JSON.stringify(toasts)}`);
    }
    includes(created.url, `/jobs/${ns}/${jobName}`, 'post-create navigation URL');
    const toast = await runner.toastText(/created successfully/).catch(() => null);
    if (!toast) throw new Error('no "created successfully" toast after form submit');

    // ---- independent: the CR exists in the cluster with our spec -----------
    const cr = await k8s.jobCR(ns, jobName);
    equal(cr.metadata.name, jobName, 'CR metadata.name');
    equal(cr.metadata.namespace, ns, 'CR metadata.namespace');
    equal((cr.spec && cr.spec.description) || '', DESC, 'CR spec.description');
    const crAgent = (cr.spec && cr.spec.agentRef && cr.spec.agentRef.name) || '';
    equal(crAgent, agentName, 'CR spec.agentRef.name');

    // ---- independent: the API sees it --------------------------------------
    const viaApi = await rest.job(ns, jobName);
    equal(viaApi.name, jobName, 'API job.name');
    equal(viaApi.namespace, ns, 'API job.namespace');
    equal(viaApi.description, DESC, 'API job.description');
    equal((viaApi.agentRef && viaApi.agentRef.name) || '', agentName, 'API job.agentRef.name');

    // ---- the list shows it, matching the API list --------------------------
    await jobs.open();
    await jobs.waitForRow(ns, jobName, 30000);
    await jobs.expectNameInRow(ns, jobName);

    const apiList = await rest.nsJobs(ns);
    const apiNames = (apiList.jobs || []).map((j) => j.name);
    if (!apiNames.includes(jobName)) throw new Error(`REST ns list missing ${jobName}: ${JSON.stringify(apiNames)}`);

    const listed = await jobs.listedJobs();
    if (!listed.some((j) => j.ns === ns && j.name === jobName)) {
      throw new Error(`jobs list did not display row for ${ns}/${jobName}: ${JSON.stringify(listed)}`);
    }

    // the list's phase cell matches the API phase of this job
    const phase = viaApi.phase || (cr.status && cr.status.phase) || 'Pending';
    await jobs.expectPhaseInRow(ns, jobName, phase);

    // ---- clean up: delete our own job (suite self-restraint, CONTRACT §4) --
    await runner.goto(`/jobs/${ns}/${jobName}`);
    const { JobDetailPage } = require('../pages/jobDetail.page');
    const dp = new JobDetailPage(runner, runner.page, ns, jobName);
    await dp.confirmDelete();
    runner.allowGoneJob(jobName);
    await runner.waitFor(
      async () => {
        try {
          await rest.job(ns, jobName);
          return false;
        } catch (e) {
          return /404/.test(String(e));
        }
      },
      { timeout: 30000, message: `delete of ${jobName} to take effect` },
    );
    if (await k8s.jobExists(ns, jobName)) {
      throw new Error(`CR ${ns}/${jobName} still exists in the cluster after delete`);
    }
    // and the UI now shows the not-found state
    await runner.goto(`/jobs/${ns}/${jobName}`);
    await dp.expectNotFound();
  });
});
