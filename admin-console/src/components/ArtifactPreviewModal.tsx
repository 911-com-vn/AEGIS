import { useEffect, useState } from 'react';
import { api, apiFetch } from '~/api/client';
import { Button } from '~/components/ui/button';

export interface PreviewTicketResponse {
  ticket: string;
  preview_url: string;
  expires_at: string;
}

export function issuePreviewTicket(artId: string, ttlSeconds = 120) {
  return apiFetch<PreviewTicketResponse>(
    api(`/previews/${encodeURIComponent(artId)}/ticket`),
    {
      method: 'POST',
      body: JSON.stringify({ ttl_seconds: ttlSeconds }),
    },
  );
}

/**
 * F20.1: Sandboxed artifact preview viewer using short-lived HttpOnly ticket auth.
 * Deliberately omits `allow-same-origin` so untrusted preview code cannot read Admin Console storage.
 */
export function ArtifactPreviewModal({
  open,
  artifactId,
  title,
  onClose,
}: {
  open: boolean;
  artifactId: string | null;
  title?: string;
  onClose: () => void;
}) {
  const [url, setUrl] = useState<string | null>(null);
  const [expiresAt, setExpiresAt] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  async function refresh(id: string) {
    setLoading(true);
    setError(null);
    try {
      const res = await issuePreviewTicket(id);
      setUrl(res.preview_url);
      setExpiresAt(res.expires_at);
    } catch (e) {
      setUrl(null);
      const msg = e instanceof Error ? e.message : String(e);
      if (msg.includes('artifact_not_found') || msg.includes('404')) {
        setError('This artifact does not have a live sandbox preview target configured; use Preview / Download instead.');
      } else {
        setError(msg);
      }
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!open || !artifactId) {
      setUrl(null);
      setExpiresAt(null);
      setError(null);
      return;
    }
    void refresh(artifactId);
  }, [open, artifactId]);

  if (!open || !artifactId) return null;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={`Artifact preview ${artifactId}`}
      className="fixed inset-0 z-50 bg-black/50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="w-full max-w-5xl h-[80vh] rounded-xl border border-border bg-background flex flex-col overflow-hidden shadow-xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-4 py-2.5 border-b border-border flex items-center justify-between gap-2 flex-wrap">
          <div className="text-sm font-semibold truncate">
            Preview: {title || artifactId}{' '}
            {expiresAt ? (
              <span className="text-xs font-normal text-muted-foreground">
                (expires {new Date(expiresAt).toLocaleTimeString()})
              </span>
            ) : null}
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="outline" disabled={loading} onClick={() => void refresh(artifactId)}>
              Refresh ticket
            </Button>
            {url ? (
              <Button
                size="sm"
                variant="outline"
                disabled={loading}
                onClick={async () => {
                  try {
                    // Mint a dedicated single-use ticket so opening a new tab
                    // does not collide with the JTI already redeemed by the iframe.
                    const fresh = await issuePreviewTicket(artifactId);
                    window.open(fresh.preview_url, '_blank', 'noopener,noreferrer');
                  } catch (e) {
                    setError(e instanceof Error ? e.message : String(e));
                  }
                }}
              >
                Open in new tab
              </Button>
            ) : null}
            <Button size="sm" variant="ghost" onClick={onClose}>
              Close
            </Button>
          </div>
        </div>
        <div className="flex-1 bg-muted/20 relative">
          {loading ? (
            <p className="p-4 text-sm text-muted-foreground">Minting short-lived preview ticket…</p>
          ) : error ? (
            <p role="alert" className="p-4 text-sm text-destructive">{error}</p>
          ) : url ? (
            <iframe
              title={title || artifactId}
              src={url}
              sandbox="allow-scripts allow-forms"
              referrerPolicy="no-referrer"
              className="w-full h-full border-0 bg-white"
            />
          ) : null}
        </div>
      </div>
    </div>
  );
}
