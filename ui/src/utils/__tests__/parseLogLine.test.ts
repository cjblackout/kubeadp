import { describe, it, expect } from 'vitest';
import type { AgentSession, Job } from '../../api/client';
import { jobsById, linkRun, parseLogLine, parseLogText } from '../parseLogLine';

describe('parseLogLine', () => {
  it('maps a structured JSON line onto Time/Level/Component/Object/Text', () => {
    const line = JSON.stringify({
      ts: '2026-12-23T10:00:01.123Z',
      level: 'INFO',
      logger: 'controller.agent',
      msg: 'Reconciling agent',
      namespace: 'default',
      name: 'agent-alpha',
      requestId: 'r-1',
    });
    const row = parseLogLine(line, 0);
    expect(row.id).toBe('0');
    expect(row.time).toBe('2026-12-23T10:00:01.123Z');
    expect(row.level).toBe('info');
    expect(row.component).toBe('controller.agent');
    expect(row.object).toBe('default/agent-alpha');
    expect(row.text).toBe('Reconciling agent');
    expect(row.fields).toEqual({ requestId: 'r-1' });
  });

  it('treats a non-JSON line as plain text at info level', () => {
    const row = parseLogLine('plain text line', 3);
    expect(row.id).toBe('3');
    expect(row.level).toBe('info');
    expect(row.text).toBe('plain text line');
    expect(row.component).toBeUndefined();
    expect(row.object).toBeUndefined();
    expect(row.fields).toBeUndefined();
  });

  it('does not build an object when only one of namespace/name is present', () => {
    const row = parseLogLine(JSON.stringify({ level: 'info', msg: 'x', namespace: 'default' }), 0);
    expect(row.object).toBeUndefined();
    expect(row.text).toBe('x');
  });

  it('ignores reserved keys when collecting the extra fields', () => {
    const row = parseLogLine(
      JSON.stringify({ level: 'info', msg: 'm', logger: 'c', ts: 't', namespace: 'a', name: 'b' }),
      0,
    );
    expect(row.fields).toBeUndefined();
  });

  it('maps a structured daemon JSON line with component, job, session and message', () => {
    const jobRow = parseLogLine(
      JSON.stringify({
        time: '2026-12-24T01:02:03.456Z',
        level: 'info',
        component: 'worker',
        job: 'job-abc',
        message: 'job started',
        engine: 'opencode',
      }),
      1,
    );
    expect(jobRow.time).toBe('2026-12-24T01:02:03.456Z');
    expect(jobRow.level).toBe('info');
    expect(jobRow.component).toBe('worker');
    expect(jobRow.object).toBe('job-abc');
    expect(jobRow.text).toBe('job started');
    expect(jobRow.fields).toEqual({ engine: 'opencode' });

    const sessRow = parseLogLine(
      JSON.stringify({
        time: '2026-12-24T01:02:04.000Z',
        level: 'warn',
        component: 'supervisor',
        session: 'sess-1',
        message: 'restarting session',
      }),
      2,
    );
    expect(sessRow.object).toBe('sess-1');
    expect(sessRow.level).toBe('warn');
  });
});

describe('linkRun', () => {
  const jobs = jobsById([{ name: 'nightly', namespace: 'default', jobId: 'ab12' } as Job]);
  const sessions = [{ name: 'main', namespace: 'default', agentName: 'orch' } as AgentSession];
  const line = (run: object) => parseLogLine(JSON.stringify({ level: 'info', message: 'x', ...run }), 0);

  it('links a job id to the name of its Job', () => {
    expect(linkRun(line({ job: 'ab12' }), jobs, sessions).job).toEqual({ namespace: 'default', name: 'nightly' });
  });

  it('links a session', () => {
    expect(linkRun(line({ session: 'main' }), jobs, sessions).session?.name).toBe('main');
  });

  it('keeps an unknown run as text', () => {
    const row = linkRun(line({ job: 'gone' }), jobs, sessions);
    expect(row.job).toBeUndefined();
    expect(row.object).toBe('gone');
  });
});

describe('parseLogText', () => {
  it('splits a block of lines and drops blanks', () => {
    const rows = parseLogText('a\n\nb\n');
    expect(rows).toHaveLength(2);
    expect(rows[0].text).toBe('a');
    expect(rows[1].text).toBe('b');
  });

  it('returns empty for empty text', () => {
    expect(parseLogText('')).toEqual([]);
  });
});
