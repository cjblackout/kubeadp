import React, { useState, useRef, useEffect, useMemo } from 'react';
import { createPortal } from 'react-dom';
import { useDropdownPosition } from '../hooks/useDropdownPosition';
import { menuClass } from '../lib/menuStyles';

const NAMESPACE_NAME = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

interface NamespaceSelectorProps {
  value: string;
  onChange: (ns: string) => void;
  namespaces: string[];
  allNamespacesValue: string;
}

function NamespaceSelector({ value, onChange, namespaces, allNamespacesValue }: NamespaceSelectorProps) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const ref = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);

  const { style: dropdownStyle, maxListHeight } = useDropdownPosition(buttonRef, open, {
    minWidth: 280,
    matchWidth: false,
    maxHeight: 320,
    gap: 6,
  });

  useEffect(() => {
    if (!open) {
      setSearch('');
      return;
    }
    // Focus search input when dropdown opens
    setTimeout(() => searchInputRef.current?.focus(), 0);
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
      if (e.key !== 'Escape') return;
      setOpen(false);
      buttonRef.current?.focus();
    }
    document.addEventListener('mousedown', handleClickOutside);
    document.addEventListener('keydown', handleEscape);
    return () => {
      document.removeEventListener('mousedown', handleClickOutside);
      document.removeEventListener('keydown', handleEscape);
    };
  }, [open]);

  const filteredNamespaces = useMemo(() => {
    if (!search.trim()) return namespaces;
    const query = search.trim().toLowerCase();
    return namespaces.filter((ns) => ns.toLowerCase().includes(query));
  }, [namespaces, search]);

  // The list of namespaces needs a cluster-wide right. A user with rights in some
  // namespaces only names one of them here.
  const typed = search.trim();
  const canUseTyped = NAMESPACE_NAME.test(typed) && !namespaces.includes(typed);

  const showAllNamespaces = !search.trim() || 'all namespaces'.includes(search.trim().toLowerCase());

  const displayValue = value === allNamespacesValue ? 'All Namespaces' : value;
  const isAll = value === allNamespacesValue;

  return (
    <div className="relative" ref={ref}>
      <button
        ref={buttonRef}
        onClick={() => setOpen(!open)}
        className={`
          flex items-center gap-2 pl-2.5 pr-2 py-1.5 rounded-lg border bg-white text-sm transition-all min-w-[180px]
          ${open
            ? 'border-primary-300 ring-2 ring-primary-100 shadow-sm'
            : 'border-stone-200 hover:border-stone-300 shadow-sm hover:shadow'
          }
        `}
      >
        <svg className="w-4 h-4 text-primary-500 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
          <polygon points="12 2 2 7 12 12 22 7 12 2" />
          <polyline points="2 17 12 22 22 17" />
          <polyline points="2 12 12 17 22 12" />
        </svg>
        <span className={`flex-1 text-left truncate ${isAll ? 'text-stone-500' : 'text-stone-800 font-medium font-mono text-xs'}`}>
          {displayValue}
        </span>
        <svg
          className={`w-3.5 h-3.5 text-stone-400 shrink-0 transition-transform duration-200 ${open ? 'rotate-180' : ''}`}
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
            onKeyDown={(e) => {
              if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
              e.preventDefault();
              const stops = Array.from(e.currentTarget.querySelectorAll<HTMLElement>('input, button'));
              const at = stops.indexOf(document.activeElement as HTMLElement);
              stops[(at + (e.key === 'ArrowDown' ? 1 : stops.length - 1)) % stops.length]?.focus();
            }}
            className={`${menuClass} py-1`}
          >
            <div className="px-3 py-1.5 text-[10px] font-display font-medium text-stone-400">
              Namespace
            </div>
            <div className="px-2 pb-1.5">
              <input
                ref={searchInputRef}
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key !== 'Enter') return;
                  const only = filteredNamespaces.length === 1 ? filteredNamespaces[0] : undefined;
                  const next = namespaces.includes(typed) ? typed : canUseTyped && !only ? typed : only;
                  if (!next) return;
                  onChange(next);
                  setOpen(false);
                }}
                aria-label="Namespace name"
                placeholder={namespaces.length > 0 ? 'Search namespaces' : 'Namespace name'}
                className="w-full px-2.5 py-1.5 text-sm border border-stone-200 rounded-md bg-stone-50 text-stone-700 placeholder-stone-400 focus:outline-none focus:border-primary-300 focus:ring-1 focus:ring-primary-100"
              />
            </div>
            <div className="overflow-y-auto" style={{ maxHeight: Math.min(224, maxListHeight) }}>
              {showAllNamespaces && (
                <button
                  onClick={() => { onChange(allNamespacesValue); setOpen(false); }}
                  className={`w-full text-left px-3 py-2 text-sm flex items-center gap-2 transition-colors ${
                    isAll
                      ? 'text-primary-700 dark:text-primary-300 bg-primary-50/60 dark:bg-primary-900/30'
                      : 'text-stone-600 hover:bg-stone-50'
                  }`}
                >
                  <svg className={`w-3.5 h-3.5 shrink-0 ${isAll ? 'text-primary-500' : 'text-transparent'}`} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                    <polyline points="20 6 9 17 4 12" />
                  </svg>
                  <span>All Namespaces</span>
                </button>
              )}
              {(showAllNamespaces && filteredNamespaces.length > 0) && (
                <div className="mx-3 my-1 border-t border-stone-100" />
              )}
              {filteredNamespaces.map((ns) => {
                const selected = value === ns;
                return (
                  <button
                    key={ns}
                    onClick={() => { onChange(ns); setOpen(false); }}
                    className={`w-full text-left px-3 py-2 text-sm flex items-center gap-2 transition-colors ${
                      selected
                        ? 'text-primary-700 dark:text-primary-300 bg-primary-50/60 dark:bg-primary-900/30'
                        : 'text-stone-700 hover:bg-stone-50'
                    }`}
                  >
                    <svg className={`w-3.5 h-3.5 shrink-0 ${selected ? 'text-primary-500' : 'text-transparent'}`} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                    <span className="font-mono text-xs">{ns}</span>
                  </button>
                );
              })}
              {canUseTyped && (
                <button
                  onClick={() => { onChange(typed); setOpen(false); }}
                  className="w-full text-left px-3 py-2 text-sm flex items-center gap-2 transition-colors text-stone-700 hover:bg-stone-50"
                >
                  <span className="w-3.5 h-3.5 shrink-0" />
                  <span className="min-w-0 truncate">
                    Open <span className="font-mono text-xs">{typed}</span>
                  </span>
                </button>
              )}
              {filteredNamespaces.length === 0 && !showAllNamespaces && !canUseTyped && (
                <div className="px-3 py-3 text-sm text-stone-400 text-center">
                  No matching namespaces
                </div>
              )}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

export default NamespaceSelector;
