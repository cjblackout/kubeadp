import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { openLogStreams } from '../logStreams';
import type { LogSourceOption } from '../logTypes';

const podSource: LogSourceOption = { id: 'pod:controller', label: 'Controller · controller', group: 'control', pod: 'controller' };
const agentSource: LogSourceOption = { id: 'agent:agent-a', label: 'agent-a', group: 'agents', agent: 'agent-a' };
const allAgents: LogSourceOption = { id: 'agent:all', label: 'All Agents', group: 'agents' };

const log = (content: string) => JSON.stringify({ type: 'log', content });

interface FakeInstance {
  url: string;
  onmessage: ((ev: { data: string }) => void) | null;
  onerror: (() => void) | null;
  close: ReturnType<typeof vi.fn>;
}

function makeEventSource() {
  const instances: FakeInstance[] = [];
  const FakeES = class {
    url: string;
    onmessage: ((ev: { data: string }) => void) | null = null;
    onerror: (() => void) | null = null;
    close = vi.fn();
    constructor(url: string) {
      this.url = url;
      instances.push(this);
    }
  };
  return {
    FakeES,
    instances,
    send: (es: FakeInstance, data: string) => es.onmessage?.({ data }),
    endStream: () => instances[instances.length - 1].onerror?.(),
  };
}

describe('openLogStreams', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('delivers only log events and dedupes a reconnect that replays the tail', async () => {
    const { FakeES, instances, send, endStream } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never },
    );
    expect(instances.length).toBe(1);
    send(instances[0], log('first line'));
    send(instances[0], log('second line'));
    send(instances[0], JSON.stringify({ type: 'done' }));
    expect(lines).toEqual(['first line', 'second line']);

    // The stream ends: reopen after the first backoff and replay the tail.
    endStream();
    await vi.advanceTimersByTimeAsync(1000);
    expect(instances.length).toBe(2);
    send(instances[1], log('first line'));
    send(instances[1], log('second line'));
    send(instances[1], log('third line'));
    endStream();
    expect(lines).toEqual(['first line', 'second line', 'third line']);
    close();
  });

  it('drops error events and passes through unstructured lines', async () => {
    const { FakeES, instances, send } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never },
    );
    send(instances[0], JSON.stringify({ type: 'error', message: 'boom' }));
    send(instances[0], 'plain raw line');
    expect(lines).toEqual(['plain raw line']);
    close();
  });

  it('reads the one-shot text and delivers every line', async () => {
    const { FakeES, instances } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: false, previous: false },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never, fetchSystemLogText: vi.fn().mockResolvedValue('a\n\nb\n') },
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(lines).toEqual(['a', 'b']);
    expect(instances.length).toBe(0);
    close();
  });

  it('warns when the agent has no pod', async () => {
    const { FakeES } = makeEventSource();
    const warnings: string[] = [];
    const close = openLogStreams(
      'ns',
      [agentSource],
      { live: true, previous: false },
      () => {},
      (w) => warnings.push(w),
      { eventSource: FakeES as never, getAgentPods: vi.fn().mockResolvedValue({ pods: [] }) },
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(warnings).toEqual(['Agent agent-a is not reachable.']);
    close();
  });

  it('expands All Agents into one stream per agent', async () => {
    const { FakeES, instances, send } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [allAgents],
      { live: true, previous: false, agents: ['a', 'b'] },
      (_s, raw) => lines.push(raw),
      undefined,
      {
        eventSource: FakeES as never,
        getAgentPods: vi.fn(async (_ns: string, name: string) => ({
          pods: [{ name: `${name}-0`, phase: 'Running', containers: ['kubeadp-agent'], ready: true, restarts: 0 }],
        })),
      },
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(instances.length).toBe(2);
    send(instances[0], log('from a'));
    send(instances[1], log('from b'));
    expect(lines).toEqual(['from a', 'from b']);
    close();
  });

  it('re-delivers a line that fell out of the dedup window on reconnect', async () => {
    const { FakeES, instances, send, endStream } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never },
    );
    for (let i = 0; i < 501; i++) send(instances[0], log(`line ${i}`));
    endStream();
    expect(lines).toHaveLength(501);
    await vi.advanceTimersByTimeAsync(1000);
    // The reopen replays the oldest line, which has been evicted from the window.
    send(instances[1], log('line 0'));
    expect(lines).toHaveLength(502);
    expect(lines[501]).toBe('line 0');
    close();
  });
});
