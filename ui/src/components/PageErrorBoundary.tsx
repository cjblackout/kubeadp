import React from 'react';
import { ErrorState } from './ErrorState';

interface Props {
  children: React.ReactNode;
}

interface State {
  error: Error | null;
}

// Keeps a page that fails to render from taking the whole console down: the
// navigation stays usable and the page shows the error with a retry. Mount it
// with the path as its key, so that it starts afresh on every page.
export class PageErrorBoundary extends React.Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: unknown): State {
    return { error: error instanceof Error ? error : new Error(String(error)) };
  }

  render() {
    if (this.state.error) {
      return (
        <div role="alert">
          <ErrorState
            error={this.state.error}
            title="Page Not Displayed"
            onRetry={() => this.setState({ error: null })}
          />
        </div>
      );
    }
    return this.props.children;
  }
}

export default PageErrorBoundary;
