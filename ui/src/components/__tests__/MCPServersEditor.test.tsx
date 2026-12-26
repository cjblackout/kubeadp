import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import MCPServersEditor from '../MCPServersEditor';

const type = (label: RegExp | string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe('MCPServersEditor', () => {
  it('lists the servers', () => {
    render(<MCPServersEditor items={[{ name: 'fs', package: 'server-fs', args: ['--root', '/data'] }]} onChange={vi.fn()} />);
    expect(screen.getByText('fs')).toBeInTheDocument();
    expect(screen.getByText('--root /data')).toBeInTheDocument();
  });

  it('adds a server with arguments and variables; a comma stays part of its argument', () => {
    const onChange = vi.fn();
    render(<MCPServersEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: '+ Add MCP Server' }));
    type(/^Name/, 'fs');
    type(/^Package/, 'server-fs');
    type('Arguments', '--allow=a,b');
    fireEvent.click(screen.getByRole('button', { name: 'Add Argument' }));
    type('Variables', 'LEVEL=a=b');
    fireEvent.blur(screen.getByLabelText('Variables'));
    fireEvent.click(screen.getByRole('button', { name: 'Add MCP server' }));
    expect(onChange).toHaveBeenCalledWith([
      { name: 'fs', package: 'server-fs', args: ['--allow=a,b'], env: { LEVEL: 'a=b' } },
    ]);
  });

  it('names what is missing only after the first try', () => {
    const onChange = vi.fn();
    render(<MCPServersEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: '+ Add MCP Server' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    type('Variables', 'LEVEL');
    fireEvent.blur(screen.getByLabelText('Variables'));
    fireEvent.click(screen.getByRole('button', { name: 'Add MCP server' }));
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('Name is required.');
    expect(alert).toHaveTextContent('"LEVEL": write it as NAME=value.');
    expect(onChange).not.toHaveBeenCalled();
  });
});
