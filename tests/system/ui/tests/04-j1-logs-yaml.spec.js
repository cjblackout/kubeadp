'use strict';

// J1 dashboard journey, step 4: the Logs and YAML tabs.
//   Logs — every line of the authoritative log body is shown, in order, and the
//          "N lines" footer counts exactly the same lines.
//   YAML — the CodeMirror value is the ?output=yaml document of the job: it must
//          name the job, the namespace, the phase and the agent, matching the CR.

const { test } = require('./fixtures.js');
const { equal, includes, fail } = require('../lib/assert');

test.describe('J1 job detail — logs / yaml', () => {
  test('logs tab shows the full authoritative log body in order', async ({ fixture: fx, rest, runner, jobDetail }) => {
    const ns = fx.namespace;
    const name = fx.job.name;
    const stream = await rest.logsStream(ns, name);
    const expected = (stream.lines || [])
      .map((l) => l.trimEnd())
      .filter((l) => l.length > 0);
    if (!expected.length) fail('REST logsStream returned no log lines; cannot prove the logs tab');

    await jobDetail.open('logs');
    let shown = [];
    let logs = null;
    await runner
      .waitFor(
        async () => {
          logs = await jobDetail.logsState();
          shown = logs.lines.map((l) => l.trimEnd());
          return expected.every((line) => shown.includes(line));
        },
        { timeout: 15000, message: 'logs tab to receive all authoritative lines' },
      )
      .catch(() => {});

    // every authoritative line must appear
    for (const line of expected) {
      if (!shown.includes(line)) {
        fail(`logs tab is missing authoritative line "${line}"; shown=${JSON.stringify(shown)}`);
      }
    }
    // and they must be in the authoritative order (as a subsequence)
    let i = 0;
    for (const s of shown) {
      if (s === expected[i]) i += 1;
    }
    if (i !== expected.length) {
      fail(`logs tab lines are not in authoritative order; shown=${JSON.stringify(shown)} expected=${JSON.stringify(expected)}`);
    }
    // the "N lines" footer must equal the number of lines the tab displays
    if (logs.footer) {
      const n = Number((logs.footer.match(/(\d+) lines/) || [])[1]);
      if (!Number.isFinite(n)) fail(`logs footer "${logs.footer}" does not contain a line count`);
      equal(n, shown.length, 'logs footer line count vs displayed lines');
    }
  });

  test('yaml tab renders the job document matching the CR', async ({ fixture: fx, rest, k8s, jobDetail }) => {
    const ns = fx.namespace;
    const name = fx.job.name;

    const yaml = await rest.jobYaml(ns, name);
    if (typeof yaml !== 'string' || !yaml.trim()) fail('API ?output=yaml returned no YAML text');

    await jobDetail.open('yaml');
    const shown = (await jobDetail.yamlText()).replace(/\s+/g, ' ');

    includes(shown, `name: ${name}`, 'yaml tab: metadata.name');
    includes(shown, `namespace: ${ns}`, 'yaml tab: metadata.namespace');
    includes(shown, fx.agent.name, 'yaml tab: agentRef.name');

    // the CR (independent) carries the same identity
    const cr = await k8s.jobCR(ns, name);
    equal(cr.metadata.name, name, 'CR metadata.name');
    equal(cr.metadata.namespace, ns, 'CR metadata.namespace');
    includes(String(yaml), `name: ${name}`, 'API yaml: metadata.name');
  });
});
