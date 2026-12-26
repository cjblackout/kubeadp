// Copyright Contributors to the kubeadp project

import React from 'react';
import { detailIconButtonClasses } from './EditIconButton';

const iconProps = {
  className: 'w-4 h-4',
  viewBox: '0 0 24 24',
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 2,
  strokeLinecap: 'round',
  strokeLinejoin: 'round',
  'aria-hidden': true,
} as const;

export const DeleteIcon = () => (
  <svg {...iconProps}>
    <path d="M3 6h18M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6M10 11v6M14 11v6" />
  </svg>
);
export const PauseIcon = () => (
  <svg {...iconProps}>
    <path d="M8 5v14M16 5v14" />
  </svg>
);
export const PlayIcon = () => (
  <svg {...iconProps}>
    <path d="M7 4.5v15l12-7.5z" />
  </svg>
);
export const StopIcon = () => (
  <svg {...iconProps}>
    <rect x="6" y="6" width="12" height="12" rx="1" />
  </svg>
);
export const LinkIcon = () => (
  <svg {...iconProps}>
    <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
  </svg>
);
export const RestartIcon = () => (
  <svg {...iconProps}>
    <path d="M23 4v6h-6M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
  </svg>
);

interface IconButtonProps {
  label: string;
  onClick: () => void;
  disabled?: boolean;
}

/** An icon button of a detail header, the same box as Raw and Edit. */
export function ActionIconButton({
  label,
  onClick,
  disabled,
  tone = '',
  children,
}: IconButtonProps & { tone?: string; children: React.ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      title={label}
      aria-label={label}
      className={`${detailIconButtonClasses} disabled:opacity-50 disabled:cursor-not-allowed ${tone}`}
    >
      {children}
    </button>
  );
}

export function DeleteIconButton({ label = 'Delete', ...props }: Omit<IconButtonProps, 'label'> & { label?: string }) {
  return (
    <ActionIconButton label={label} tone="hover:!text-red-600" {...props}>
      <DeleteIcon />
    </ActionIconButton>
  );
}

/** Pause icon to suspend, play icon to resume. */
export function SuspendIconButton({ suspended, ...props }: Omit<IconButtonProps, 'label'> & { suspended: boolean }) {
  return (
    <ActionIconButton label={suspended ? 'Resume' : 'Suspend'} {...props}>
      {suspended ? <PlayIcon /> : <PauseIcon />}
    </ActionIconButton>
  );
}
