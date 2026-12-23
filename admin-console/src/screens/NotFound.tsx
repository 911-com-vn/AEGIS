import { Link, useLocation } from 'react-router-dom';
import { Button } from '~/components/ui/button';

export default function NotFound() {
  const location = useLocation();
  return (
    <div className="py-12 text-center space-y-4">
      <h1 className="text-2xl font-semibold">Page not found</h1>
      <p className="text-sm text-muted-foreground">
        No screen matches <code>{location.pathname}</code>.
      </p>
      <Button asChild variant="outline">
        <Link to="/admin/approvals">Back to Approvals</Link>
      </Button>
    </div>
  );
}
