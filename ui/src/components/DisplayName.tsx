import React from 'react';

export interface DisplayNameProps {
  /** The object's name (resource name). */
  name: string;
  /** The human readable display name. */
  displayName?: string;
  className?: string;
}

/**
 * The name of a resource in the console: only its display name, or the object
 * name when it has none. The tooltip carries the object name.
 */
export function DisplayName({ name, displayName, className }: DisplayNameProps) {
  const text = displayNameText(name, displayName);
  return (
    <span className={className} title={text === name ? undefined : name}>
      {text}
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
