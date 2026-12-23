import { Link } from 'react-router-dom';
import { ApiError } from '~/api/client';

interface QueryErrorBannerProps {
  resource: string;
  error: unknown;
}

export function QueryErrorBanner({ resource, error }: QueryErrorBannerProps) {
  const isUnauth = error instanceof ApiError && error.isUnauthorized;
  const message = error instanceof Error ? error.message : String(error);
  return (
    <div
      role="alert"
      className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive space-y-2"
    >
      <p>
        Failed to load {resource}: {message}
      </p>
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
