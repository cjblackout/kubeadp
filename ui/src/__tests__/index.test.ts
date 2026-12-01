import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

const renderSpy = vi.fn();
const createRootSpy = vi.fn(() => ({ render: renderSpy }));
let resolveSession: (() => void) | null = null;
const loadSessionSpy = vi.fn(
  () =>
    new Promise<void>((resolve) => {
      resolveSession = resolve;
    }),
);

vi.mock('react-dom/client', () => ({
  createRoot: createRootSpy,
}));

vi.mock('../auth', () => ({
  consumeFragmentToken: vi.fn(),
  installAuthFetch: vi.fn(),
  loadSession: loadSessionSpy,
}));

vi.mock('../App', () => ({
  default: () => null,
}));

describe('startApp startup sequencing', () => {
  beforeEach(() => {
    renderSpy.mockClear();
    createRootSpy.mockClear();
    loadSessionSpy.mockClear();
    resolveSession = null;
    document.body.innerHTML = '';
  });

  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('awaits loadSession() before rendering the app', async () => {
    const { startApp } = await import('../index');
    const rootEl = document.createElement('div');
    rootEl.id = 'root';
    document.body.appendChild(rootEl);

    const startPromise = startApp();
    // Flush microtasks; loadSession is still pending so render must not have been called yet.
    await Promise.resolve();
    expect(loadSessionSpy).toHaveBeenCalledTimes(1);
    expect(renderSpy).not.toHaveBeenCalled();

    resolveSession?.();
    await startPromise;

    expect(createRootSpy).toHaveBeenCalledWith(rootEl);
    expect(renderSpy).toHaveBeenCalledTimes(1);
  });
});
