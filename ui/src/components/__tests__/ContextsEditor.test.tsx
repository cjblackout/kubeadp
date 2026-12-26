import { describe, it, expect, vi } from 'vitest';
import { screen, fireEvent } from '@testing-library/react';
import { renderWithProviders as render } from '../../test/utils';
import ContextsEditor, { cleanContextItem, validateContextDraft } from '../ContextsEditor';
import type { ContextItem } from '../../api/client';

describe('ContextsEditor', () => {
  it('renders the context table from items', () => {
    const items: ContextItem[] = [
      { type: 'Git', name: 'repo', mountPath: 'src', git: { repository: 'https://example.org/a.git' } },
      { type: 'Text', text: 'hello', mountPath: '' },
    ];
    render(<ContextsEditor items={items} onChange={() => {}} />);
    expect(screen.getByText('repo')).toBeInTheDocument();
    expect(screen.getByText(/https:\/\/example\.org\/a\.git/)).toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: /Edit/i }).length).toBe(2);
  });

  it('opens an add draft without adding to items until confirmed', () => {
    const onChange = vi.fn();
    render(<ContextsEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Context/i }));
    expect(onChange).not.toHaveBeenCalled();
    const cancels = screen.getAllByRole('button', { name: /Cancel/i });
    fireEvent.click(cancels[0]);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('round-trips a Git context through cleanContextItem unchanged', () => {
    const ctx: ContextItem = {
      type: 'Git',
      name: 'repo',
      mountPath: 'src',
      git: {
        repository: 'https://example.org/a.git',
        ref: 'main',
        depth: 1,
        secretRef: { name: 'git-creds' },
        sync: { enabled: true, interval: '300s', policy: 'HotReload' },
      },
    };
    expect(cleanContextItem(ctx)).toEqual(ctx);
  });

  it('drops empty optional fields in cleanContextItem', () => {
    const cleaned = cleanContextItem({
      type: 'Text',
      name: '  ',
      text: 'content',
      mountPath: ' ',
      fileMode: undefined,
    });
    expect(cleaned.name).toBeUndefined();
    expect(cleaned.mountPath).toBeUndefined();
    expect(cleaned.text).toBe('content');
  });

  it('validates required fields per type', () => {
    expect(validateContextDraft({ type: 'Git', git: { repository: '' }, mountPath: '' }, null, []).length).toBeGreaterThan(0);
    expect(
      validateContextDraft(
        { type: 'Git', git: { repository: 'https://example.org/a.git' }, mountPath: 'src' },
        null,
        [],
      ),
    ).toEqual([]);
    expect(validateContextDraft({ type: 'Text', text: '  ' }, null, []).length).toBeGreaterThan(0);
    expect(validateContextDraft({ type: 'URL', url: { source: 'not a url' } }, null, []).length).toBeGreaterThan(0);
    expect(validateContextDraft({ type: 'URL', url: { source: 'https://x.dev/a' } }, null, [])).toEqual([]);
  });

  it('detects duplicate names', () => {
    const existing: ContextItem[] = [{ type: 'Text', name: 'notes', text: 'x' }];
    const errors = validateContextDraft({ type: 'Text', name: 'notes', text: 'y' }, null, existing);
    expect(errors.join(' ')).toMatch(/already exists/i);
  });
});
