import { Link } from 'react-router-dom';
import { ApiError } from '~/api/client';
import { ErrorReference } from '~/components/ErrorReference';

interface QueryErrorBannerProps {
  resource: string;
  error: unknown;
}

export function QueryErrorBanner({ resource, error }: QueryErrorBannerProps) {
  const isUnauth = error instanceof ApiError && error.isUnauthorized;
  const message = error instanceof Error ? error.message : String(error);
  const code = error instanceof ApiError ? `http-${error.status}-${resource}` : `query-error-${resource}`;
  return (
    <div
      role="alert"
      className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive space-y-2"
    >
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <p>
          Failed to load {resource}: {message}
        </p>
        <ErrorReference category="API" code={code} />
      </div>
      {isUnauth ? (
        <p>
          Your session is missing or expired.{' '}
          <Link to="/admin/login" className="underline font-medium">
            Sign in again
          </Link>
        </p>
      ) : null}
    </div>
  );
}
