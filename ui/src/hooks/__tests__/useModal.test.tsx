import { useState } from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'vitest';
import { useModal } from '../useModal';

function Page() {
  const [open, setOpen] = useState(false);
  const ref = useModal<HTMLDivElement>(open, () => setOpen(false));
  return (
    <>
      <button onClick={() => setOpen(true)}>Open</button>
      {open && (
        <div ref={ref} role="dialog">
          <button>First</button>
          <input aria-label="Value" onKeyDown={(e) => e.key === 'Escape' && e.currentTarget.value && e.preventDefault()} />
          <button>Last</button>
        </div>
      )}
      <button>Behind</button>
    </>
  );
}

it('keeps the focus in the panel and gives it back', async () => {
  const user = userEvent.setup();
  render(<Page />);
  await user.click(screen.getByRole('button', { name: 'Open' }));
  expect(screen.getByLabelText('Value')).toHaveFocus();
  await user.tab();
  await user.tab();
  expect(screen.getByRole('button', { name: 'First' })).toHaveFocus();
  await user.tab({ shift: true });
  expect(screen.getByRole('button', { name: 'Last' })).toHaveFocus();

  // A control that used the key itself keeps the panel open.
  await user.type(screen.getByLabelText('Value'), 'x{Escape}');
  expect(screen.getByRole('dialog')).toBeInTheDocument();
  await user.clear(screen.getByLabelText('Value'));
  await user.keyboard('{Escape}');
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Open' })).toHaveFocus();
});
