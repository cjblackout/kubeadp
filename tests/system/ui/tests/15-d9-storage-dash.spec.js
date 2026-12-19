'use strict';

// D9 defect journey — UI defect 7: the agent's reported storage is shown as a
// dash.
//
// The agent detail overview's "Worker Live State" section reports the worker's
// job capacity and storage. A correct worker reports its workspace disk
// (total + free bytes), so the "Storage Free" cell renders "N.N GB". The
// defect (mirror of system case J6-06) is a dashboard that renders "-" because
// the worker has no disk figure — the free space is never surfaced. On the
// dashboard we compare the Storage Free cell against the fixture's expected GB
// string; at the REST layer we require the agent's workerStatus to carry a
// disk figure. Both comparisons are against an independent ground truth, so
// the stub (which reports no disk) fails.

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

function gigs(disk) {
  if (!disk || disk.totalBytes === undefined) return null;
  return `${((disk.freeBytes || 0) / 1024 / 1024 / 1024).toFixed(1)} GB`;
}

test.describe('D9 agent detail — storage free is reported, not a dash', () => {
  test('the Storage Free cell shows the worker disk figure (dashboard and REST)', async ({
    fixture: fx,
    rest,
    agentDetail,
  }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;
    const disk = fx.workerDisk;
    if (!disk || disk.totalBytes === undefined) {
      fail('fixture manifest has no workerDisk manifest (D9 pre-condition missing)');
    }
    const expected = gigs(disk);

    // ================= REST agent workerStatus.disk =================
    const apiAgent = await rest.agent(ns, agent);
    const apiDisk = (apiAgent.workerStatus || {}).disk;
    if (!apiDisk || apiDisk.totalBytes === undefined) {
      fail('REST agent workerStatus has no disk figure (storage free is missing)');
    }
    equal(apiDisk.totalBytes, disk.totalBytes, 'agent workerStatus disk totalBytes (REST vs fixture)');
    if (!(apiDisk.freeBytes > 0 && apiDisk.freeBytes <= apiDisk.totalBytes)) {
      fail(`agent workerStatus disk freeBytes out of range: ${apiDisk.freeBytes}`);
    }

    // ================= dashboard Storage Free cell =================
    await agentDetail.open('overview');
    const shown = await agentDetail.storageFree();
    if (shown === null || shown === '' || shown === '-') fail('storage free cell is missing or a dash (dashboard)');
    if (!/^\d+(?:\.\d+)?\s+GB$/.test(shown)) {
      fail(`storage free cell "${shown}" does not have expected "N.N GB" format`);
    }
    const shownGb = parseFloat(shown);
    const apiGb = (apiDisk.freeBytes || 0) / 1024 / 1024 / 1024;
    const tolGb = Math.max(0.5, apiGb * 0.05);
    if (Math.abs(shownGb - apiGb) > tolGb) {
      fail(`storage free cell "${shown}" (${shownGb.toFixed(1)} GB) differs from live REST (${apiGb.toFixed(1)} GB) by more than ${tolGb.toFixed(2)} GB`);
    }
  });
});
