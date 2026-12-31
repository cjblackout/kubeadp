'use strict';

// A session's files: the session drawer's Files tab (the shared file browser
// for kind=agentsessions) compared against the session file REST API, and the
// opened file's content compared against the session /cat endpoint. The API is
// the source of truth; the UI is the system under test.
//
// replaces (tests/ui, MOVED.md):
//   ui-b/16-logs-by-plane  — ui_session_log_and_files (session Files browser;
//                            the job log planes are 43-terminals, the job
//                            Files tab is 40-job-day)
//   ui-b/14-parity-and-lost-jobs — the lost-job tab-gating part, which 43
//                            asserts through the REST worker state
// The multi-engine parity matrix stays open: the fixture is single-engine, so
// no second engine can be driven in this case.

const { test } = require('./fixtures');
const { equal, includes, fail } = require('../lib/assert');

test('the session Files tab lists and shows the session files from the API', async ({ fixture: fx, rest, agentDetail }) => {
  const NS = fx.namespace;
  const agent = fx.agent.name;
  const want = fx.sessions.find((s) => s.agentName === agent);
  if (!want) fail('the fixture names no session on the fixture agent');
  const sess = want.name;

  // The session exists in the API and belongs to the fixture agent.
  const api = await rest.agentSession(NS, sess);
  equal(api.agentName, agent, `API session ${sess} belongs to the fixture agent`);

  // 1. The API file listing and the Files tab of the session drawer.
  const files = await rest.sessionFiles(NS, sess);
  if (!Array.isArray(files)) fail(`API /files is not a list: ${JSON.stringify(files).slice(0, 200)}`);
  const bodyText = await agentDetail.sessionFilesText(sess);
  if (bodyText === null) fail('session Files tab body not found on the agent page');
  for (const f of files) {
    includes(bodyText, f.name, `Files tab lists API entry ${f.name}`);
  }
  equal(bodyText.includes('No files found'), files.length === 0, 'Files tab empty state vs API file list');

  // 2. Open a file from the listing; the rendered content must equal /cat.
  const firstFile = files.find((f) => f.type !== 'd');
  if (firstFile) {
    const cat = await rest.sessionCat(NS, sess, firstFile.name);
    const shown = await agentDetail.sessionOpenFile(sess, firstFile.name);
    if (shown === null) fail(`Files tab did not render the content of ${firstFile.name}`);
    equal(shown.replace(/\n+$/, ''), String(cat).replace(/\n+$/, ''), `file content ${firstFile.name} UI vs API /cat`);
  }
});
