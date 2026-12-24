import { useCallback, useState } from 'react';

/**
 * F17-Δ16 #231: Polite aria-live status announcer for screen readers
 * (adapted from Orca `use-status-announcement.tsx`).
 */
export function useStatusAnnouncement() {
  const [message, setMessage] = useState('');

  const announce = useCallback((next: string) => {
    setMessage('');
    window.setTimeout(() => setMessage(next), 10);
  }, []);

  const liveRegion = (
    <div role="status" aria-live="polite" aria-atomic="true" className="sr-only">
      {message}
    </div>
  );

  return { announce, liveRegion, message };
}
