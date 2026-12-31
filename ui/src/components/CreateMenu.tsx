import { useNavigate } from 'react-router-dom';
import { primaryButtonClass } from '../lib/formStyles';
import { PlusIcon } from './CreateButton';
import DropdownMenu from './DropdownMenu';

export interface CreateMenuItem {
  label: string;
  to: string;
}

export const CREATE_MENU_ITEMS: CreateMenuItem[] = [
  { label: 'Job', to: '/jobs/create' },
  { label: 'Cron Job', to: '/cronjobs/create' },
  { label: 'Agent', to: '/agents/create' },
  { label: 'Template', to: '/templates/create' },
  { label: 'Project', to: '/projects/create' },
  { label: 'Team', to: '/teams/create' },
  { label: 'Session', to: '/sessions/create' },
  { label: 'Role', to: '/roles/create' },
];

export interface CreateMenuProps {
  /** Compact icon-only trigger (e.g. collapsed sidebar rail). */
  collapsed?: boolean;
  /** Stretch trigger to full width of its container. */
  fullWidth?: boolean;
  className?: string;
}

export default function CreateMenu({ collapsed = false, fullWidth = false, className = '' }: CreateMenuProps = {}) {
  const navigate = useNavigate();
  return (
    <DropdownMenu
      label="Create"
      menuLabel="Create resource"
      title={collapsed ? 'Create' : undefined}
      className={`relative ${fullWidth ? 'block w-full' : 'inline-block'} ${className}`}
      triggerClassName={`${collapsed ? primaryButtonClass.replace('px-4', 'px-0') : primaryButtonClass} ${fullWidth ? 'w-full' : ''}`}
      items={CREATE_MENU_ITEMS.map((item) => ({ label: item.label, onSelect: () => navigate(item.to) }))}
    >
      <PlusIcon />
      {!collapsed && <span>Create</span>}
    </DropdownMenu>
  );
}
