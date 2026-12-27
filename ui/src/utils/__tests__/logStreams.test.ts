import { ApiError } from '../../api/client';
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
      { live: true, previous: false, maxLines: 500 },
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
      { live: true, previous: false, maxLines: 500 },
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
      { live: false, previous: false, maxLines: 500 },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never, fetchSystemLogText: vi.fn().mockResolvedValue('a\n\nb\n') },
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(lines).toEqual(['a', 'b']);
    expect(instances.length).toBe(0);
    close();
  });

  it('names a missing right instead of an unreachable agent', async () => {
    const { FakeES } = makeEventSource();
    const warnings: string[] = [];
    const close = openLogStreams(
      'ns',
      [agentSource],
      { live: true, previous: false, maxLines: 500 },
      () => {},
      (w) => warnings.push(w),
      {
        eventSource: FakeES as never,
        getAgentPods: vi.fn().mockRejectedValue(new ApiError(403, 'cannot list resource "pods"')),
      },
    );
    await vi.advanceTimersByTimeAsync(0);
    expect(warnings).toEqual(['cannot list resource "pods"']);
    close();
  });

  it('warns when the agent has no pod', async () => {
    const { FakeES } = makeEventSource();
    const warnings: string[] = [];
    const close = openLogStreams(
      'ns',
      [agentSource],
      { live: true, previous: false, maxLines: 500 },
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
      { live: true, previous: false, maxLines: 500, agents: ['a', 'b'] },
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

  it('keeps lines that repeat in the log, also across a reconnect', async () => {
    const { FakeES, instances, send, endStream } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false, maxLines: 500 },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never },
    );
    const first = ['panic', 'frame', 'frame', 'panic', 'frame', 'frame'];
    first.forEach((l) => send(instances[0], log(l)));
    expect(lines).toEqual(first);
    endStream();
    await vi.advanceTimersByTimeAsync(1000);
    [...first, 'panic', 'frame'].forEach((l) => send(instances[1], log(l)));
    expect(lines).toEqual([...first, 'panic', 'frame']);
    close();
  });

  it('delivers everything when the reconnect has no overlap', async () => {
    const { FakeES, instances, send, endStream } = makeEventSource();
    const lines: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false, maxLines: 500 },
      (_s, raw) => lines.push(raw),
      undefined,
      { eventSource: FakeES as never },
    );
    send(instances[0], log('old'));
    endStream();
    await vi.advanceTimersByTimeAsync(1000);
    send(instances[1], log('new 1'));
    send(instances[1], log('new 2'));
    expect(lines).toEqual(['old', 'new 1', 'new 2']);
    close();
  });

  it('reconnects without limit after healthy connections and warns when it gives up', async () => {
    const { FakeES, instances, endStream } = makeEventSource();
    const allStopped: (boolean | undefined)[] = [];
    const warnings: string[] = [];
    const close = openLogStreams(
      'ns',
      [podSource],
      { live: true, previous: false, maxLines: 500 },
      () => {},
      (w, all) => {
        warnings.push(w);
        allStopped.push(all);
      },
      { eventSource: FakeES as never },
    );
    for (let i = 0; i < 10; i++) {
      await vi.advanceTimersByTimeAsync(60_000);
      endStream();
      await vi.advanceTimersByTimeAsync(1000);
    }
    expect(instances.length).toBe(11);
    expect(warnings).toEqual([]);
    for (let i = 0; i < 5; i++) {
      endStream();
      await vi.advanceTimersByTimeAsync(16_000);
    }
    expect(warnings).toHaveLength(1);
    expect(allStopped).toEqual([true]);
    close();
  });
});
