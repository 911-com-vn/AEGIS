import { Component, type ErrorInfo, type ReactNode } from 'react';

/**
 * F17-Δ11 #149: Route/pane-scoped ErrorBoundary so one widget crash never
 * blanks the entire Admin Console.
 */
export class ErrorBoundary extends Component<
  { fallbackTitle?: string; children: ReactNode },
  { hasError: boolean; message: string }
> {
  state = { hasError: false, message: '' };

  static getDerivedStateFromError(error: Error) {
    return { hasError: true, message: error?.message || 'Unexpected render error' };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('[ErrorBoundary]', error, info.componentStack);
  }

  render() {
    if (this.state.hasError) {
      return (
        <div
          data-slot="error-boundary"
          className="rounded-xl border border-destructive/40 bg-destructive/5 p-4 text-sm space-y-2"
        >
          <div className="font-semibold text-destructive">{this.props.fallbackTitle || 'Section failed to render'}</div>
          <p className="text-xs text-muted-foreground font-mono">{this.state.message}</p>
          <button
            type="button"
            className="rounded-md border border-border px-3 py-1 text-xs hover:bg-muted"
            onClick={() => this.setState({ hasError: false, message: '' })}
          >
            Retry
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}
