import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import FilesViewer from '../FilesViewer';

afterEach(() => vi.restoreAllMocks());

function mockWorker() {
  const calls: string[] = [];
  window.fetch = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    calls.push(url);
    if (url.includes('/files') && url.includes('path=sub')) {
      return new Response(JSON.stringify([{ name: 'inner.txt', type: 'f', size: 2 }]), { status: 200 });
    }
    if (url.includes('/files')) {
      return new Response(
        JSON.stringify([
          { name: 'hello.txt', type: 'f', size: 6 },
          { name: 'sub', type: 'd', size: 4096 },
        ]),
        { status: 200 },
      );
    }
    if (url.includes('/cat')) return new Response('file body', { status: 200 });
    return new Response('{}', { status: 404 });
  }) as unknown as typeof fetch;
  return calls;
}

function renderViewer(kind: 'jobs' | 'agentsessions' = 'jobs') {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <FilesViewer kind={kind} namespace="ns" name="j" />
    </QueryClientProvider>,
  );
}

describe('FilesViewer', () => {
  it('lists the entries the worker reports, directories first, and opens a file', async () => {
    const calls = mockWorker();
    renderViewer();
    const dir = await screen.findByText('sub/');
    const file = await screen.findByText('hello.txt');
    // directories come before files
    expect(dir.compareDocumentPosition(file) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(file);
    await waitFor(() => expect(screen.getByText('file body')).toBeTruthy());
    expect(calls.some((u) => u.includes('/cat') && u.includes('path=hello.txt'))).toBe(true);
  });

  it('reads the folder of a session', async () => {
    const calls = mockWorker();
    renderViewer('agentsessions');
    fireEvent.click(await screen.findByText('hello.txt'));
    await screen.findByText('file body');
    expect(calls.every((u) => u.includes('/namespaces/ns/agentsessions/j/'))).toBe(true);
  });

  it('descends into a directory and goes back up', async () => {
    const calls = mockWorker();
    renderViewer();
    fireEvent.click(await screen.findByText('sub/'));
    await screen.findByText('inner.txt');
    expect(calls.some((u) => u.includes('/files') && u.includes('path=sub'))).toBe(true);
    fireEvent.click(screen.getByLabelText('Up one directory'));
    await screen.findByText('hello.txt');
  });

  it('says so when the worktree is empty', async () => {
    window.fetch = vi.fn(async () => new Response('[]', { status: 200 })) as unknown as typeof fetch;
    renderViewer();
    await screen.findByText('No files found');
  });
});
