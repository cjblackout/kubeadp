import React, { useState } from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { AdvancedWorkerFields, AdvancedWorkerValue } from '../AdvancedAgentConfig';

function Harness({ initial }: { initial: AdvancedWorkerValue }) {
  const [value, setValue] = useState(initial);
  return <AdvancedWorkerFields value={value} onChange={setValue} />;
}

describe('AdvancedWorkerFields hindsight API key', () => {
  it('reveals the Secret Name and Key inputs when "Reference a secret" is selected', () => {
    const onChange = vi.fn();
    render(<AdvancedWorkerFields value={{ hindsight: {} }} onChange={onChange} />);

    // No secret stored: the name input is hidden.
    expect(screen.queryByLabelText('Secret Name')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Hindsight API key sources' }));
    fireEvent.click(screen.getByRole('option', { name: 'Reference a secret' }));

    const nameInput = screen.getByLabelText('Secret Name') as HTMLInputElement;
    expect(nameInput).toBeInTheDocument();
    expect(nameInput.value).toBe('');
    expect(screen.getByLabelText('Key')).toBeInTheDocument();

    fireEvent.change(nameInput, { target: { value: 'hindsight-key' } });
    expect(onChange).toHaveBeenLastCalledWith({
      hindsight: { apiKeySecretRef: { name: 'hindsight-key' } },
    });
  });

  it('starts in secret mode for a stored secret, keeps edits, and clears on "No secret"', () => {
    render(
      <Harness
        initial={{ hindsight: { apiKeySecretRef: { name: 'hindsight-key', key: 'token' } } }}
      />,
    );

    // The stored secret is visible pre-filled.
    const nameInput = screen.getByLabelText('Secret Name') as HTMLInputElement;
    expect(nameInput.value).toBe('hindsight-key');

    // Edits propagate through the parent state.
    const keyInput = screen.getByLabelText('Key') as HTMLInputElement;
    fireEvent.change(keyInput, { target: { value: 'rotated' } });
    expect((screen.getByLabelText('Key') as HTMLInputElement).value).toBe('rotated');
    expect((screen.getByLabelText('Secret Name') as HTMLInputElement).value).toBe('hindsight-key');

    // Selecting "No secret" hides the inputs again.
    fireEvent.click(screen.getByRole('button', { name: 'Hindsight API key sources' }));
    fireEvent.click(screen.getByRole('option', { name: 'No secret' }));
    expect(screen.queryByLabelText('Secret Name')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Key')).not.toBeInTheDocument();
  });
});
