'use strict';

// J1 dashboard journey, step 2: the Overview tab. Every displayed value is
// compared against the REST API and the kubectl CR:
//   header (name/phase/namespace), grid (duration/timeout/pod), description,
//   agent link, worker panel (job id/status/engine/model/branch/commit/tokens/
//   cost/result/commits) and conditions.

const { test } = require('./fixtures');
const { equal, deepEqual, includes, expectRelativeTime, fail } = require('../lib/assert');
const { engineDisplayName } = require('../lib/env');

test.describe('J1 job detail — overview', () => {
  test('header, grid, description, agent, worker panel and conditions match API + CR', async ({
    fixture: fx,
    rest,
    k8s,
    runner,
    jobDetail,
  }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    // ---- independent truths (read once, compared many times) ---------------
    const apiJob = await rest.job(ns, name);
    const cr = await k8s.jobCR(ns, name);
    const w = apiJob.worker;

    // mutable runtime state: the API and the CR must agree with each other, and
    // the dashboard must agree with both. (The fixture pins the immutable
    // journey outputs — result text, files, description — checked below.)
    equal(apiJob.phase, cr.status.phase, 'API phase vs CR status.phase');
    equal((apiJob.worker && apiJob.worker.status) || '', (cr.status.worker && cr.status.worker.status) || '', 'API worker.status vs CR');
    equal(apiJob.jobId || '', (cr.status.jobId) || '', 'API jobId vs CR status.jobId');
    equal(w.engine, fx.worker.engine, 'API worker.engine vs fixture');
    equal(w.model || '', fx.worker.model || '', 'API worker.model vs fixture');

    const phase = apiJob.phase;
    await jobDetail.open('overview');

    // ---- header -------------------------------------------------------------
    await jobDetail.expectHeader(phase);

    // ---- grid: duration, timeout, pod, start/completion ---------------------
    const grid = await jobDetail.overviewGrid();
    equal(grid['Duration'], apiJob.duration || '-', 'overview Duration');
    if (apiJob.timeout) equal(grid['Timeout'], apiJob.timeout, 'overview Timeout');
    if (apiJob.podName) {
      equal(grid['Pod'], `${apiJob.namespace}/${apiJob.podName}`, 'overview Pod');
    }
    // CR podName must agree with the API (independent pair)
    equal((cr.status.podName) || '', apiJob.podName || '', 'CR podName vs API podName');
    // Start Time / Completion are relative renderings of the API timestamps.
    if (apiJob.startTime) expectRelativeTime(grid['Start Time'], apiJob.startTime, 'overview Start Time');
    if (apiJob.completionTime) expectRelativeTime(grid['Completion'], apiJob.completionTime, 'overview Completion');

    // ---- description verbatim ------------------------------------------------
    const desc = await jobDetail.descriptionBlock();
    equal(desc, fx.job.description, 'overview description (dashboard vs fixture)');
    equal(apiJob.description, fx.job.description, 'API description vs fixture');
    equal((cr.spec.description) || '', fx.job.description, 'CR spec.description vs fixture');

    // ---- agent link -----------------------------------------------------------
    await jobDetail.expectAgentLink(fx.agent.name);
    const apiAgents = await rest.agents(ns);
    if (!(apiAgents.agents || []).some((a) => a.name === fx.agent.name)) {
      fail('REST agent list does not contain the fixture agent');
    }
    const crAgent = await k8s.agentCR(ns, fx.agent.name);
    equal(crAgent.metadata.name, fx.agent.name, 'CR agent name');

    // ---- worker panel ---------------------------------------------------------
    const wp = await jobDetail.workerPanel();
    if (!wp) fail('overview: worker panel [data-testid=job-worker-panel] not rendered');

    equal(wp['Job ID'], apiJob.jobId, 'worker panel Job ID');
    equal(wp['Status'], w.status, 'worker panel Status');
    equal(wp['Engine'], engineDisplayName(w.engine), 'worker panel Engine');
    equal(wp['Model'], w.model || '-', 'worker panel Model');
    equal(wp['Branch'], w.branch, 'worker panel Branch');
    // commit is shown truncated to 12 chars (or '-' when absent)
    equal(wp['Commit'], w.commit ? String(w.commit).slice(0, 12) : '-', 'worker panel Commit (12 chars)');

    // tokens: "N in / M out"
    if (w.usage) {
      const expectedTokens = `${w.usage.input ?? 0} in / ${w.usage.output ?? 0} out`;
      equal(wp['Tokens'], expectedTokens, 'worker panel Tokens');
      // fixture usage must equal the API usage
      deepEqual(w.usage, fx.worker.usage, 'API worker.usage vs fixture');
    } else {
      if (wp['Tokens'] !== null) fail(`worker panel shows Tokens "${wp['Tokens']}" but API has no usage`);
    }
    if (w.cost !== undefined && w.cost !== null) {
      equal(wp['Cost'], String(w.cost), 'worker panel Cost');
      equal(Number(w.cost), fx.worker.cost, 'API cost vs fixture');
    } else {
      if (wp['Cost'] !== null) fail(`worker panel shows Cost "${wp['Cost']}" but API has no cost`);
    }

    // result text verbatim (dashboard vs fixture, API vs fixture)
    equal((wp['Result'] || '').trim(), fx.worker.result, 'worker panel Result vs fixture');
    equal((w.result || '').trim(), fx.worker.result, 'API worker.result vs fixture');

    // commits line: 8-char slices joined by ", "
    if ((w.commits || []).length > 0) {
      const expected = 'Commits: ' + w.commits.map((c) => c.slice(0, 8)).join(', ');
      equal(wp['Commits'], expected, 'worker panel Commits line');
      if (wp['Commits'] !== 'Commits: ' + fx.worker.commits.map((c) => c.slice(0, 8)).join(', ')) {
        fail('worker panel Commits line does not match fixture commits');
      }
    }

    // started/finished are locale renderings — compare they exist and parse
    if (w.startedAt) {
      if (!wp['Started']) fail('worker panel Started missing although API has startedAt');
      if (Number.isNaN(Date.parse(wp['Started']))) {
        fail(`worker panel Started "${wp['Started']}" is not a parseable date`);
      }
    }
    if (w.finishedAt) {
      if (!wp['Finished']) fail('worker panel Finished missing although API has finishedAt');
      if (Number.isNaN(Date.parse(wp['Finished']))) {
        fail(`worker panel Finished "${wp['Finished']}" is not a parseable date`);
      }
    }

    // not a lost job in J1
    if (wp['LostBanner']) fail(`worker panel shows lost banner: ${wp['LostBanner']}`);

    // ---- conditions: every API condition rendered, status + reason ---------
    const CONDITION_LABELS = {
      PodPending: 'Pod scheduled',
      WorkerReachable: 'Worker reachable',
      WorkerStateFresh: 'Worker state fresh',
      Succeeded: 'Succeeded',
      Failed: 'Failed',
      Stopped: 'Stopped',
      JobLost: 'Job lost',
    };
    const REASON_LABELS = {
      Valid: 'Valid',
      NoOrchestrator: 'No orchestrator',
      NoWorker: 'No worker',
      SingleMember: 'Single member',
      TeamListError: 'Team list error',
      NoTeam: 'No team',
      Loaded: 'Loaded',
      NotConfigured: 'Not configured',
      Missing: 'Missing',
      Visible: 'Visible',
      Invisible: 'Invisible',
      JobStalled: 'Job stalled',
      Timeout: 'Timed out',
      ActionQueued: 'Action queued',
    };
    function humanizeReason(reason) {
      if (!reason) return '';
      if (REASON_LABELS[reason]) return REASON_LABELS[reason];
      const spaced = reason
        .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
        .replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2');
      return spaced.charAt(0).toUpperCase() + spaced.slice(1).toLowerCase();
    }
    const conditions = await jobDetail.conditions();
    const apiConds = apiJob.conditions || [];
    for (const c of apiConds) {
      if (c.type === 'JobLost' && (cr.status.worker || {}).status === 'lost') continue;
      const label = CONDITION_LABELS[c.type] || c.type;
      const hit = conditions.find((line) => line.includes(label) || line.includes(c.type));
      if (!hit) fail(`overview conditions: "${c.type}" not rendered; shown=${JSON.stringify(conditions)}`);
      includes(hit, c.status === true || c.status === 'True' ? 'True' : 'False', `condition ${c.type} status chip`);
      if (c.reason) includes(hit, `Reason: ${humanizeReason(c.reason)}`, `condition ${c.type} reason`);
    }
  });
});
