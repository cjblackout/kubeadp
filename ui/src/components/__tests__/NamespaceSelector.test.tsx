// Copyright Contributors to the kubeadp project

import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import NamespaceSelector from '../NamespaceSelector';

const open = (namespaces: string[]) => {
  const onChange = vi.fn();
  render(<NamespaceSelector value="__all__" onChange={onChange} namespaces={namespaces} allNamespacesValue="__all__" />);
  fireEvent.click(screen.getByRole('button', { name: /All Namespaces/ }));
  return { onChange, input: screen.getByRole('textbox', { name: 'Namespace name' }) };
};

describe('NamespaceSelector', () => {
  it('opens a namespace by name when the list of namespaces is not available', () => {
    const { onChange, input } = open([]);
    fireEvent.change(input, { target: { value: 'Team A' } });
    expect(screen.queryByRole('button', { name: /^Open/ })).not.toBeInTheDocument();
    fireEvent.change(input, { target: { value: 'team-a' } });
    fireEvent.click(screen.getByRole('button', { name: /^Open/ }));
    expect(onChange).toHaveBeenCalledWith('team-a');
  });

  it('selects the only match with Enter', () => {
    const { onChange, input } = open(['team-a', 'default']);
    fireEvent.change(input, { target: { value: 'team' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onChange).toHaveBeenCalledWith('team-a');
  });
});
