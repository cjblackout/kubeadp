import '@testing-library/jest-dom/vitest';
import { cleanup, configure } from '@testing-library/react';
import { afterEach, afterAll, beforeAll } from 'vitest';
import { server } from './src/mocks/server';

// A role query in a large form takes hundreds of milliseconds on a slow machine,
// so the default limit of one second allows only one or two attempts.
configure({ asyncUtilTimeout: 5000 });

// Node 22+ exposes a broken global localStorage when --localstorage-file is not set,
// shadowing jsdom's Storage. Provide a standard in-memory Storage when unavailable.
if (typeof globalThis.localStorage?.clear !== 'function') {
  const store = new Map<string, string>();
  const memoryStorage: Storage = {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.has(key) ? store.get(key)! : null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(String(key), String(value));
    },
  };
  Object.defineProperty(globalThis, 'localStorage', {
    value: memoryStorage,
    configurable: true,
    writable: true,
  });
}

// jsdom does not implement HTMLDialogElement.showModal/close. Provide a
// minimal shim so modal dialogs (ConfirmDialog) can be tested: showModal
// opens the element, close closes it and fires the native close event.
if (typeof HTMLDialogElement !== 'undefined') {
  const dialogProto = HTMLDialogElement.prototype as unknown as {
    showModal?: () => void;
    close?: () => void;
  };
  if (typeof dialogProto.showModal !== 'function') {
    dialogProto.showModal = function (this: HTMLDialogElement) {
      if (!this.open) {
        this.open = true;
        this.dispatchEvent(new Event('open'));
      }
    };
  }
  if (typeof dialogProto.close !== 'function') {
    dialogProto.close = function (this: HTMLDialogElement) {
      if (this.open) {
        this.open = false;
        this.dispatchEvent(new Event('close'));
      }
    };
  }
}

// Start MSW server before all tests
beforeAll(() => server.listen({ onUnhandledRequest: 'warn' }));

// Reset handlers after each test
afterEach(() => {
  cleanup();
  server.resetHandlers();
});

// Clean up after all tests
afterAll(() => server.close());
