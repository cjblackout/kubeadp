import { useState } from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import api, { type CreatePersistenceConfig } from '../../api/client';
import { StorageSection, persistenceToSpec, type StorageSectionProps } from '../StorageSection';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return { ...actual, default: { ...actual.default, listStorageClasses: vi.fn() } };
});

function show(props: Partial<StorageSectionProps> = {}) {
  const onChange = vi.fn();
  function Form() {
    const [value, setValue] = useState<CreatePersistenceConfig>(props.value ?? {});
    return (
      <StorageSection
        namespace="default"
        {...props}
        value={value}
        onChange={(next) => {
          onChange(next);
          setValue(next);
        }}
      />
    );
  }
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Form />
    </QueryClientProvider>,
  );
  return onChange;
}

const byId = (id: string) => document.getElementById(id) as HTMLInputElement;
const standard = { name: 'standard', provisioner: 'rancher.io/local-path', default: true };

describe('StorageSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listStorageClasses).mockResolvedValue({ items: [standard] });
  });

  it('names the class of the cluster default', async () => {
    show();
    await waitFor(() => expect(byId('storage-sessions-class')).toHaveTextContent('Cluster Default (standard)'));
  });

  it('changes one field and leaves the others alone', () => {
    const onChange = show({ value: { sessions: { size: '1Gi' }, workspace: { size: '10Gi' } } });
    fireEvent.change(byId('storage-workspace-size'), { target: { value: '20Gi' } });
    expect(onChange).toHaveBeenLastCalledWith({ sessions: { size: '1Gi' }, workspace: { size: '20Gi' } });
    fireEvent.click(byId('storage-workspace-deletion-policy'));
    fireEvent.click(screen.getByRole('option', { name: 'Keep the volume' }));
    expect(onChange).toHaveBeenLastCalledWith({
      sessions: { size: '1Gi' },
      workspace: { size: '20Gi', deletionPolicy: 'Retain' },
    });
  });

  it('shows the values of the template and says so', () => {
    const onChange = show({ inherited: { workspace: { size: '50Gi', deletionPolicy: 'Retain' } } });
    expect(byId('storage-workspace-size').value).toBe('50Gi');
    expect(byId('storage-workspace-deletion-policy')).toHaveTextContent('Keep the volume');
    expect(screen.getAllByText('From the template.')).toHaveLength(2);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('keeps a stored storage class that no longer exists', async () => {
    show({ value: { workspace: { storageClassName: 'old' } } });
    await waitFor(() => expect(byId('storage-workspace-class')).toHaveTextContent('old (Not Found)'));
  });

  it('takes the class as text when the classes cannot be loaded', async () => {
    vi.mocked(api.listStorageClasses).mockRejectedValue(new Error('forbidden'));
    show({ value: { sessions: { storageClassName: 'manual' } } });
    await waitFor(() => expect(byId('storage-sessions-class').tagName).toBe('INPUT'));
    expect(byId('storage-sessions-class').value).toBe('manual');
    expect(screen.getAllByText(/could not be loaded: forbidden/)).toHaveLength(2);
  });

  it('fixes size and class of existing volumes, not their fate', () => {
    show({ volumesExist: true });
    expect(byId('storage-sessions-size')).toBeDisabled();
    expect(byId('storage-sessions-class')).toBeDisabled();
    expect(byId('storage-sessions-deletion-policy')).not.toBeDisabled();
  });
});

describe('persistenceToSpec', () => {
  it('writes the default fate only for a new object', () => {
    expect(persistenceToSpec(undefined, false)).toBeUndefined();
    expect(persistenceToSpec(undefined, true)).toMatchObject({
      sessions: { deletionPolicy: 'Delete' },
      workspace: { deletionPolicy: 'Delete' },
    });
  });

  it('moves the common policy of older objects to the volumes', () => {
    expect(persistenceToSpec({ deletionPolicy: 'Retain', workspace: { size: '5Gi' } }, false)).toMatchObject({
      sessions: { deletionPolicy: 'Retain' },
      workspace: { size: '5Gi', deletionPolicy: 'Retain' },
    });
  });
});
