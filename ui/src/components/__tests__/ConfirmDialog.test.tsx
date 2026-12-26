import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ConfirmDialog from '../ConfirmDialog';

describe('ConfirmDialog', () => {
  const defaultProps = {
    open: true,
    title: 'Delete Item',
    message: 'Are you sure you want to delete this?',
    onConfirm: vi.fn(),
    onCancel: vi.fn(),
  };

  it('renders nothing when open is false', () => {
    const { container } = render(<ConfirmDialog {...defaultProps} open={false} />);
    expect(container.firstChild).toBeNull();
  });

  it('renders title and message when open', () => {
    render(<ConfirmDialog {...defaultProps} />);
    expect(screen.getByText('Delete Item')).toBeInTheDocument();
    expect(screen.getByText('Are you sure you want to delete this?')).toBeInTheDocument();
  });

  it('renders default button labels', () => {
    render(<ConfirmDialog {...defaultProps} />);
    expect(screen.getByText('Confirm')).toBeInTheDocument();
    expect(screen.getByText('Cancel')).toBeInTheDocument();
  });

  it('renders custom button labels', () => {
    render(<ConfirmDialog {...defaultProps} confirmLabel="Yes, Delete" cancelLabel="No, Keep" />);
    expect(screen.getByText('Yes, Delete')).toBeInTheDocument();
    expect(screen.getByText('No, Keep')).toBeInTheDocument();
  });

  it('calls onConfirm when confirm button is clicked', () => {
    const onConfirm = vi.fn();
    render(<ConfirmDialog {...defaultProps} onConfirm={onConfirm} />);
    fireEvent.click(screen.getByText('Confirm'));
    expect(onConfirm).toHaveBeenCalledOnce();
  });

  it('calls onCancel when cancel button is clicked', () => {
    const onCancel = vi.fn();
    render(<ConfirmDialog {...defaultProps} onCancel={onCancel} />);
    fireEvent.click(screen.getByText('Cancel'));
    expect(onCancel).toHaveBeenCalledOnce();
  });

  it('cancels when the dialog receives a cancel event (Escape)', () => {
    const onCancel = vi.fn();
    const { container } = render(<ConfirmDialog {...defaultProps} onCancel={onCancel} />);
    const dialog = container.querySelector('dialog')!;
    fireEvent(dialog, new Event('cancel', { cancelable: true }));
    expect(onCancel).toHaveBeenCalledOnce();
  });

  it('does not cancel when busy', () => {
    const onCancel = vi.fn();
    const onConfirm = vi.fn();
    const { container } = render(<ConfirmDialog {...defaultProps} busy onCancel={onCancel} onConfirm={onConfirm} />);
    const dialog = container.querySelector('dialog')!;
    fireEvent(dialog, new Event('cancel', { cancelable: true }));
    expect(onCancel).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText('Working…'));
    expect(onConfirm).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText('Cancel'));
    expect(onCancel).not.toHaveBeenCalled();
  });

  it('applies danger variant styles to confirm button', () => {
    render(<ConfirmDialog {...defaultProps} variant="danger" />);
    const confirmButton = screen.getByText('Confirm');
    expect(confirmButton.className).toContain('bg-red-600');
  });

  it('applies warning variant styles to confirm button', () => {
    render(<ConfirmDialog {...defaultProps} variant="warning" />);
    const confirmButton = screen.getByText('Confirm');
    expect(confirmButton.className).toContain('bg-amber-600');
  });

  it('applies default variant styles to confirm button', () => {
    render(<ConfirmDialog {...defaultProps} variant="default" />);
    const confirmButton = screen.getByText('Confirm');
    expect(confirmButton.className).toContain('bg-primary-600');
  });

  it('marks the dialog as an alertdialog linked to its title and message', () => {
    const { container } = render(<ConfirmDialog {...defaultProps} />);
    const dialog = container.querySelector('dialog[role="alertdialog"]')!;
    expect(dialog).toBeInTheDocument();
    const title = container.querySelector<HTMLElement>(`#${dialog.getAttribute('aria-labelledby')!}`)!;
    const message = container.querySelector<HTMLElement>(`#${dialog.getAttribute('aria-describedby')!}`)!;
    expect(title.textContent).toBe('Delete Item');
    expect(message.textContent).toBe('Are you sure you want to delete this?');
  });

  it('shows an error below the message when provided', () => {
    render(<ConfirmDialog {...defaultProps} error="The server refused the request." />);
    expect(screen.getByRole('alert')).toHaveTextContent(
      'The server refused the request.',
    );
    // The message is still shown alongside the error.
    expect(screen.getByText('Are you sure you want to delete this?')).toBeInTheDocument();
  });

  it('focuses Cancel first for danger, Confirm otherwise', () => {
    const danger = render(<ConfirmDialog {...defaultProps} variant="danger" />);
    expect(screen.getByText('Cancel')).toHaveFocus();
    danger.unmount();

    render(<ConfirmDialog {...defaultProps} />);
    expect(screen.getByText('Confirm')).toHaveFocus();
  });

  it('restores focus to the opener when closed', () => {
    const opener = document.createElement('button');
    document.body.appendChild(opener);
    const { rerender } = render(<ConfirmDialog {...defaultProps} />);
    opener.focus();
    rerender(<ConfirmDialog {...defaultProps} open={false} />);
    expect(opener).toHaveFocus();
    opener.remove();
  });
});
