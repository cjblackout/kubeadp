'use strict';

// Job log planes and the public share link in the newest console: the detail
// tab set of the fixture job (a lost job keeps only Overview, a live job shows
// the full set), the Raw button, the transcript of a finished job against the
// API log, the agent page (no control-plane log tab) and a public share link
// with an invalid token (the server's rejection and the page state agree).
//
// The session terminal cockpit itself (WebSocket attach) is exercised by the
// existing specs 12 and 19/20 (error panel, deep link, collapse); a real
// attach needs a running session the runner cannot create, so this case
// covers the planes around the terminal instead.
//
// replaces: ui-b/16-logs-by-plane (job-detail tab set for a completed and a
// lost job, the readable transcript, the agent page without control-plane
// entries), ui-b/18-full-route-coverage (ui_route_share_terminal)
//
// Self-proof: the case fails on the first tab-set comparison (the stub job
// detail has no Transcript tab while the fixture job is not lost).

const { test } = require('./fixtures.js');
const { equal, includes } = require('../lib/assert');

const FULL_TABS = ['Overview', 'Diff', 'Files', 'To-Do List', 'Transcript', 'Logs'];

test('job log planes and the public share link match the API', async ({ fixture, rest, runner, page, jobDetail }) => {
  const p = page;
  const ns = fixture.namespace;
  const jobName = fixture.job.name;
  const agentName = fixture.agent.name;

  // 1. The detail tab set follows the worker state of the job (independent
  //    source: the job object of the REST API).
  const j = await rest.job(ns, jobName);
  const lost = Boolean(j.worker && j.worker.status === 'lost');
  await jobDetail.open('overview');
  await jobDetail.tabButton('Overview').waitFor({ state: 'visible', timeout: 20000 });
  for (const t of FULL_TABS) {
    const visible = (await jobDetail.tabButton(t).count()) > 0;
    const want = lost ? t === 'Overview' : true;
    equal(visible, want, 'tab "' + t + '" visible vs REST worker state ' + (j.worker ? j.worker.status : 'unknown'));
  }
  equal((await p.locator('button[data-testid="raw-button"]').count()) > 0, true, 'Raw button on the job detail');

  // 2. A finished job's transcript shows the API log entries.
  if (!lost && (await jobDetail.tabButton('Transcript').count()) > 0) {
    await jobDetail.switchTabV2('Transcript');
    const jlog = await rest.jobLog(ns, jobName, 0);
    const entries = (jlog && jlog.entries) || [];
    const tText = (await jobDetail.transcriptTextV2()).replace(/\s+/g, ' ');
    const firstEntry = entries
      .map((e) => String(e.text || e.content || e.message || '').replace(/\s+/g, ' ').trim())
      .find((t) => t.length > 10);
    if (firstEntry) {
      includes(tText, firstEntry.slice(0, 60), 'transcript shows the first API log entry');
    } else {
      includes(tText, 'No output available', 'transcript reports no output, as the API log has no entry');
    }
  }

  // 3. The agent page has no control-plane log tab (system logs live on the
  //    system Logs page, not on the agent).
  await runner.goto('/agents/' + ns + '/' + agentName);
  await p.locator('h2', { hasText: agentName }).first().waitFor({ state: 'visible', timeout: 20000 });
  equal(
    await p.locator('nav[aria-label="Tabs"] button', { hasText: /^Logs$/ }).count(),
    0,
    'no Logs tab on the agent page (control-plane logs live on the system Logs page)',
  );

  // 4. The public share link of an invalid token: the server rejects it and
  //    the page shows the rejection.
  const bogus = 'uitest-43-' + Date.now().toString(36);
  runner.allowHttp(/\/s\/[a-z0-9-]+\/info$/, 404);
  runner.allowHttp(/\/s\/[a-z0-9-]+\/info$/, 401);
  const info = await rest.shareInfo(bogus);
  equal(info.status, 404, 'the server rejects an invalid share token with 404');
  includes(info.body, 'Invalid or expired share link.', 'server error message for the invalid share token');
  await runner.goto('/s/' + bogus);
  const shareText = await p.locator('body').innerText();
  includes(shareText, 'Share Link Unavailable', 'the share page shows the unavailable state');
  includes(shareText, 'Invalid or expired share link', 'the share page shows the server rejection message');
});
