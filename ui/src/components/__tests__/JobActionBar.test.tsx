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

describe('JobActionBar retry', () => {
  it('requires a follow-up prompt for a job that finished successfully', () => {
    renderBar('done');
    fireEvent.click(screen.getByText('Retry'));
    const submit = screen.getByText('Submit') as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    expect(screen.getByText(/needs a follow-up prompt/i)).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText('Enter text...'), { target: { value: 'continue' } });
    expect(submit.disabled).toBe(false);
  });

  it('allows an empty retry for a failed job', () => {
    renderBar('failed');
    fireEvent.click(screen.getByText('Retry'));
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
    expect(screen.queryByText('Retry')).toBeNull();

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
    expect(screen.getByText(/Worker actions are unavailable/i)).toBeInTheDocument();
    expect(screen.queryByText('Retry')).toBeNull();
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
    expect(screen.getByText('Pause')).toBeInTheDocument();
    expect(screen.queryByText('Resume')).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="paused" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByText('Resume')).toBeInTheDocument();
    expect(screen.queryByText('Pause')).toBeNull();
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
    fireEvent.click(screen.getByText('Export tar.gz'));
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
    fireEvent.click(screen.getByText('Export tar.gz'));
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
