'use strict';

// J1 dashboard journey, step 3: the Diff, Files and Todo tabs.
//   Diff  — rendered lines == API /diff == fixture.diff.text; stat summary
//           (checkbox) shows the same numbers as API worker.diff / fixture.
//   Files — entry list == API /files; each opened file's content == API /cat
//           == fixture content == (kubectl exec) pod filesystem.
//   Todo  — rendered items == API /todo == fixture.todos.

const { test } = require('./fixtures.js');
const { env } = require('../lib/env');
const { equal, deepEqual, normalizeDiff, fail, includes } = require('../lib/assert');

test.describe('J1 job detail — diff / files / todo', () => {
  test('diff tab renders the exact diff and stat summary', async ({ fixture: fx, rest, jobDetail }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    const apiDiff = await rest.jobDiff(ns, name);
    equal(normalizeDiff(String(apiDiff)), normalizeDiff(fx.diff.text), 'API /diff vs fixture.diff.text');

    await jobDetail.open('diff');
    const pane = await jobDetail.diffPane();
    equal(normalizeDiff(pane.text), normalizeDiff(fx.diff.text), 'dashboard diff tab vs fixture.diff.text');

    // stat summary: API worker.diff.files == fixture; the ?stat=true view must
    // show that number.
    const apiJob = await rest.job(ns, name);
    const wdiff = (apiJob.worker || {}).diff;
    if (wdiff) {
      equal(wdiff.files, fx.diff.stat.files, 'API worker.diff.files vs fixture.diff.stat.files');
    }
    const stat = await jobDetail.diffStatOnly();
    if (!stat.text || !stat.text.trim()) fail('diff stat summary view is empty');
    includes(stat.text, String(fx.diff.stat.files), 'diff stat view shows files');
  });

  test('files tab lists the worktree and cat matches API, fixture and pod fs', async ({
    fixture: fx,
    rest,
    k8s,
    runner,
    jobDetail,
  }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    const apiFiles = await rest.jobFiles(ns, name);
    if (!Array.isArray(apiFiles)) fail(`API /files is not a list: ${JSON.stringify(apiFiles).slice(0, 200)}`);

    await jobDetail.open('files');
    const shown = await jobDetail.fileEntries();
    const shownLabels = shown.map((s) => s.label);
    const expectedLabels = apiFiles.map((f) => (f.type === 'd' ? `${f.name}/` : f.name));
    deepEqual(shownLabels, expectedLabels, 'files tab entry list vs API /files');

    // every fixture file (or its top-level directory) is listed
    for (const f of fx.files) {
      const topEntry = f.path.includes('/') ? `${f.path.split('/')[0]}/` : f.path;
      if (!shownLabels.includes(f.path) && !shownLabels.includes(topEntry)) {
        fail(`files tab does not list fixture file ${f.path} (or ${topEntry}); shown=${JSON.stringify(shownLabels)}`);
      }
    }

    // open each fixture file: content == API /cat == fixture == pod filesystem
    let serverPod = null;
    try {
      serverPod = await k8s.agentServerPod(ns, fx.agent.name);
    } catch (e) {
      fail(`cannot resolve the agent server pod for filesystem comparison: ${String(e).slice(0, 200)}`);
    }
    const apiJobForId = await rest.job(ns, name);
    const jobId = apiJobForId.jobId || (apiJobForId.worker && apiJobForId.worker.id) || fx.job.jobId;
    const worktreeRoot = fx.worktree || env.worktree;
    for (const f of fx.files) {
      const apiCat = await rest.jobCat(ns, name, f.path);
      equal(String(apiCat).replace(/\n+$/, ''), f.content.replace(/\n+$/, ''), `API /cat ${f.path} vs fixture`);
      const shownContent = await jobDetail.openFile(f.path);
      equal(shownContent.replace(/\n+$/, ''), f.content.replace(/\n+$/, ''), `dashboard file content ${f.path} vs fixture`);
      if (serverPod && jobId) {
        const fsContent = await k8s.podWorktreeFile(ns, serverPod.metadata.name, worktreeRoot, jobId, f.path);
        equal(fsContent.replace(/\n+$/, ''), f.content.replace(/\n+$/, ''), `agent server pod filesystem ${f.path} vs fixture`);
      }
    }
  });

  test('todo tab renders exactly the API/fixture checklist', async ({ fixture: fx, rest, jobDetail }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    const apiTodo = await rest.jobTodo(ns, name);
    if (!Array.isArray(apiTodo)) fail(`API /todo is not a list: ${JSON.stringify(apiTodo).slice(0, 200)}`);
    deepEqual(
      apiTodo.map((t) => ({ content: t.content, status: t.status })),
      fx.todos,
      'API /todo vs fixture.todos',
    );

    await jobDetail.open('todo');
    const shown = await jobDetail.todos();
    deepEqual(
      shown.map((t) => ({ content: t.content, status: t.status })),
      fx.todos,
      'dashboard todo tab vs fixture.todos',
    );
  });
});
