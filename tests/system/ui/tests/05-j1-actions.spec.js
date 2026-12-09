'use strict';

// J1 dashboard journey, step 5: the action bar. Each action is operated through
// the UI and its durable effect is verified through the REST API and the
// kubectl CR (never from the toast alone). Order matters: the mutating actions
// run last; the fixture is re-established between device/theme projects by
// run.sh (CONTRACT.md §8), so this spec may safely leave the job killed.
//
//   Review        -> (needs: job exists) action request recorded (type review), state done
//   Commit        -> (needs: dirty worktree) worker commit changes / commits[] grows (API + CR agree)
//   export tar.gz -> (needs: committed worktree) archive contents == fixture file contents
//   Discard       -> (needs: untracked file in worktree, created via k8s.writePodWorktreeFile) untracked file gone from API /files and pod filesystem
//   Retry         -> (needs: Completed job) phase leaves Completed toward Queued/Running, retry recorded
//   Kill          -> (needs: Running/Queued job) phase Failed / condition Stopped, worker status killed

const { test } = require('./fixtures.js');
const { equal, includes, fail } = require('../lib/assert');

test.describe('J1 job detail — actions', () => {
  test('export, review, commit, discard, retry, kill each have verified effect', async ({
    fixture: fx,
    rest,
    k8s,
    runner,
    jobDetail,
  }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    // Load the detail page (overview tab) so the action bar is present before
    // the first action is operated.
    await jobDetail.open('overview');

    // ================= review =================
    {
      const before = await rest.job(ns, name);
      const beforeReqCount = (before.actionRequests || []).length;
      await jobDetail.switchTab('overview');
      await jobDetail.actionButton('Review').click({ timeout: 10000 });
      const toast = await runner.toastText(/review/i).catch(() => null);
      if (!toast) fail('no review success toast after clicking Review');
      const after = await rest.job(ns, name);
      const reviews = (after.actionRequests || []).filter((r) => r.type === 'review');
      if (reviews.length <= Math.max(0, (before.actionRequests || []).filter((r) => r.type === 'review').length)) {
        fail(`review action not recorded via API; before=${beforeReqCount} after requests=${JSON.stringify((after.actionRequests || []).map((r) => r.type))}`);
      }
      const cr = await k8s.jobCR(ns, name);
      const crReviews = ((cr.spec && cr.spec.actionRequests) || []).filter((r) => r.type === 'review');
      if (!crReviews.length) fail('CR spec.actionRequests has no review entry after the action');
      // the actions panel now shows the review entry
      await jobDetail.reload();
      const panel = await jobDetail.actionsPanel();
      const reviewLine = (panel || []).find((l) => l.includes('review'));
      if (!reviewLine) fail(`actions panel does not show the review entry; panel=${JSON.stringify(panel)}`);
      includes(reviewLine, 'done', 'review action state is done');
    }

    // ================= commit =================
    {
      const before = (await rest.job(ns, name)).worker || {};
      await jobDetail.switchTab('overview');
      await jobDetail.submitPromptModal('commit', 'j1-ui: commit changes');
      const toast = await runner.toastText(/committed/i).catch(() => null);
      if (!toast) fail('no commit success toast after submitting the commit modal');
      let after = {};
      await runner
        .waitFor(
          async () => {
            after = (await rest.job(ns, name)).worker || {};
            return (
              (after.commit && before.commit && after.commit !== before.commit) ||
              ((after.commits || []).length > (before.commits || []).length)
            );
          },
          { timeout: 30000, message: 'commit action to update worker commit/commits' },
        )
        .catch(() => {});
      const changed =
        (after.commit && before.commit && after.commit !== before.commit) ||
        ((after.commits || []).length > (before.commits || []).length);
      if (!changed) {
        fail(`commit had no durable effect: before commit=${before.commit} commits=${(before.commits || []).length}; after commit=${after.commit} commits=${(after.commits || []).length}`);
      }
      const cr = await k8s.jobCR(ns, name);
      equal(
        (cr.status.worker && cr.status.worker.commit) || '',
        after.commit || '',
        'CR worker.commit vs API worker.commit after commit',
      );
    }

    // ================= export tar.gz =================
    {
      const fs = require('fs');
      await jobDetail.switchTab('overview');
      const dl = await jobDetail.exportArchive();
      includes(dl.suggestedName, `${name}.tar.gz`, 'export download file name');
      // the browser download must be a readable archive containing the fixture file
      const dlBytes = fs.readFileSync(await dl.download.path());
      let entries = parseTar(dlBytes);
      let hit = entries.find((e) => e.name.endsWith(fx.files[0].path));
      if (!hit) {
        // try gzip first (export is .tar.gz)
        try {
          const zlib = require('zlib');
          const gunz = zlib.gunzipSync(dlBytes);
          entries = parseTar(gunz);
          hit = entries.find((e) => e.name.endsWith(fx.files[0].path));
        } catch (e) {
          fail(`export archive is neither raw tar nor gzip: ${e.message}`);
        }
      }
      if (!hit) fail(`export archive does not contain ${fx.files[0].path}; entries=${JSON.stringify(entries.map((e) => e.name))}`);
      equal(hit.content.toString('utf8'), fx.files[0].content, `export archive ${fx.files[0].path} content vs fixture`);

      // the REST export must contain the same file (independent of the browser)
      const apiExport = await rest.exportJob(ns, name);
      let apiEntries = parseTar(apiExport.bytes);
      if (!apiEntries.some((e) => e.name.endsWith(fx.files[0].path))) {
        const zlib = require('zlib');
        apiEntries = parseTar(zlib.gunzipSync(apiExport.bytes));
      }
      const apiHit = apiEntries.find((e) => e.name.endsWith(fx.files[0].path));
      if (!apiHit) fail(`REST export archive does not contain ${fx.files[0].path}`);
      equal(apiHit.content.toString('utf8'), fx.files[0].content, `REST export ${fx.files[0].path} content vs fixture`);
    }

    // ================= discard =================
    {
      // Ensure an untracked file exists in the worktree (commit+export left it clean).
      const jobApi = await rest.job(ns, name);
      const agentCr = await k8s.agentCR(ns, fx.agent.name);
      const worktreeRoot = (agentCr.spec && agentCr.spec.workspaceDir) || '/workspace';
      const serverPod = await k8s.agentServerPod(ns, fx.agent.name);
      k8s.writePodWorktreeFile(ns, serverPod.metadata.name, worktreeRoot, jobApi.jobId, 'discard-test.txt', 'to be discarded\n');

      // find the untracked file we wrote in the API /files listing
      const apiFiles = await rest.jobFiles(ns, name);
      const untracked = (apiFiles || []).find((f) => f.type !== 'd' && (f.path || f.name) === 'discard-test.txt');
      if (!untracked) {
        fail(`untracked file discard-test.txt not listed by API /files; entries=${JSON.stringify((apiFiles || []).map((f) => f.path || f.name))}`);
      }
      await jobDetail.switchTab('overview');
      const toastP = runner.toastText(/discarded|Action Failed/i, { timeout: 15000 }).catch(() => null);
      await jobDetail.submitPromptModal('discard', untracked.path || untracked.name);
      const toast = await toastP;
      if (!toast) fail('no discard toast after submitting the discard modal');
      if (!/discarded/i.test(toast)) fail(`discard modal showed error toast: ${toast}`);
      const afterFiles = await rest.jobFiles(ns, name);
      if ((afterFiles || []).some((f) => (f.path || f.name) === (untracked.path || untracked.name))) {
        fail(`discarded file ${untracked.path || untracked.name} still listed by API /files`);
      }

      // discarding a tracked file must be refused with discard_refused
      const trackedPath = fx.files[0].path;
      const refusedToastP = runner.toastText(/discard_refused|Action Failed/i, { timeout: 15000 }).catch(() => null);
      await jobDetail.submitPromptModal('discard', trackedPath);
      const refusedToast = await refusedToastP;
      if (!refusedToast || !/discard_refused/i.test(refusedToast)) {
        fail(`expected discard_refused toast when discarding tracked file ${trackedPath}; got=${refusedToast}`);
      }
      const afterRefusedContent = k8s.podWorktreeFile(ns, serverPod.metadata.name, worktreeRoot, jobApi.jobId, trackedPath);
      if (!afterRefusedContent) {
        fail(`tracked file ${trackedPath} disappeared from pod worktree after refused discard`);
      }
      const discarded = untracked.path || untracked.name;
      if (k8s.podWorktreeFileExists(ns, serverPod.metadata.name, worktreeRoot, jobApi.jobId, discarded)) {
        fail(`discarded file ${discarded} still present in the job worktree on the agent pod`);
      }
    }

    // ================= retry =================
    {
      const before = await rest.job(ns, name);
      if (!['Completed', 'Failed'].includes(before.phase)) {
        fail(`precondition for retry: expected Completed/Failed, got ${before.phase}`);
      }
      await jobDetail.switchTab('overview');
      await jobDetail.submitPromptModal('retry', 'j1-ui retry probe: re-run the job scenario:j4_busy');
      const toast = await runner.toastText(/retried/i).catch(() => null);
      if (!toast) fail('no retry success toast after submitting the retry modal');
      await runner.waitFor(async () => {
        const j = await rest.job(ns, name).catch(() => null);
        return j && ['Queued', 'Running'].includes(j.phase);
      }, { timeout: 60000, message: 'retry to move the job phase toward Queued/Running' });
      const after = await rest.job(ns, name);
      if (['Completed'].includes(after.phase) && (after.actionRequests || []).every((r) => r.type !== 'retry')) {
        fail('retry was not recorded and phase is still Completed');
      }
      if (!(after.actionRequests || []).some((r) => r.type === 'retry')) {
        fail(`retry action not recorded via API; requests=${JSON.stringify((after.actionRequests || []).map((r) => r.type))}`);
      }
      const cr = await k8s.jobCR(ns, name);
      equal(cr.status.phase, after.phase, 'CR phase vs API phase after retry');
    }

    // ================= kill =================
    {
      // the job must now be Queued/Running for Kill to be offered
      const st = await rest.job(ns, name);
      if (!['Queued', 'Running'].includes(st.phase)) {
        fail(`precondition for kill: expected Queued/Running, got ${st.phase}`);
      }
      await jobDetail.reload();
      await jobDetail.confirmKill();
      const toast = await runner.toastText(/killed/i).catch(() => null);
      if (!toast) fail('no kill success toast after confirming Kill');
      await runner.waitFor(async () => {
        const j = await rest.job(ns, name).catch(() => null);
        return j && (j.worker || {}).status === 'killed';
      }, { timeout: 60000, message: 'kill to take effect (worker killed)' });
      const after = await rest.job(ns, name);
      // A killed job ends Completed with worker status killed and a Stopped condition (J2-09).
      if (after.phase !== 'Completed') fail(`phase after kill is ${after.phase}, expected Completed`);
      equal((after.worker || {}).status, 'killed', 'worker status after kill');
      const stopped = (after.conditions || []).find((c) => c.type === 'Stopped');
      if (!stopped || !stopped.status) fail('no Stopped condition (status True) after kill');
      const cr = await k8s.jobCR(ns, name);
      equal(cr.status.phase, after.phase, 'CR phase vs API phase after kill');
      equal(
        (cr.status.worker && cr.status.worker.status) || '',
        (after.worker || {}).status,
        'CR worker.status vs API worker.status after kill',
      );
    }
  });
});

// Minimal tar reader: returns [{name, content}] for regular files.
function parseTar(buf) {
  const out = [];
  for (let off = 0; off + 512 <= buf.length; off += 512) {
    const name = buf.slice(off, off + 100).toString('utf8').replace(/\0.*$/, '');
    if (!name) break;
    const sizeOct = buf.slice(off + 124, off + 124 + 12).toString('utf8').replace(/\0.*$/, '').trim();
    const size = parseInt(sizeOct, 8) || 0;
    const type = String.fromCharCode(buf[off + 156]);
    if (type === '0' || type === '\0') {
      out.push({ name, content: buf.slice(off + 512, off + 512 + size) });
    }
    off += Math.ceil(size / 512) * 512;
  }
  return out;
}
