import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import MCPServersEditor, {
  mcpRowToInput,
  mcpInputToRow,
  mcpRowsToInputs,
  mcpInputsToRows,
} from '../MCPServersEditor';
import type { MCPServerInput } from '../../api/client';
import { openAdvanced } from '../../test/forms';

describe('MCPServersEditor', () => {
  it('renders the server table from items', () => {
    const items: MCPServerInput[] = [
      { name: 'fs', package: '@modelcontextprotocol/server-filesystem', args: ['--root', '/data'] },
    ];
    render(<MCPServersEditor items={items} onChange={() => {}} />);
    expect(screen.getByText('fs')).toBeInTheDocument();
    expect(screen.getByText('@modelcontextprotocol/server-filesystem')).toBeInTheDocument();
    expect(screen.getByText('--root, /data')).toBeInTheDocument();
  });

  it('confirms a draft into items', () => {
    const onChange = vi.fn();
    render(<MCPServersEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: /\+ Add MCP Server/i }));
    fireEvent.change(screen.getByPlaceholderText('my-server'), { target: { value: 'fs' } });
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), {
      target: { value: '@modelcontextprotocol/server-filesystem' },
    });
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /Add mcp server/i }));
    expect(onChange).toHaveBeenCalledWith([
      { name: 'fs', package: '@modelcontextprotocol/server-filesystem' },
    ]);
  });

  it('keeps the draft open when the env is not valid JSON', () => {
    const onChange = vi.fn();
    render(<MCPServersEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: /\+ Add MCP Server/i }));
    fireEvent.change(screen.getByPlaceholderText('my-server'), { target: { value: 'fs' } });
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), { target: { value: 'pkg' } });
    openAdvanced();
    fireEvent.change(screen.getByPlaceholderText('{"KEY": "value"}'), { target: { value: 'nope' } });
    fireEvent.click(screen.getByRole('button', { name: /Add mcp server/i }));
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByText('Env must be valid JSON.')).toBeInTheDocument();
  });

  it('converts rows to inputs, splitting args and parsing env', () => {
    expect(
      mcpRowToInput({ name: ' a ', pkg: ' pkg ', args: '--port=8080, --root=/data', env: '{"K":"1"}' }),
    ).toEqual({ name: 'a', package: 'pkg', args: ['--port=8080', '--root=/data'], env: { K: '1' } });
  });

  it('drops invalid env JSON on conversion', () => {
    expect(mcpRowToInput({ name: 'a', pkg: 'p', args: '', env: 'not json' }).env).toBeUndefined();
  });

  it('round-trips inputs to rows and back', () => {
    const input: MCPServerInput = { name: 'fs', package: 'pkg', args: ['a', 'b'], env: { K: 'v' } };
    expect(mcpInputsToRows([input])[0]).toEqual({
      name: 'fs',
      pkg: 'pkg',
      args: 'a, b',
      env: JSON.stringify({ K: 'v' }, null, 2),
    });
    expect(mcpRowsToInputs(mcpInputsToRows([input]))[0]).toEqual(input);
  });

  it('maps an input without args or env to an empty row', () => {
    expect(mcpInputToRow({ name: 'fs', package: 'pkg' })).toEqual({
      name: 'fs',
      pkg: 'pkg',
      args: '',
      env: '',
    });
  });
});
