// Copyright Contributors to the kubeadp project

import { Link, useNavigate } from 'react-router-dom';
import { detailIconButtonBox } from './EditIconButton';
import DropdownMenu from './DropdownMenu';

export const PlusIcon = () => (
  <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
    <path d="M12 5v14M5 12h14" strokeLinecap="round" />
  </svg>
);

export interface CreateItem {
  /** What is created, e.g. "Job". */
  label: string;
  to?: string;
  onClick?: () => void;
}

const createButtonClass = `${detailIconButtonBox} border-primary-600 bg-primary-600 text-white shadow-sm hover:bg-primary-700`;

/**
 * The button of a page that creates something, a plus sign: it is the first of
 * the actions. Several things to create open a menu.
 */
export default function CreateButton({
  items,
  className = '',
}: {
  items: CreateItem[];
  className?: string;
}) {
  const navigate = useNavigate();
  if (items.length === 0) return null;
  if (items.length > 1) {
    return (
      <DropdownMenu
        label="Create"
        title="Create"
        menuLabel="Create"
        triggerClassName={createButtonClass}
        className={`relative inline-block ${className}`}
        items={items.map((item) => ({
          label: item.label,
          onSelect: () => (item.to ? navigate(item.to) : item.onClick?.()),
        }))}
      >
        <PlusIcon />
      </DropdownMenu>
    );
  }
  const [item] = items;
  const label = `New ${item.label}`;
  const props = { title: label, 'aria-label': label, className: `${createButtonClass} ${className}` };
  return item.to ? (
    <Link to={item.to} {...props}>
      <PlusIcon />
    </Link>
  ) : (
    <button type="button" onClick={item.onClick} {...props}>
      <PlusIcon />
    </button>
  );
}
