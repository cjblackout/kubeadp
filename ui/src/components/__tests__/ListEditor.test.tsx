import React, { useState } from 'react';
import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ListEditor, {
  KeyedListEntry,
  groupKeyedEntries,
  buildKeyedEntries,
} from '../ListEditor';

function SimpleHarness({ initial = [] }: { initial?: string[] }) {
  const [values, setValues] = useState<string[]>(initial);
  return <ListEditor values={values} onChange={setValues} placeholder="Add dir" />;
}

function KeyedHarness({ initial = [] }: { initial?: KeyedListEntry<'path' | 'env'>[] }) {
  const [values, setValues] = useState<KeyedListEntry<'path' | 'env'>[]>(initial);
  return <ListEditor variant="keyed" values={values} onChange={setValues} />;
}

describe('ListEditor', () => {
  it('adds entries on Enter and button click, prevents empty/duplicate, and removes entries', () => {
    render(<SimpleHarness />);
    const input = screen.getByPlaceholderText('Add dir');
    const addBtn = screen.getByRole('button', { name: 'Add' });

    // An empty box adds nothing and is no mistake.
    fireEvent.click(addBtn);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    // Add via Enter
    fireEvent.change(input, { target: { value: '/opt/tools' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(screen.getByText('/opt/tools')).toBeInTheDocument();

    // Duplicate validation
    fireEvent.change(input, { target: { value: '/opt/tools' } });
    fireEvent.click(addBtn);
    expect(screen.getByRole('alert')).toHaveTextContent('Duplicate entry');

    // Remove entry
    fireEvent.click(screen.getByRole('button', { name: 'Remove /opt/tools' }));
    expect(screen.queryByText('/opt/tools')).not.toBeInTheDocument();
  });

  it('keeps a typed entry when the user leaves the box', () => {
    render(<SimpleHarness />);
    const input = screen.getByPlaceholderText('Add dir');
    fireEvent.change(input, { target: { value: '/opt/tools' } });
    fireEvent.blur(input);
    expect(screen.getByText('/opt/tools')).toBeInTheDocument();
    expect(input).toHaveValue('');
  });

  it('supports keyed variant with kind selector and helper mapping', () => {
    render(<KeyedHarness />);
    const input = screen.getByPlaceholderText('/opt/tools');
    fireEvent.change(input, { target: { value: '/data' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(screen.getByText('/data')).toBeInTheDocument();

    // Switch kind to Environment Variable
    fireEvent.click(screen.getByRole('button', { name: 'Entry kind' }));
    fireEvent.click(screen.getByRole('option', { name: 'Environment Variable' }));

    const envInput = screen.getByPlaceholderText('MY_ENV_VAR');
    fireEvent.change(envInput, { target: { value: 'API_KEY' } });
    fireEvent.keyDown(envInput, { key: 'Enter' });
    expect(screen.getByText('API_KEY')).toBeInTheDocument();
  });

  it('maps keyed entries to and from CR field groups', () => {
    const entries: KeyedListEntry<'path' | 'env'>[] = [
      { kind: 'path', value: '/opt/a' },
      { kind: 'env', value: 'FOO' },
      { kind: 'path', value: '/opt/b' },
    ];
    const grouped = groupKeyedEntries(entries);
    expect(grouped.path).toEqual(['/opt/a', '/opt/b']);
    expect(grouped.env).toEqual(['FOO']);

    const rebuilt = buildKeyedEntries(grouped);
    expect(rebuilt).toHaveLength(3);
  });
});
