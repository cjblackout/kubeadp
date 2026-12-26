// Copyright Contributors to the kubeadp project

import { Link } from 'react-router-dom'

/**
 * Shared classes for the detail-icon buttons (Edit / Raw) so they always
 * look identical: same size, border and hover state, a visible keyboard
 * focus ring, and a full 40px touch target on phone widths (40x40 below
 * the sm breakpoint, compact px-3 py-1.5 above it).
 */
export const detailIconButtonBox =
  'inline-flex items-center justify-center rounded-lg border transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 shrink-0 w-10 h-10 sm:w-auto sm:h-auto sm:px-3 sm:py-1.5'
export const detailIconButtonClasses = `${detailIconButtonBox} border-stone-200 bg-white text-stone-700 hover:bg-stone-50`

interface EditIconButtonProps {
  /** Route to navigate to; when set the button renders as a Link. */
  to?: string
  /** Click handler; used when `to` is not set. */
  onClick?: () => void
  /** Accessible name and tooltip text (default 'Edit'). */
  label?: string
}

/**
 * Icon-only Edit button shared by every detail header and list row that
 * supports editing. Always sits next to the Raw icon (Raw first, then Edit)
 * in the top-right action group of an element.
 */
export function EditIconButton({ to, onClick, label = 'Edit' }: EditIconButtonProps) {
  const shared = {
    className: detailIconButtonClasses,
    title: label,
    'aria-label': label,
    'data-testid': 'edit-button',
  }
  const icon = (
    <svg
      className="w-4 h-4"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z" />
      <path d="m15 5 4 4" />
    </svg>
  )
  if (to) {
    return (
      <Link to={to} {...shared}>
        {icon}
      </Link>
    )
  }
  return (
    <button type="button" onClick={onClick} {...shared}>
      {icon}
    </button>
  )
}
