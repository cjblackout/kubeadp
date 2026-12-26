import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import api from '../../api/client';
import SessionShareDialog from '../SessionShareDialog';

describe('SessionShareDialog', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('enables a read-only share link', async () => {
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({ enabled: false, active: false, readOnly: true });
    const updateSpy = vi.spyOn(api, 'updateSessionShare').mockResolvedValue({} as any);
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create Link' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Create Link' }));

    await waitFor(() =>
      expect(updateSpy).toHaveBeenCalledWith('default', 'sess-1', {
        enabled: true,
        readOnly: true,
        allowedIPs: [],
        expiresIn: '24h',
      }),
    );
  });

  it('saves settings without moving expiry when expiresIn is left empty', async () => {
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({
      enabled: true,
      active: true,
      readOnly: true,
      allowedIPs: [],
      path: '/s/tok-1',
      expiresAt: '2027-01-01T00:00:00Z',
    });
    const updateSpy = vi.spyOn(api, 'updateSessionShare').mockResolvedValue({} as any);
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Save Settings' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Save Settings' }));

    await waitFor(() =>
      expect(updateSpy).toHaveBeenCalledWith('default', 'sess-1', {
        enabled: true,
        readOnly: true,
        allowedIPs: [],
      }),
    );
  });

  it('copies the share link URL', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({
      enabled: true,
      active: true,
      readOnly: true,
      path: '/s/tok-copy',
    });
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    // After setup(): user-event installs its own clipboard.
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Copy Link' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Copy Link' }));

    expect(writeText).toHaveBeenCalledWith(`${window.location.origin}/s/tok-copy`);
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  it('asks for confirmation before allowing typing', async () => {
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({ enabled: true, active: true, readOnly: true, path: '/s/tok-1' });
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    const mode = await screen.findByLabelText('People With the Link Can');
    expect(mode).toHaveTextContent('Watch');

    await user.click(mode);
    await user.click(screen.getByRole('option', { name: 'Watch and Type' }));
    expect(screen.getByText('Everybody with the link can then type into this session terminal.')).toBeInTheDocument();
    const confirmBtn = screen.getByRole('button', { name: 'Allow Typing' });
    await user.click(confirmBtn);
    expect(mode).toHaveTextContent('Watch and Type');
  });

  it('confirms before disabling the share link', async () => {
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({ enabled: true, active: true, readOnly: true, path: '/s/tok-1' });
    const deleteSpy = vi.spyOn(api, 'deleteSessionShare').mockResolvedValue({} as any);
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete Link' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Delete Link' }));
    expect(deleteSpy).not.toHaveBeenCalled();

    const confirmDialog = screen.getByRole('alertdialog');
    await user.click(within(confirmDialog).getByRole('button', { name: 'Delete Link' }));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith('default', 'sess-1'));
  });

  it('shows an error alert when saving fails', async () => {
    vi.spyOn(api, 'getSessionShare').mockResolvedValue({ enabled: false, active: false, readOnly: true });
    vi.spyOn(api, 'updateSessionShare').mockRejectedValue(new Error('forbidden'));
    renderWithProviders(<SessionShareDialog namespace="default" sessionName="sess-1" open onClose={() => {}} />);

    const user = userEvent.setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create Link' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Create Link' }));

    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('forbidden'));
  });
});
