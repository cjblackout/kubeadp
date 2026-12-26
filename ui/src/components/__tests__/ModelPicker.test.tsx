// Copyright Contributors to the kubeadp project

import { fireEvent, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import api from '../../api/client';
import { renderWithProviders } from '../../test/utils';
import ModelPicker from '../ModelPicker';

function Harness({ onChange }: { onChange: (m: string) => void }) {
  const [model, setModel] = useState('');
  return (
    <ModelPicker
      id="m"
      namespace="default"
      agent="worker"
      value={model}
      onChange={(m) => {
        setModel(m);
        onChange(m);
      }}
    />
  );
}

describe('ModelPicker', () => {
  afterEach(() => vi.restoreAllMocks());

  it('lists the models of the agent', async () => {
    vi.spyOn(api, 'getAgentWorkerModels').mockResolvedValue([
      { id: 'claude-opus-5-5-low', name: 'Claude Opus 5.5 (Low)' },
      { id: 'gemini-helium-low', name: 'Gemini Helium (Low)' },
    ]);
    const onChange = vi.fn();
    renderWithProviders(<Harness onChange={onChange} />);
    const trigger = document.getElementById('m')!;
    await waitFor(() => expect(trigger).toBeEnabled());
    fireEvent.click(trigger);
    const option = await screen.findByText('Claude Opus 5.5 (Low) (claude-opus-5-5-low)');
    fireEvent.click(option);
    expect(onChange).toHaveBeenLastCalledWith('claude-opus-5-5-low');
  });

  it('takes a name when the agent cannot list its models', async () => {
    vi.spyOn(api, 'getAgentWorkerModels').mockRejectedValue(new Error('not signed in'));
    const onChange = vi.fn();
    renderWithProviders(<Harness onChange={onChange} />);
    const trigger = document.getElementById('m')!;
    await waitFor(() => expect(trigger).toBeEnabled());
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByText('Other...'));
    fireEvent.change(screen.getByLabelText('Model name'), { target: { value: 'own' } });
    expect(onChange).toHaveBeenLastCalledWith('own');
  });
});
