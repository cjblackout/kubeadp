import { describe, it, expect } from 'vitest';
import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useLocation } from 'react-router-dom';
import ResourceFilter from '../ResourceFilter';
import { renderWithProviders } from '../../test/utils';

function Url() {
  return <output>{decodeURIComponent(useLocation().search)}</output>;
}

const selects = [{ param: 'state', label: 'State', options: [{ value: 'Running', label: 'Running' }, { value: 'Failed', label: 'Failed' }] }];

function setup(entry = '/', props: React.ComponentProps<typeof ResourceFilter> = {}) {
  renderWithProviders(<><ResourceFilter {...props} /><Url /></>, { initialEntries: [entry] });
  return { user: userEvent.setup(), url: () => screen.getByRole('status').textContent };
}

describe('ResourceFilter', () => {
  it('has a name and a label field, and always Apply and Clear', () => {
    setup('/', { placeholder: 'Filter jobs' });
    expect(screen.getByPlaceholderText('Filter jobs')).toBeInTheDocument();
    expect(screen.getByPlaceholderText('Label selector (e.g. app=myapp)')).toBeInTheDocument();
    expect(screen.getByText('Apply')).toBeDisabled();
    expect(screen.getByText('Clear')).toBeDisabled();
  });

  it('leaves out the label field and dropdowns without options', () => {
    setup('/', { hideLabels: true, selects: [{ param: 'agent', label: 'Agent', options: [] }] });
    expect(screen.queryByPlaceholderText(/Label selector/)).toBeNull();
    expect(screen.queryByText('Agent:')).toBeNull();
  });

  it('applies text, dropdowns and switches together', async () => {
    const { user, url } = setup('/?page=3&sort=age', { selects, toggles: [{ param: 'system', label: 'System' }] });
    await user.type(screen.getByPlaceholderText('Filter by name'), 'my-job');
    await user.click(screen.getByRole('button', { name: /State:/ }));
    await user.click(screen.getByRole('button', { name: 'Failed' }));
    await user.click(screen.getByLabelText('System'));
    expect(url()).toBe('?page=3&sort=age');
    await user.click(screen.getByText('Apply'));
    expect(url()).toBe('?sort=age&name=my-job&state=Failed&system=1');
  });

  it('applies with Enter', async () => {
    const { user, url } = setup();
    await user.type(screen.getByPlaceholderText('Filter by name'), 'search{Enter}');
    expect(url()).toBe('?name=search');
  });

  it('clears everything it shows', async () => {
    const { user, url } = setup('/?name=a&labels=app=b&state=Failed&sort=age', { selects });
    expect(screen.getByPlaceholderText('Filter by name')).toHaveValue('a');
    await user.click(screen.getByText('Clear'));
    expect(url()).toBe('?sort=age');
    expect(screen.getByPlaceholderText('Filter by name')).toHaveValue('');
  });
});
