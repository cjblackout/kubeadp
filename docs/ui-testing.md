# UI Automated Testing

This document describes the frontend automated testing setup for kubeadp's Web UI, including the technology stack, test architecture, how to run tests, and how to maintain them.

## Overview

The kubeadp Web UI has a comprehensive automated test suite (~360 tests across 59 test files). Tests run in seconds with zero external dependencies — no browser, no cluster, no network access required.

### Test Pyramid

```
┌─────────────────────────────┐
│   Page Integration Tests    │  ← ui/src/pages/__tests__/ (20 suites)
│   (API mocking with MSW)    │    Full page rendering + user interactions
├─────────────────────────────┤
│   Component Tests           │  ← ui/src/components/__tests__/ (26 suites)
│   (Isolated rendering)      │    Individual component behavior
├─────────────────────────────┤
│   Unit Tests                │  ← utils/, hooks/, src/__tests__/ suites
│   (Pure functions)          │    Utils, hooks, auth
├─────────────────────────────┤
│   Context Tests             │  ← ui/src/contexts/__tests__/
│   (State management)        │    ToastContext
└─────────────────────────────┘
```

## Technology Stack

| Tool | Version | Purpose |
|------|---------|---------|
| [Vitest](https://vitest.dev/) | ^4.1 | Test runner (fast, native TypeScript/ESM support) |
| [React Testing Library](https://testing-library.com/docs/react-testing-library/intro/) | ^16.3 | Component rendering and DOM queries |
| [@testing-library/user-event](https://testing-library.com/docs/user-event/intro/) | ^14.6 | Simulating realistic user interactions |
| [@testing-library/jest-dom](https://github.com/testing-library/jest-dom) | ^6.9 | Custom DOM matchers (`toBeInTheDocument`, etc.) |
| [MSW](https://mswjs.io/) (Mock Service Worker) | ^2.12 | API request interception and mocking |
| [jsdom](https://github.com/jsdom/jsdom) | ^28.0 | Browser environment simulation |
| [@vitest/coverage-v8](https://vitest.dev/guide/coverage) | ^4.1 | Code coverage via V8 engine |

### Why Vitest over Jest?

- Native TypeScript support without `ts-jest` configuration
- Compatible with Webpack path aliases (`@/`) out of the box
- Faster startup and execution (shared config with Vite/Webpack)
- Same API as Jest (`describe`, `it`, `expect`, `vi.mock`) — minimal learning curve

## Running Tests

### Makefile Targets

```bash
# Run all UI unit tests
make ui-test

# Run tests with line coverage report
make ui-test-coverage
```

### npm Scripts (from `ui/` directory)

```bash
cd ui

# Run all tests (single run, CI mode)
npm test

# Watch mode — re-runs on file save (useful during development)
npm run test:watch

# Run with coverage report
npm run test:coverage
```

### Running a Single Test File

```bash
cd ui
npx vitest run src/components/__tests__/LogViewer.test.tsx
```

### Running Tests Matching a Pattern

```bash
cd ui
npx vitest run --reporter=verbose -t "shows error state"
```

## CI Integration

The fork CI pipeline (`.github/workflows/build.yaml`) builds the UI (`pnpm install --frozen-lockfile && pnpm run build` in the `operator` job) but does not run the unit tests. Run `make ui-test` locally before pushing changes. The Playwright end-to-end suite (`tests/ui/`) covers dashboard flows in production-like environments.

## File Structure

```
ui/
├── vitest.config.ts              # Vitest configuration
├── vitest.setup.ts               # Global setup (MSW lifecycle, jest-dom)
├── src/
│   ├── mocks/                    # API mocking layer
│   │   ├── data.ts               # Mock data fixtures (Jobs, Agents, Templates, ...)
│   │   ├── handlers.ts           # MSW request handlers for the API endpoints
│   │   ├── server.ts             # MSW server instance (tests)
│   │   └── browser.ts            # MSW browser worker (optional local dev)
│   ├── test/
│   │   └── utils.tsx             # renderWithProviders helper
│   ├── __tests__/                # App shell, auth, API client tests
│   ├── utils/__tests__/          # Pure function tests (cookies, time, agent, jobStatus, logState, teamHealth)
│   ├── hooks/__tests__/          # useFilterState (URL-based filter persistence)
│   ├── components/__tests__/     # Component tests (StatusBadge, Labels, ConfirmDialog,
│   │                             #   ResourceFilter, LogViewer, YamlViewer, Breadcrumbs,
│   │                             #   TimeAgo, TerminalPanel, SessionTerminal, QuotaPanel, ...)
│   ├── contexts/__tests__/       # ToastContext
│   └── pages/__tests__/          # Page integration tests (Dashboard, Jobs, JobCreate,
│                                 #   JobDetail, Agents, AgentCreate/Detail/Edit, AgentTemplates,
│                                 #   CronJobs, Registries, Teams, ServiceAccounts, Config, ...)
```

## Test Architecture

### Configuration (`vitest.config.ts`)

```typescript
export default defineConfig({
  resolve: {
    alias: { '@': path.resolve(__dirname, 'src') },
  },
  test: {
    globals: true,           // No need to import describe/it/expect
    environment: 'jsdom',    // Browser-like environment
    setupFiles: ['./vitest.setup.ts'],
    css: false,              // Skip CSS processing (Tailwind)
    coverage: {
      provider: 'v8',
      reporter: ['text', 'lcov'],
      include: ['src/**/*.{ts,tsx}'],
      exclude: ['src/**/*.test.{ts,tsx}', 'src/mocks/**', 'src/index.tsx'],
    },
  },
});
```

Key decisions:
- `css: false` — Disables CSS processing. Tailwind CSS imports would fail in jsdom without a full PostCSS pipeline, and CSS is irrelevant for behavioral testing.
- `globals: true` — Allows using `describe`, `it`, `expect` without imports (matching Jest convention).
- `environment: 'jsdom'` — Simulates a browser DOM for React component rendering.

### Global Setup (`vitest.setup.ts`)

```typescript
import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { server } from './src/mocks/server';

beforeAll(() => server.listen({ onUnhandledRequest: 'warn' }));
afterEach(() => { cleanup(); server.resetHandlers(); });
afterAll(() => server.close());
```

This ensures:
1. jest-dom matchers (e.g., `toBeInTheDocument`) are available globally.
2. MSW intercepts all HTTP requests during tests and warns about unhandled ones.
3. React components are cleaned up after each test.
4. MSW handlers are reset after each test (prevents handler leaks between tests).

### API Mocking with MSW

[MSW (Mock Service Worker)](https://mswjs.io/) intercepts HTTP requests at the network level, so the application code (fetch calls, React Query hooks) runs exactly as it does in production — only the server responses are mocked.

**Mock data** (`src/mocks/data.ts`) — Typed fixtures that mirror real API responses:

```typescript
export const mockJobs: Job[] = [
  {
    name: 'fix-bug-123',
    namespace: 'default',
    phase: 'Running',
    description: 'Fix authentication bug in login flow',
    agentRef: { name: 'opencode-agent', namespace: 'default' },
    // ... full Job object
  },
  // ... more jobs
];
```

**Request handlers** (`src/mocks/handlers.ts`) — One handler per API endpoint:

```typescript
export const handlers = [
  http.get('/api/v1/jobs', () => {
    return HttpResponse.json(mockJobListResponse);
  }),
  http.get('/api/v1/namespaces/:namespace/jobs/:name', ({ params, request }) => {
    const { namespace, name } = params;
    const job = mockJobs.find(t => t.namespace === namespace && t.name === name);
    if (!job) return HttpResponse.json({ error: 'not found' }, { status: 404 });
    return HttpResponse.json(job);
  }),
  // ... handlers for every endpoint the UI calls
];
```

**Overriding handlers in specific tests** — Use `server.use()` to temporarily replace a handler:

```typescript
it('shows error state when API fails', async () => {
  server.use(
    http.get('/api/v1/agents', () => {
      return HttpResponse.json({ message: 'Internal error' }, { status: 500 });
    })
  );
  renderWithProviders(<AgentsPage />);
  await waitFor(() => {
    expect(screen.getByText(/Error loading agents/)).toBeInTheDocument();
  });
});
```

### Test Wrapper (`src/test/utils.tsx`)

React components in kubeadp require several context providers (React Query, Toast, Router). The `renderWithProviders` helper wraps components with all required providers:

```typescript
export function renderWithProviders(
  ui: React.ReactElement,
  options?: { initialEntries?: string[] }
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },   // No retries in tests
      mutations: { retry: false },
    },
  });

  return render(ui, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <MemoryRouter initialEntries={options?.initialEntries || ['/']}>
            {children}
          </MemoryRouter>
        </ToastProvider>
      </QueryClientProvider>
    ),
  });
}
```

Key settings:
- `retry: false` — Tests should fail immediately on API errors, not retry.
- `gcTime: 0` — Garbage collect query cache immediately to prevent test pollution.
- `MemoryRouter` — In-memory routing (no real browser URL needed).

### SSE Testing Pattern (LogViewer)

The LogViewer component streams logs over Server-Sent Events via the shared `AuthEventSource` class (which adds authentication handling on top of the browser `EventSource`). Since jsdom doesn't provide `EventSource`, tests stub it with a controllable fake:

```typescript
class MockEventSource {
  static instances: MockEventSource[] = [];
  url: string;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  close = vi.fn();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  simulateOpen() {
    this.readyState = 1;
    this.onopen?.(new Event('open'));
  }

  simulateMessage(data: object) {
    this.onmessage?.(new MessageEvent('message', {
      data: JSON.stringify(data)
    }));
  }

  simulateError() {
    this.readyState = 2;
    this.onerror?.(new Event('error'));
  }
}

// Register as global
vi.stubGlobal('EventSource', MockEventSource);
```

This allows tests to control the SSE connection lifecycle:

```typescript
it('displays log lines from SSE messages', () => {
  render(<LogViewer namespace="default" jobName="test" podName="pod" isRunning={true} />);
  const es = MockEventSource.instances[0];

  act(() => {
    es.simulateOpen();
    es.simulateMessage({ type: 'log', content: 'Building project...' });
  });

  expect(screen.getByText('Building project...')).toBeInTheDocument();
});
```

Terminal components (`TerminalPanel`, `SessionTerminal`) use the same idea with WebSocket fakes.

## What Each Test Suite Covers

### Unit Tests

| Suite | What It Verifies |
|-------|------------------|
| `cookies.test.ts` | `getCookie`, `setCookie` with encoding, expiration, defaults |
| `time.test.ts` | `formatTimeAgo` (just now, minutes, hours, days, months, years), `formatFullTime` |
| `agent.test.ts` | `matchGlob` (exact, wildcard, prefix), `isAgentAvailableForNamespace` (allowed/denied/global) |
| `jobStatus.test.ts` | Job phase derivation and display helpers |
| `logState.test.ts` | Log accumulation/append state helpers |
| `teamHealth.test.ts` | Team member health aggregation |
| `useFilterState.test.tsx` | URL search param persistence, filter updates, clear behavior |
| `auth.test.ts` | API client auth/session handling |

### Component and Page Tests

Component suites cover rendering states, user interactions (click, keyboard, escape), error/loading/empty states and cleanup on unmount for every shared component — including the terminal and log panels, quota panels and action bars. Page suites render each page against MSW mocks and verify stats, lists, filters, forms, dialogs, breadcrumbs and navigation. For the current list of suites, see the `__tests__` directories — new suites are added whenever a page or component is added.

## Maintenance Guide

### When to Update Tests

| Scenario | What to Change |
|----------|---------------|
| Changed API response shape (Go server) | Update `src/mocks/data.ts` (mock data) and potentially `src/mocks/handlers.ts` |
| Added a new API endpoint | Add handler in `src/mocks/handlers.ts` |
| Changed component behavior | Update the corresponding `__tests__/*.test.tsx` |
| Added a new page | Create `src/pages/__tests__/NewPage.test.tsx` |
| Added a new component | Create `src/components/__tests__/NewComponent.test.tsx` |
| Added a new utility function | Create `src/utils/__tests__/newUtil.test.ts` |
| Added a new React context | Create `src/contexts/__tests__/NewContext.test.tsx` |

### Writing a New Component Test

```typescript
import { describe, it, expect } from 'vitest';
import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import MyComponent from '../MyComponent';

describe('MyComponent', () => {
  it('renders the title', () => {
    renderWithProviders(<MyComponent title="Hello" />);
    expect(screen.getByText('Hello')).toBeInTheDocument();
  });

  it('calls onClick when button is clicked', async () => {
    const user = userEvent.setup();
    const onClick = vi.fn();
    renderWithProviders(<MyComponent onClick={onClick} />);

    await user.click(screen.getByRole('button'));
    expect(onClick).toHaveBeenCalledOnce();
  });
});
```

### Writing a New Page Test

```typescript
import { describe, it, expect } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import MyPage from '../MyPage';

describe('MyPage', () => {
  it('renders data from API', async () => {
    renderWithProviders(<MyPage />, { initialEntries: ['/my-page'] });

    await waitFor(() => {
      expect(screen.getByText('Expected Content')).toBeInTheDocument();
    });
  });

  it('shows error state when API fails', async () => {
    server.use(
      http.get('/api/v1/my-endpoint', () => {
        return HttpResponse.json({ message: 'error' }, { status: 500 });
      })
    );

    renderWithProviders(<MyPage />, { initialEntries: ['/my-page'] });

    await waitFor(() => {
      expect(screen.getByText(/Error/)).toBeInTheDocument();
    });
  });
});
```

### Common Patterns and Pitfalls

**1. Use `waitFor` for async data**

Page components fetch data via React Query. The initial render shows loading state; data appears after the API responds.

```typescript
// Wrong — data isn't rendered yet
renderWithProviders(<AgentsPage />);
expect(screen.getByText('opencode-agent')).toBeInTheDocument(); // Fails!

// Correct — wait for async data
renderWithProviders(<AgentsPage />);
await waitFor(() => {
  expect(screen.getByText('opencode-agent')).toBeInTheDocument();
});
```

**2. Handle duplicate text on the page**

When multiple elements share the same text (e.g., breadcrumb + heading both say "Agents"), use more specific queries:

```typescript
// Wrong — matches breadcrumb and heading
screen.getByText('Create Job'); // Error: found multiple elements

// Correct — use role-based query
screen.getByRole('heading', { name: 'Create Job' });
```

**3. Use `getAllByText` for repeated elements**

When multiple cards/rows display the same label:

```typescript
// Wrong — multiple agents show "Contexts"
screen.getByText('Contexts'); // Error: found multiple elements

// Correct
const labels = screen.getAllByText('Contexts');
expect(labels.length).toBeGreaterThan(0);
```

**4. Testing content inside `<pre>` tags**

Multi-line text in `<pre>` elements can't be matched with `getByText`. Use DOM queries:

```typescript
// Wrong
screen.getByText('apiVersion: kubeadp.io/v1alpha1\nkind: Job'); // Fails

// Correct
const pre = container.querySelector('pre');
expect(pre!.textContent).toContain('apiVersion: kubeadp.io/v1alpha1');
```

**5. Fake timers for time-dependent behavior**

```typescript
beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date('2026-02-13T12:00:00Z'));
});

afterEach(() => {
  vi.useRealTimers();
});
```

## Troubleshooting

### Tests fail locally but pass in CI (or vice versa)

Tests are deterministic and environment-independent. If you see differences:
- Check Node.js version (CI uses Node 22)
- Run `cd ui && npm install` to ensure dependencies are up to date
- Check that `vitest.setup.ts` has not been modified

### "Cannot find module" errors

Ensure the path alias is configured in `vitest.config.ts`:

```typescript
resolve: {
  alias: { '@': path.resolve(__dirname, 'src') },
},
```

### MSW warns about unhandled requests

This means a component is calling an API endpoint that has no handler in `src/mocks/handlers.ts`. Add a handler for the missing endpoint.

### Tests timing out

Increase the timeout for specific tests:

```typescript
it('handles slow operation', async () => {
  // test code
}, 10000); // 10 second timeout
```

Or check if `waitFor` is waiting for something that never appears (wrong mock data, typo in expected text).
