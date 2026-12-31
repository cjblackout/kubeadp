import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import ContextList from '../ContextList';
import type { ContextContentResponse, ContextInfo, ProjectEntry } from '../../api/client';

// Expands a context row by clicking its name (the row toggle), which skips
// links and buttons but fires on a plain cell.
function expand(name: string) {
  fireEvent.click(screen.getByText(name));
}

describe('ContextList', () => {
  it('shows a row and reveals inline Text content when expanded', () => {
    const contexts: ContextInfo[] = [
      { id: 'style', name: 'style', type: 'Text', text: 'Be concise.' },
    ];
    render(<ContextList contexts={contexts} />);
    expect(screen.getByText('style')).toBeInTheDocument();
    expect(screen.queryByText('Be concise.')).not.toBeInTheDocument();
    expand('style');
    expect(screen.getByText('Be concise.')).toBeInTheDocument();
  });

  it('loads ConfigMap content on demand using the context id', async () => {
    const loadContent = vi.fn().mockResolvedValue({
      type: 'ConfigMap',
      content: 'Rule one',
    } satisfies ContextContentResponse);
    const contexts: ContextInfo[] = [
      { id: 'rules', name: 'rules', type: 'ConfigMap', configMap: { name: 'rules-cm' } },
    ];
    render(<ContextList contexts={contexts} loadContent={loadContent} />);
    expand('rules');
    await waitFor(() => expect(loadContent).toHaveBeenCalledWith('rules'));
    await waitFor(() => expect(screen.getByText('Rule one')).toBeInTheDocument());
  });

  it('shows the error when content cannot be read (403)', async () => {
    const loadContent = vi.fn().mockRejectedValue(new Error('403 Forbidden'));
    const contexts: ContextInfo[] = [
      { id: 'secrets', name: 'secrets', type: 'ConfigMap', configMap: { name: 'secret-cm' } },
    ];
    render(<ContextList contexts={contexts} loadContent={loadContent} />);
    expand('secrets');
    await waitFor(() => expect(screen.getByText('403 Forbidden')).toBeInTheDocument());
  });

  it('shows the truncated note when content is cut at 1 MiB', async () => {
    const loadContent = vi.fn().mockResolvedValue({
      type: 'ConfigMap',
      content: 'x',
      truncated: true,
    } satisfies ContextContentResponse);
    const contexts: ContextInfo[] = [
      { id: 'big', name: 'big', type: 'ConfigMap', configMap: { name: 'big-cm' } },
    ];
    render(<ContextList contexts={contexts} loadContent={loadContent} />);
    expand('big');
    await waitFor(() => expect(screen.getByText('Truncated at 1 MiB')).toBeInTheDocument());
  });

  it('lists the files of a ConfigMap context', async () => {
    const loadContent = vi.fn().mockResolvedValue({
      type: 'ConfigMap',
      files: [
        { name: 'a.md', content: '# A' },
        { name: 'b.txt', content: 'B body' },
      ],
    } satisfies ContextContentResponse);
    const contexts: ContextInfo[] = [
      { id: 'docs', name: 'docs', type: 'ConfigMap', configMap: { name: 'docs-cm' } },
    ];
    render(<ContextList contexts={contexts} loadContent={loadContent} />);
    expand('docs');
    await waitFor(() => expect(screen.getByText('a.md')).toBeInTheDocument());
    expect(screen.getByText('b.txt')).toBeInTheDocument();
  });

  it('links the repository of a Git context where the host is known', () => {
    const contexts: ContextInfo[] = [
      {
        id: 'repo',
        name: 'repo',
        type: 'Git',
        git: { repository: 'https://github.com/org/repo.git', ref: 'main', path: 'src' },
      },
    ];
    render(<ContextList contexts={contexts} />);
    // Closed, a row shows the name and the type only.
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Type']);
    expect(screen.queryByRole('link')).not.toBeInTheDocument();
    expand('repo');
    const links = screen.getAllByRole('link', { name: 'https://github.com/org/repo.git' });
    expect(links.length).toBeGreaterThan(0);
    expect(links[0]).toHaveAttribute('href', 'https://github.com/org/repo/tree/main/src');
  });

  it('shows a worker repository without a matching context as a Workspace row', () => {
    const workerProjects: ProjectEntry[] = [
      { name: 'repo', source: 'https://github.com/x/y.git', path: '/workspace/projects/repo' },
    ];
    render(<ContextList contexts={[]} workerProjects={workerProjects} />);
    expand('repo');
    expect(screen.getByText('Workspace')).toBeInTheDocument();
  });
});
