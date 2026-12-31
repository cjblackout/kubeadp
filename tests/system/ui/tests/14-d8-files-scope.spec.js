'use strict';

// D8 defect journey — UI defect 6: a job's file listing shows another
// project's files.
//
// A job's /files endpoint (and the dashboard Files tab) must be scoped to the
// job's own worktree. The defect (mirror of system case J6-05) is a listing
// that leaks files living under a DIFFERENT project's tree — the worker
// surfaces paths under `projects/<other-project>/` that do not belong to the
// job. On the dashboard we require no listed entry to sit under the foreign
// project prefix; at the REST layer we require the same of /files. The fixture
// documents the foreign prefix, so both comparisons are against an independent
// ground truth and the stub (which leaks one) fails.

const { test } = require('./fixtures.js');
const { fail, notIncludes } = require('../lib/assert');

function hasPrefix(p, prefix) {
  return typeof p === 'string' && (p === prefix || p.startsWith(prefix + '/'));
}

function collectLeaks(paths, prefix) {
  return paths.filter((p) => hasPrefix(p, prefix));
}

test.describe('D8 job detail — files tab is scoped to the job worktree', () => {
  test('no listed file belongs to another project (dashboard and REST)', async ({
    fixture: fx,
    rest,
    jobDetail,
  }) => {
    const ns = fx.namespace;
    const name = fx.job.name;
    const scope = fx.fileScope;
    if (!scope || !scope.foreignPrefix) {
      fail('fixture manifest has no fileScope manifest (D8 pre-condition missing)');
    }

    // ================= REST /files =================
    const apiFiles = await rest.jobFiles(ns, name);
    if (!Array.isArray(apiFiles)) fail(`API /files is not a list: ${JSON.stringify(apiFiles).slice(0, 200)}`);
    const apiPaths = apiFiles.map((f) => f.path || f.name);
    const apiLeak = collectLeaks(apiPaths, scope.foreignPrefix);
    if (apiLeak.length) {
      fail(`API /files leaks another project's file: ${JSON.stringify(apiLeak)} (foreign prefix ${scope.foreignPrefix})`);
    }

    // ================= dashboard Files tab =================
    await jobDetail.open('files');
    const shown = await jobDetail.fileEntries();
    if (!shown.length) fail('files tab shows no entries at all (pre-condition: the job has a worktree)');
    const dashLeak = collectLeaks(
      shown.map((s) => s.title || s.label),
      scope.foreignPrefix,
    );
    if (dashLeak.length) {
      fail(`files tab leaks another project's file: ${JSON.stringify(dashLeak)} (foreign prefix ${scope.foreignPrefix})`);
    }

    // truth comparison driving the fail label (fails if the foreign prefix
    // appears anywhere in the flattened REST listing)
    notIncludes(apiPaths.join('\n'), scope.foreignPrefix, 'no foreign-project file in API /files');
  });
});
