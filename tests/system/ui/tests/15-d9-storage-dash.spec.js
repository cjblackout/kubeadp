'use strict';

// D9 defect journey — UI defect 7: the agent's reported storage is shown as a
// dash.
//
// The agent detail overview's "Runtime" section reports the worker's job
// capacity and storage. A correct worker reports its workspace disk (total +
// free bytes), so the "Storage Free" cell renders the free space in binary
// units ("N.B", "N.N GiB", ...). The defect (mirror of system case J6-06) is a
// dashboard that renders "-" because the worker has no disk figure — the free
// space is never surfaced. On the dashboard we compare the Storage Free cell
// against the live REST disk figure; at the REST layer we require the agent's
// workerStatus to carry a disk figure that matches the fixture. Both
// comparisons are against an independent ground truth, so the stub (which
// reports no disk) fails.

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

// Parses a binary size string ("N B", "N.N KiB" .. "N.N TiB") into bytes.
function parseSizeBytes(s) {
  const m = String(s).match(/^(\d+(?:\.\d+)?)\s*(B|KiB|MiB|GiB|TiB)$/);
  if (!m) return null;
  const factor = { B: 0, KiB: 1, MiB: 2, GiB: 3, TiB: 4 }[m[2]];
  return Math.round(parseFloat(m[1]) * Math.pow(1024, factor));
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
    const shownBytes = parseSizeBytes(shown);
    const apiBytes = apiDisk.freeBytes || 0;
    const tolBytes = Math.max(0.05 * 1024 * 1024 * 1024, apiBytes * 0.05);
    if (shownBytes === null) {
      fail(`storage free cell "${shown}" does not have the expected binary size format ("N.N GiB")`);
    }
    if (Math.abs(shownBytes - apiBytes) > tolBytes) {
      fail(`storage free cell "${shown}" (${shownBytes} bytes) differs from live REST (${apiBytes} bytes) by more than ${tolBytes} bytes`);
    }
  });
});
