// Copyright Contributors to the kubeadp project

import { Link, useNavigate } from 'react-router-dom';
import { primaryButtonClass, primaryButtonSmClass } from '../lib/formStyles';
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

/**
 * The button of a page that creates something: "New <thing>", or "Create" with
 * a menu when the page can create several things.
 */
export default function CreateButton({
  items,
  className = '',
  size = 'md',
}: {
  items: CreateItem[];
  className?: string;
  /** `sm` next to the icon buttons of a detail header. */
  size?: 'sm' | 'md';
}) {
  const navigate = useNavigate();
  const buttonClass = size === 'sm' ? primaryButtonSmClass : primaryButtonClass;
  if (items.length === 0) return null;
  if (items.length > 1) {
    return (
      <DropdownMenu
        label="Create"
        menuLabel="Create"
        triggerClassName={buttonClass}
        className={`relative inline-block ${className}`}
        items={items.map((item) => ({
          label: item.label,
          onSelect: () => (item.to ? navigate(item.to) : item.onClick?.()),
        }))}
      >
        <PlusIcon />
        Create
      </DropdownMenu>
    );
  }
  const [item] = items;
  const content = (
    <>
      <PlusIcon />
      New {item.label}
    </>
  );
  return item.to ? (
    <Link to={item.to} className={`${buttonClass} ${className}`}>
      {content}
    </Link>
  ) : (
    <button type="button" onClick={item.onClick} className={`${buttonClass} ${className}`}>
      {content}
    </button>
  );
}
