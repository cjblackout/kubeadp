import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it } from 'vitest';
import Choice, { choices } from '../Choice';
import ListEditor from '../ListEditor';

function Controlled({ initial = '', options }: { initial?: string; options: string[] }) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <Choice aria-label="Key" value={value} onChange={setValue} options={choices(options)} emptyLabel="All Keys" />
      <output>{value}</output>
    </>
  );
}

function List() {
  const [values, setValues] = useState<string[]>([]);
  return <ListEditor aria-label="Capabilities" values={values} onChange={setValues} options={choices(['ALL', 'KILL'])} />;
}

const pick = (control: string, option: string) => {
  fireEvent.click(screen.getByRole('button', { name: control }));
  fireEvent.click(screen.getByRole('option', { name: option }));
};

describe('Choice', () => {
  it('offers the known values and takes another one', () => {
    render(<Controlled options={['token', 'password']} />);
    pick('Key', 'password');
    expect(screen.getByRole('status')).toHaveTextContent('password');
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
    pick('Key', 'Other');
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'my-key' } });
    expect(screen.getByRole('status')).toHaveTextContent('my-key');
  });

  it('shows a stored value that is not listed', () => {
    render(<Controlled initial="old-key" options={['token']} />);
    expect(screen.getByRole('textbox')).toHaveValue('old-key');
  });

  it('is a text box when no values are known', () => {
    render(<Choice aria-label="Key" value="" onChange={() => {}} options={[]} />);
    expect(screen.getByRole('textbox', { name: 'Key' })).toBeInTheDocument();
  });

  it('adds listed values to a list once', () => {
    render(<List />);
    pick('Capabilities', 'KILL');
    fireEvent.click(screen.getByRole('button', { name: 'Capabilities' }));
    expect(screen.queryByRole('option', { name: 'KILL' })).not.toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'ALL' })).toBeInTheDocument();
  });
});
