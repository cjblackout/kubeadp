import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { ErrorState } from '../ErrorState';
import { ApiError } from '../../api/client';

describe('ErrorState', () => {
  it('renders the request id with a copy button when ApiError carries one', () => {
    const err = new ApiError(500, 'Internal failure', 'internal', 'req-abc-123');
    render(<ErrorState error={err} resource="Job" />);
    expect(screen.getByText('Request ID:')).toBeInTheDocument();
    expect(screen.getByText('req-abc-123')).toBeInTheDocument();
    expect(screen.getByTitle('Copy Request ID')).toBeInTheDocument();
  });

  it('omits the request id row when absent', () => {
    const err = new ApiError(500, 'Internal failure', 'internal');
    render(<ErrorState error={err} resource="Job" />);
    expect(screen.queryByText('Request ID:')).not.toBeInTheDocument();
  });
});
