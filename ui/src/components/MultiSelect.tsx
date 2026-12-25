import React, { useState, useRef, useEffect } from 'react';
import { createPortal } from 'react-dom';
import { useDropdownPosition } from '../hooks/useDropdownPosition';

interface MultiSelectOption {
  value: string;
  label: string;
  icon?: React.ReactNode;
  /** Group heading rendered above the first option of the group. */
  group?: string;
}

interface MultiSelectProps {
  options: MultiSelectOption[];
  selected: string[];
  onChange: (selected: string[]) => void;
  label: string;
  allLabel?: string;
  id?: string;
  variant?: 'filter' | 'field';
}

function MultiSelect({
  options,
  selected,
  onChange,
  label,
  allLabel = 'All',
  id,
  variant = 'filter',
}: MultiSelectProps) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const ref = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);

  const isField = variant === 'field';
  const { style: dropdownStyle, maxListHeight } = useDropdownPosition(buttonRef, open, {
    minWidth: 180,
    matchWidth: isField,
    maxHeight: 240,
    gap: 4,
  });

  useEffect(() => {
    if (!open) return;
    function handleClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        ref.current &&
        !ref.current.contains(target) &&
        (!menuRef.current || !menuRef.current.contains(target))
      ) {
        setOpen(false);
      }
    }
    function handleEscape(e: KeyboardEvent) {
      if (e.key === 'Escape') setOpen(false);
    }
    document.addEventListener('mousedown', handleClickOutside);
    document.addEventListener('keydown', handleEscape);
    return () => {
      document.removeEventListener('mousedown', handleClickOutside);
      document.removeEventListener('keydown', handleEscape);
    };
  }, [open]);

  useEffect(() => {
    if (open) {
      setSearch('');
      if (options.length > 8) {
        // Focus search input when dropdown opens
        setTimeout(() => searchRef.current?.focus(), 0);
      }
    }
  }, [open, options.length]);

  const toggle = (value: string) => {
    if (selected.includes(value)) {
      onChange(selected.filter((s) => s !== value));
    } else {
      onChange([...selected, value]);
    }
  };

  const clearAll = () => {
    onChange([]);
    setOpen(false);
  };

  const filteredOptions = search
    ? options.filter((o) => o.label.toLowerCase().includes(search.toLowerCase()))
    : options;

  const selectedOption = selected.length === 1 ? options.find((o) => o.value === selected[0]) : undefined;
  const displayText = selected.length === 0
    ? allLabel
    : selected.length === 1
      ? selectedOption?.label || selected[0]
      : `${selected.length} selected`;

  return (
    <div className="relative" ref={ref}>
      <button
        ref={buttonRef}
        id={id}
        type="button"
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className={
          isField
            ? `
          flex items-center justify-between gap-2 w-full px-3 py-2 text-sm rounded-lg border bg-white shadow-sm text-left transition-colors
          ${open
            ? 'border-primary-500 ring-1 ring-primary-200'
            : 'border-stone-200 hover:border-stone-300 focus:outline-none focus:border-primary-500 focus:ring-1 focus:ring-primary-200'
          }
          ${selected.length > 0 ? 'text-stone-700' : 'text-stone-400'}
        `
            : `
          flex items-center gap-1.5 pl-2.5 pr-2 py-1.5 rounded-md border text-xs transition-colors
          ${open
            ? 'border-primary-500 ring-1 ring-primary-200 bg-white'
            : selected.length > 0
              ? 'border-primary-200 bg-primary-50/50 text-primary-700'
              : 'border-stone-200 bg-white text-stone-600 hover:border-stone-300'
          }
        `
        }
      >
        {isField ? (
          <span className={`inline-flex items-center gap-1.5 min-w-0 ${selected.length > 0 ? '' : 'text-stone-400'}`}>
            {selectedOption?.icon}
            <span className="truncate">{displayText}</span>
          </span>
        ) : (
          <>
            <span className="text-stone-400 font-medium">{label}:</span>
            <span className={`inline-flex items-center gap-1.5 ${selected.length > 0 ? 'font-medium' : ''}`}>
              {selectedOption?.icon}
              <span>{displayText}</span>
            </span>
          </>
        )}
        <svg
          className={`${isField ? 'w-4 h-4' : 'w-3 h-3'} text-stone-400 shrink-0 transition-transform duration-200 ${open ? 'rotate-180' : ''}`}
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
        >
          <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>

      {open &&
        createPortal(
          <div
            ref={menuRef}
            style={dropdownStyle}
            data-portal="true"
            className="bg-white border border-stone-200 rounded-lg shadow-lg animate-fade-in overflow-hidden"
          >
            {options.length > 8 && (
              <div className="px-2 pt-2 pb-1">
                <input
                  ref={searchRef}
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="Search..."
                  className="w-full px-2 py-1 text-xs border border-stone-200 rounded-md bg-stone-50 focus:bg-white focus:border-primary-300 focus:ring-1 focus:ring-primary-100 focus:outline-none text-stone-600 placeholder:text-stone-300 transition-colors"
                />
              </div>
            )}

            <div className="overflow-y-auto py-1" style={{ maxHeight: maxListHeight }}>
              {filteredOptions.length === 0 ? (
                <div className="px-3 py-2 text-xs text-stone-400">No matches</div>
              ) : (
                (() => {
                  let lastGroup: string | undefined;
                  return filteredOptions.map((option) => {
                    const checked = selected.includes(option.value);
                    const showGroup = !!option.group && option.group !== lastGroup;
                    lastGroup = option.group;
                    return (
                      <React.Fragment key={option.value}>
                        {showGroup && (
                          <div className="px-3 pt-2 pb-1 text-xs font-semibold text-stone-400">
                            {option.group}
                          </div>
                        )}
                        <button
                          type="button"
                          onClick={() => toggle(option.value)}
                          className={`w-full text-left px-3 py-1.5 text-xs flex items-center gap-2 transition-colors ${
                            checked
                              ? 'bg-primary-50/50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300'
                              : 'text-stone-600 hover:bg-stone-50'
                          }`}
                        >
                          <span
                            className={`
                            w-3.5 h-3.5 rounded border flex items-center justify-center shrink-0 transition-colors
                            ${checked
                              ? 'bg-primary-500 border-primary-500'
                              : 'border-stone-300 bg-white'
                            }
                          `}
                          >
                            {checked && (
                              <svg className="w-2.5 h-2.5 text-white" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
                                <polyline points="20 6 9 17 4 12" />
                              </svg>
                            )}
                          </span>
                          {option.icon}
                          <span>{option.label}</span>
                        </button>
                      </React.Fragment>
                    );
                  });
                })()
              )}
            </div>

            {selected.length > 0 && (
              <>
                <div className="mx-2 border-t border-stone-100" />
                <div className="py-1">
                  <button
                    type="button"
                    onClick={clearAll}
                    className="w-full text-left px-3 py-1.5 text-xs text-stone-400 hover:text-stone-600 transition-colors"
                  >
                    Clear all
                  </button>
                </div>
              </>
            )}
          </div>,
          document.body,
        )}
    </div>
  );
}

export default MultiSelect;
