import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import SandboxGrantsEditor from '../SandboxGrantsEditor';

describe('SandboxGrantsEditor', () => {
  it('renders stored paths and variables', () => {
    render(
      <SandboxGrantsEditor
        value={{ roPaths: ['/opt/tools'], rwPaths: ['/workspace/cache'], env: ['FOO'] }}
        onChange={() => {}}
      />,
    );
    expect(screen.getByText('/opt/tools')).toBeInTheDocument();
    expect(screen.getByText('/workspace/cache')).toBeInTheDocument();
    expect(screen.getByText('FOO')).toBeInTheDocument();
  });

  it('adds a read-only path and reports it through onChange', () => {
    const onChange = vi.fn();
    render(<SandboxGrantsEditor value={{}} onChange={onChange} />);
    const input = screen.getByPlaceholderText('/opt/tools');
    fireEvent.change(input, { target: { value: '/opt/bin' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onChange).toHaveBeenCalledWith({ roPaths: ['/opt/bin'] });
  });

  it('adds an environment variable with a prefix wildcard', () => {
    const onChange = vi.fn();
    render(<SandboxGrantsEditor value={{}} onChange={onChange} />);
    const input = screen.getByPlaceholderText('MY_VAR (a trailing * matches a prefix)');
    fireEvent.change(input, { target: { value: 'API_*' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onChange).toHaveBeenCalledWith({ env: ['API_*'] });
  });

  it('rejects invalid environment variable names', () => {
    render(<SandboxGrantsEditor value={{}} onChange={() => {}} />);
    const input = screen.getByPlaceholderText('MY_VAR (a trailing * matches a prefix)');
    fireEvent.change(input, { target: { value: '1BAD' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(screen.getByRole('alert')).toHaveTextContent('Must be an environment variable name');
  });
});
