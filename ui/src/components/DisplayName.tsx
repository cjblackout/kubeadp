import React from 'react';

export interface DisplayNameProps {
  /** The object's name (resource name), always shown. */
  name: string;
  /** The human readable display name, shown first when it differs from name. */
  displayName?: string;
  className?: string;
}

/**
 * Renders a resource's name in the console. When the object has a display name
 * that differs from its object name, the display name is shown first with the
 * object name as secondary text; otherwise only the object name is shown, so
 * objects without a display name look exactly as they always have. Addressing
 * always goes by the object name.
 */
export function DisplayName({ name, displayName, className }: DisplayNameProps) {
  const display = displayName && displayName !== name ? displayName : '';
  if (!display) {
    return <span className={className}>{name}</span>;
  }
  return (
    <span className={className}>
      <span className="display-name-primary">{display}</span>{' '}
      <span className="display-name-secondary">({name})</span>
    </span>
  );
}

/**
 * Returns the text to show for a resource: the display name when set and
 * differing from the object name, otherwise the object name. Used for compact
 * single-line cells and tooltips where the two-part markup is not desired.
 */
export function displayNameText(name: string, displayName?: string): string {
  return displayName && displayName !== name ? displayName : name;
}
