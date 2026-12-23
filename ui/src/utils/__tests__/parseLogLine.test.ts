import { describe, it, expect } from 'vitest';
import { parseLogLine, parseLogText } from '../parseLogLine';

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
