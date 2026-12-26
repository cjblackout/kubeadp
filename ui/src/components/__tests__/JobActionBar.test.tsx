import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import JobActionBar from '../JobActionBar';

function renderBar(workerStatus: string) {
  window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ToastProvider>
        <JobActionBar namespace="ns" name="j" isCompleted workerStatus={workerStatus} />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

/** Opens the menu and returns the names of its items. */
function openActions(): string[] {
  fireEvent.click(screen.getByRole('button', { name: 'Actions' }));
  return screen.getAllByRole('menuitem').map((i) => i.textContent ?? '');
}

function choose(name: string) {
  openActions();
  fireEvent.click(screen.getByRole('menuitem', { name }));
}

function lastRequest(): string {
  const fetchMock = window.fetch as unknown as ReturnType<typeof vi.fn>;
  const calls = fetchMock.mock.calls;
  return (calls[calls.length - 1][1] as RequestInit).body as string;
}

describe('JobActionBar retry', () => {
  it('requires a follow-up prompt for a job that finished successfully', () => {
    renderBar('done');
    choose('Retry');
    const submit = screen.getByText('Submit') as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    expect(screen.getByText(/needs a follow-up prompt/i)).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText('Enter text...'), { target: { value: 'continue' } });
    expect(submit.disabled).toBe(false);
  });

  it('allows an empty retry for a failed job', () => {
    renderBar('failed');
    choose('Retry');
    expect((screen.getByText('Submit') as HTMLButtonElement).disabled).toBe(false);
  });

  it('hides worker actions when unbound or lost', () => {
    window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    const { rerender } = render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByRole('button', { name: 'Actions' })).toBeDisabled();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="lost" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    // A lost job shows no error banner here (the lost explanation lives in the
    // Worker Job panel) and must not call any worker endpoint.
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByRole('button', { name: 'Actions' })).toBeDisabled();
    expect(screen.getByTitle(/Run actions are unavailable/i)).toBeInTheDocument();
  });

  it('gates Pause and Resume by worker status', () => {
    window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    const { rerender } = render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="running" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    let items = openActions();
    expect(items).toContain('Pause');
    expect(items).not.toContain('Resume');
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' });

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="paused" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    items = openActions();
    expect(items).toContain('Resume');
    expect(items).not.toContain('Pause');
  });

  it('exports directly (no commit message) when the job has no uncommitted changes', async () => {
    const calls: string[] = [];
    window.fetch = vi.fn(async (input: any) => {
      calls.push(String(input));
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="done" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    choose('Export');
    await waitFor(() => expect(calls.length).toBe(1));
    expect(calls[0]).toContain('/export');
    expect(calls[0]).not.toContain('message=');
  });

  it('prompts for a commit message when the job has uncommitted changes and exports with ?message=', async () => {
    const calls: string[] = [];
    window.fetch = vi.fn(async (input: any) => {
      calls.push(String(input));
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="done" hasUncommitted />
        </ToastProvider>
      </QueryClientProvider>,
    );
    choose('Export');
    expect(screen.getByText(/uncommitted changes/i)).toBeTruthy();
    const textarea = screen.getByPlaceholderText('Commit message') as HTMLTextAreaElement;
    expect(textarea.value).toBe('Export j');
    fireEvent.change(textarea, { target: { value: 'export my work' } });
    fireEvent.click(screen.getByText('Submit'));
    await waitFor(() => expect(calls.length).toBe(1));
    expect(calls[0]).toContain('/export');
    expect(calls[0]).toContain('message=');
    expect(new URLSearchParams(calls[0].split('?')[1] ?? '').get('message')).toBe('export my work');
  });
});

describe('JobActionBar retry compact', () => {
  function renderBarCompact(compactBeforeRetry: boolean, workerStatus = 'done') {
    window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" isCompleted workerStatus={workerStatus} compactBeforeRetry={compactBeforeRetry} />
        </ToastProvider>
      </QueryClientProvider>,
    );
  }

  it('presets the checkbox to the effective value', async () => {
    renderBarCompact(false);
    choose('Retry');
    fireEvent.change(screen.getByPlaceholderText('Enter text...'), { target: { value: 'continue' } });
    fireEvent.click(screen.getByText('Submit'));
    await waitFor(() => expect((window.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls.length).toBe(1));
    const body = JSON.parse(lastRequest());
    // Effective value is false, the checkbox is preset to false, so compact is
    // not sent (unchanged).
    expect(body).not.toHaveProperty('compact');
  });

  it('sends compact when the user changes it away from the effective value', async () => {
    renderBarCompact(true);
    choose('Retry');
    fireEvent.change(screen.getByPlaceholderText('Enter text...'), { target: { value: 'continue' } });
    fireEvent.click(screen.getByText('Compact First'));
    fireEvent.click(screen.getByText('Submit'));
    await waitFor(() => expect((window.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls.length).toBe(1));
    const body = JSON.parse(lastRequest());
    expect(body.compact).toBe(false);
  });
});
