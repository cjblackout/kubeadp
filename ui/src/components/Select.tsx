import React, { useState, useRef, useEffect, useCallback } from 'react';
import { createPortal } from 'react-dom';
import { useDropdownPosition } from '../hooks/useDropdownPosition';

export interface SelectOption {
  value: string;
  label: string;
  icon?: React.ReactNode;
  disabled?: boolean;
  /** Group heading rendered above the first option of the group. */
  group?: string;
}

export interface SelectProps {
  options: SelectOption[];
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  className?: string;
  id?: string;
  required?: boolean;
  disabled?: boolean;
  'aria-label'?: string;
  size?: 'sm' | 'md';
}

const SEARCH_THRESHOLD = 8;

function Select({
  options,
  value,
  onChange,
  placeholder = 'Select...',
  className = '',
  id,
  required,
  disabled = false,
  'aria-label': ariaLabel,
  size = 'md',
}: SelectProps) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const [highlightedIndex, setHighlightedIndex] = useState(-1);
  const ref = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);

  const { style: dropdownStyle, maxListHeight } = useDropdownPosition(buttonRef, open, {
    minWidth: 140,
    matchWidth: true,
    maxHeight: 240,
    gap: 4,
  });

  const showSearch = options.length > SEARCH_THRESHOLD;

  const filteredOptions = search
    ? options.filter((o) => o.label.toLowerCase().includes(search.toLowerCase()))
    : options;

  const closeDropdown = useCallback((returnFocus = false) => {
    setOpen(false);
    setHighlightedIndex(-1);
    if (returnFocus) {
      buttonRef.current?.focus();
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    function handleClickOutside(e: MouseEvent) {
      const target = e.target as Node;
      if (
        ref.current &&
        !ref.current.contains(target) &&
        (!listRef.current || !listRef.current.contains(target))
      ) {
        closeDropdown(false);
      }
    }
    document.addEventListener('mousedown', handleClickOutside);
    return () => {
      document.removeEventListener('mousedown', handleClickOutside);
    };
  }, [open, closeDropdown]);

  const prevOpenRef = useRef(false);
  useEffect(() => {
    const justOpened = open && !prevOpenRef.current;
    prevOpenRef.current = open;
    if (justOpened) {
      setSearch('');
      const currentIdx = options.findIndex((o) => o.value === value && !o.disabled);
      setHighlightedIndex(currentIdx >= 0 ? currentIdx : 0);
      if (showSearch) {
        const timer = setTimeout(() => inputRef.current?.focus(), 0);
        return () => clearTimeout(timer);
      }
    }
  }, [open, showSearch, options, value]);

  // Keep highlightedIndex in bounds when filtering
  useEffect(() => {
    if (!open) return;
    if (filteredOptions.length === 0) {
      setHighlightedIndex(-1);
    } else if (highlightedIndex >= filteredOptions.length || highlightedIndex < 0) {
      setHighlightedIndex(0);
    }
  }, [filteredOptions.length, open, highlightedIndex]);

  const handleSelect = (val: string) => {
    onChange(val);
    closeDropdown(true);
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (disabled) return;

    if (!open) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        setOpen(true);
      }
      return;
    }

    switch (e.key) {
      case 'Escape':
        e.preventDefault();
        closeDropdown(true);
        break;
      case 'ArrowDown':
        e.preventDefault();
        if (filteredOptions.length > 0) {
          setHighlightedIndex((prev) => {
            let next = (prev + 1) % filteredOptions.length;
            let guard = 0;
            while (filteredOptions[next]?.disabled && guard < filteredOptions.length) {
              next = (next + 1) % filteredOptions.length;
              guard++;
            }
            return next;
          });
        }
        break;
      case 'ArrowUp':
        e.preventDefault();
        if (filteredOptions.length > 0) {
          setHighlightedIndex((prev) => {
            let next = (prev - 1 + filteredOptions.length) % filteredOptions.length;
            let guard = 0;
            while (filteredOptions[next]?.disabled && guard < filteredOptions.length) {
              next = (next - 1 + filteredOptions.length) % filteredOptions.length;
              guard++;
            }
            return next;
          });
        }
        break;
      case 'Home':
        e.preventDefault();
        if (filteredOptions.length > 0) {
          setHighlightedIndex(0);
        }
        break;
      case 'End':
        e.preventDefault();
        if (filteredOptions.length > 0) {
          setHighlightedIndex(filteredOptions.length - 1);
        }
        break;
      case 'Enter':
        e.preventDefault();
        if (highlightedIndex >= 0 && highlightedIndex < filteredOptions.length) {
          const opt = filteredOptions[highlightedIndex];
          if (opt && !opt.disabled) {
            handleSelect(opt.value);
          }
        }
        break;
      case 'Tab':
        closeDropdown(false);
        break;
    }
  };

  const selectedOption = options.find((o) => o.value === value);
  const selectedLabel = selectedOption?.label || '';

  const sizeClasses =
    size === 'sm'
      ? 'px-2.5 py-1.5 text-xs rounded-md'
      : 'px-3 py-2 text-sm rounded-lg';

  return (
    <div className={`relative ${className}`} ref={ref} onKeyDown={handleKeyDown}>
      {required && (
        <input
          type="text"
          value={value}
          required={required}
          onChange={() => {}}
          className="sr-only"
          tabIndex={-1}
          aria-hidden="true"
        />
      )}
      <button
        ref={buttonRef}
        type="button"
        id={id}
        disabled={disabled}
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => !disabled && setOpen(!open)}
        className={`
          flex items-center justify-between gap-2 w-full border bg-white shadow-sm text-left transition-colors
          ${sizeClasses}
          ${disabled
            ? 'border-stone-200 bg-stone-50 text-stone-400 cursor-not-allowed opacity-60'
            : open
              ? 'border-primary-500 ring-1 ring-primary-200'
              : 'border-stone-200 hover:border-stone-300 focus:outline-none focus:border-primary-500 focus:ring-1 focus:ring-primary-200'
          }
          ${value ? 'text-stone-700' : 'text-stone-400'}
        `}
      >
        <span className={`inline-flex items-center gap-1.5 min-w-0 ${value ? '' : 'text-stone-400'}`}>
          {selectedOption?.icon}
          <span className="truncate">{selectedLabel || placeholder}</span>
        </span>
        <svg
          className={`w-4 h-4 text-stone-400 shrink-0 transition-transform duration-200 ${open ? 'rotate-180' : ''}`}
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
            role="listbox"
            ref={listRef}
            style={dropdownStyle}
            data-portal="true"
            className="bg-white border border-stone-200 rounded-lg shadow-lg animate-fade-in overflow-hidden"
          >
            {showSearch && (
              <div className="px-2 pt-2 pb-1">
                <input
                  ref={inputRef}
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="Search..."
                  className="w-full px-2.5 py-1.5 text-sm border border-stone-200 rounded-md bg-stone-50 focus:bg-white focus:border-primary-300 focus:ring-1 focus:ring-primary-100 focus:outline-none text-stone-600 placeholder:text-stone-300 transition-colors"
                />
              </div>
            )}
            <div className="overflow-y-auto py-1" style={{ maxHeight: maxListHeight }}>
              {filteredOptions.length === 0 ? (
                <div className="px-3 py-2 text-sm text-stone-400">
                  {options.length === 0 ? 'No options' : 'No matches'}
                </div>
              ) : (
                (() => {
                  let lastGroup: string | undefined;
                  return filteredOptions.map((option, idx) => {
                    const isSelected = option.value === value;
                    const isHighlighted = idx === highlightedIndex;
                    const showGroup = !!option.group && option.group !== lastGroup;
                    lastGroup = option.group;
                    return (
                      <React.Fragment key={option.value}>
                        {showGroup && (
                          <div className="px-3 pt-2 pb-1 text-[10px] font-semibold text-stone-400">
                            {option.group}
                          </div>
                        )}
                        <button
                          type="button"
                          role="option"
                          aria-selected={isSelected}
                          disabled={option.disabled}
                          onMouseEnter={() => setHighlightedIndex(idx)}
                          onClick={() => !option.disabled && handleSelect(option.value)}
                          className={`w-full text-left px-3 py-1.5 text-sm flex items-center justify-between gap-2 transition-colors ${
                            option.disabled
                              ? 'text-stone-300 cursor-not-allowed'
                              : isSelected
                                ? 'bg-primary-50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300 font-medium'
                                : isHighlighted
                                  ? 'bg-stone-100 text-stone-800'
                                  : 'text-stone-600 hover:bg-stone-50'
                          }`}
                        >
                          <span className="inline-flex items-center gap-1.5 min-w-0">
                            {option.icon}
                            <span className="truncate">{option.label}</span>
                          </span>
                          {isSelected && (
                            <svg className="w-3.5 h-3.5 text-primary-600 dark:text-primary-400 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
                              <polyline points="20 6 9 17 4 12" strokeLinecap="round" strokeLinejoin="round" />
                            </svg>
                          )}
                        </button>
                      </React.Fragment>
                    );
                  });
                })()
              )}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

export default Select;
