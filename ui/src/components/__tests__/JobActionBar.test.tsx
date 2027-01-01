import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import JobActionBar, { newFiles } from '../JobActionBar';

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
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(screen.getByRole('alert')).toHaveTextContent('A prompt is required');
    expect(window.fetch).not.toHaveBeenCalled();
  });

  it('allows an empty retry for a failed job', async () => {
    renderBar('failed');
    choose('Retry');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(window.fetch).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('forks with the prompt that was typed, or with the one of the job', async () => {
    renderBar('done');
    choose('Fork');
    expect(screen.getByRole('dialog')).toHaveTextContent('Default: the prompt of this job.');
    fireEvent.click(screen.getByRole('button', { name: 'Fork' }));
    await waitFor(() => expect(lastRequest()).toBe('{}'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    choose('Fork');
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'Try another way' } });
    fireEvent.click(screen.getByRole('button', { name: 'Fork' }));
    await waitFor(() => expect(JSON.parse(lastRequest())).toEqual({ prompt: 'Try another way' }));
  });

  it('resumes with the prompt that was typed', async () => {
    renderBar('paused');
    choose('Resume');
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'Second part' } });
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }));
    await waitFor(() => expect(JSON.parse(lastRequest())).toEqual({ prompt: 'Second part' }));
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
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' });

    // An interrupted job keeps its slot and continues via Message/Retry: Pause
    // is refused (the attempt is over) and Resume is paused-only, so neither
    // shows, but Message and Retry remain available to continue the turn.
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="interrupted" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    items = openActions();
    expect(items).not.toContain('Pause');
    expect(items).not.toContain('Resume');
    expect(items).toContain('Message');
    expect(items).toContain('Retry');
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
    const textarea = screen.getByLabelText(/^Commit Message/) as HTMLTextAreaElement;
    expect(textarea.value).toBe('Export j');
    fireEvent.change(textarea, { target: { value: 'export my work' } });
    fireEvent.click(screen.getByRole('button', { name: 'Commit and Export' }));
    await waitFor(() => expect(calls.length).toBe(1));
    expect(calls[0]).toContain('/export');
    expect(calls[0]).toContain('message=');
    expect(new URLSearchParams(calls[0].split('?')[1] ?? '').get('message')).toBe('export my work');
  });
});

describe('JobActionBar delete new files', () => {
  it('reads the created files from the change list', () => {
    expect(newFiles('A     51  notes/plan.md\nM    120  README.md\nA      3  a b.txt\n')).toEqual(['notes/plan.md', 'a b.txt']);
  });

  it('offers the files the job created and sends the chosen ones', async () => {
    window.fetch = vi.fn(async (input: RequestInfo | URL) =>
      String(input).includes('/diff') ? new Response('A  51  notes/plan.md\nA  9  tmp.log\n') : new Response('{}', { status: 200 }),
    ) as unknown as typeof fetch;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" isCompleted jobId="j1" workerStatus="done" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    choose('Delete Untracked Files');
    fireEvent.click(await screen.findByLabelText('tmp.log'));
    fireEvent.click(screen.getByRole('button', { name: 'Delete 1 File' }));
    await waitFor(() => expect(lastRequest()).toBe('{"files":["tmp.log"]}'));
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
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'continue' } });
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect((window.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls.length).toBe(1));
    const body = JSON.parse(lastRequest());
    // Effective value is false, the checkbox is preset to false, so compact is
    // not sent (unchanged).
    expect(body).not.toHaveProperty('compact');
  });

  it('sends compact when the user changes it away from the effective value', async () => {
    renderBarCompact(true);
    choose('Retry');
    fireEvent.change(screen.getByLabelText(/^Prompt/), { target: { value: 'continue' } });
    fireEvent.click(screen.getByText('Compact Before Retry'));
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect((window.fetch as unknown as ReturnType<typeof vi.fn>).mock.calls.length).toBe(1));
    const body = JSON.parse(lastRequest());
    expect(body.compact).toBe(false);
  });
});
