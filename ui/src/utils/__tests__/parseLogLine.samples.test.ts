import { describe, it, expect } from 'vitest';
import { parseLogLine, parseLogText } from '../parseLogLine';

// Representative log lines taken from the emitters (controller-runtime
// reconcile, the operator event recorder, the server, and every component the
// agent daemon writes). For each sample, every column that exists in the line
// must be filled. These mirror what `kubectl logs` shows for the agents and
// the control plane.

interface SingleSample {
  name: string;
  raw: string;
  expect: {
    time?: string;
    level?: string;
    component?: string;
    object?: string;
    text?: string;
    // Fields that must be present in the key=value tail.
    fields?: Record<string, unknown>;
  };
}

const SINGLE_SAMPLES: SingleSample[] = [
  {
    name: 'controller reconcile (verbosity Level(-2), object under the kind key)',
    raw: JSON.stringify({
      level: 'Level(-2)',
      ts: '2026-12-24T10:00:00.000Z',
      msg: 'Reconciling',
      controller: 'agent',
      controllerGroup: 'kubeadp.io',
      controllerKind: 'Agent',
      Agent: 'default/agent-alpha',
      namespace: 'default',
      name: 'agent-alpha',
      reconcileID: 'abc123',
    }),
    expect: {
      time: '2026-12-24T10:00:00.000Z',
      level: 'debug',
      component: 'agent',
      object: 'default/agent-alpha',
      text: 'Reconciling',
      fields: { reconcileID: 'abc123' },
    },
  },
  {
    name: 'operator event line (object is an ObjectReference)',
    raw: JSON.stringify({
      level: 'info',
      ts: '2026-12-24T10:00:01.000Z',
      logger: 'events',
      msg: 'agent updated',
      type: 'Normal',
      object: {
        metadata: { creationTimestamp: null },
        kind: 'Agent',
        namespace: 'default',
        name: 'agent-alpha',
        apiVersion: 'kubeadp.io/v1alpha1',
      },
      action: 'Update',
      reason: 'UpdateApplied',
    }),
    expect: {
      time: '2026-12-24T10:00:01.000Z',
      level: 'info',
      component: 'events',
      object: 'default/agent-alpha',
      text: 'agent updated',
      fields: { type: 'Normal', action: 'Update', reason: 'UpdateApplied' },
    },
  },
  {
    name: 'server request line',
    raw: JSON.stringify({
      level: 'info',
      ts: '2026-12-24T10:00:02.000Z',
      logger: 'server',
      msg: 'request',
      method: 'GET',
      path: '/api/v1/jobs',
      status: 200,
      bytes: 123,
      duration: '1.2ms',
      requestId: 'r-7',
    }),
    expect: {
      time: '2026-12-24T10:00:02.000Z',
      level: 'info',
      component: 'server',
      text: 'request',
      fields: { method: 'GET', path: '/api/v1/jobs', status: 200, bytes: 123, duration: '1.2ms', requestId: 'r-7' },
    },
  },
  {
    name: 'daemon worker line (job, engine, pid)',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:03.000Z',
      level: 'info',
      component: 'worker',
      job: 'wrk-job-101',
      engine: 'opencode',
      pid: 123,
      message: 'job started',
    }),
    expect: {
      time: '2026-12-24T10:00:03.000Z',
      level: 'info',
      component: 'worker',
      object: 'wrk-job-101',
      text: 'job started',
      fields: { engine: 'opencode', pid: 123 },
    },
  },
  {
    name: 'daemon supervisor line (no object)',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:04.000Z',
      level: 'info',
      component: 'supervisor',
      message: 'session state synced',
    }),
    expect: {
      time: '2026-12-24T10:00:04.000Z',
      level: 'info',
      component: 'supervisor',
      text: 'session state synced',
    },
  },
  {
    name: 'daemon hindsight line (session)',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:05.000Z',
      level: 'info',
      component: 'hindsight',
      session: 'sess-main',
      message: 'recording turn',
    }),
    expect: {
      time: '2026-12-24T10:00:05.000Z',
      level: 'info',
      component: 'hindsight',
      object: 'sess-main',
      text: 'recording turn',
    },
  },
  {
    name: 'daemon a2a line (job)',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:06.000Z',
      level: 'info',
      component: 'a2a',
      job: 'wrk-job-101',
      message: 'task submitted',
    }),
    expect: {
      time: '2026-12-24T10:00:06.000Z',
      level: 'info',
      component: 'a2a',
      object: 'wrk-job-101',
      text: 'task submitted',
    },
  },
  {
    name: 'daemon repo-sync line',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:07.000Z',
      level: 'info',
      component: 'repo-sync',
      message: 'cloned repository',
    }),
    expect: {
      time: '2026-12-24T10:00:07.000Z',
      level: 'info',
      component: 'repo-sync',
      text: 'cloned repository',
    },
  },
  {
    name: 'daemon gc line',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:08.000Z',
      level: 'info',
      component: 'gc',
      message: 'cleaned old worktrees',
    }),
    expect: {
      time: '2026-12-24T10:00:08.000Z',
      level: 'info',
      component: 'gc',
      text: 'cleaned old worktrees',
    },
  },
  {
    name: 'daemon http line',
    raw: JSON.stringify({
      time: '2026-12-24T10:00:09.000Z',
      level: 'info',
      component: 'http',
      method: 'POST',
      path: '/api/v1/jobs',
      status: 202,
      message: 'job created',
    }),
    expect: {
      time: '2026-12-24T10:00:09.000Z',
      level: 'info',
      component: 'http',
      text: 'job created',
      fields: { method: 'POST', path: '/api/v1/jobs', status: 202 },
    },
  },
];

describe('log line samples (every present column is filled)', () => {
  for (const sample of SINGLE_SAMPLES) {
    it(sample.name, () => {
      const row = parseLogLine(sample.raw, 0);
      const e = sample.expect;
      if (e.time !== undefined) expect(row.time).toBe(e.time);
      if (e.level !== undefined) expect(row.level).toBe(e.level);
      if (e.component !== undefined) expect(row.component).toBe(e.component);
      if (e.object !== undefined) expect(row.object).toBe(e.object);
      if (e.text !== undefined) expect(row.text).toBe(e.text);
      if (e.object === undefined) expect(row.object).toBeUndefined();
      if (e.fields) {
        for (const [k, v] of Object.entries(e.fields)) {
          expect(row.fields?.[k], `field ${k}`).toEqual(v);
        }
      }
    });
  }
});

describe('non-JSON lines take the time and level of the line before', () => {
  const block = [
    JSON.stringify({
      time: '2026-12-24T10:00:10.000Z',
      level: 'error',
      component: 'worker',
      job: 'wrk-job-101',
      message: 'fetch failed',
    }),
    'Error: fetch failed',
    '    at async doFetch (file:///opt/agent/runner.js:10:5)',
  ].join('\n');

  it('groups the stack trace with the entry that started it', () => {
    const rows = parseLogText(block);
    expect(rows).toHaveLength(3);
    expect(rows[0].level).toBe('error');
    expect(rows[0].object).toBe('wrk-job-101');
    expect(rows[0].text).toBe('fetch failed');
    // The two non-JSON lines inherit the time and level of the line above.
    expect(rows[1].time).toBe('2026-12-24T10:00:10.000Z');
    expect(rows[1].level).toBe('error');
    expect(rows[1].text).toBe('Error: fetch failed');
    expect(rows[2].time).toBe('2026-12-24T10:00:10.000Z');
    expect(rows[2].level).toBe('error');
  });
});
