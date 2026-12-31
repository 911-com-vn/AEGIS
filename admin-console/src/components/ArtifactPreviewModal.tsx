import { useEffect, useState } from 'react';
import { api, apiFetch } from '~/api/client';
import {
  createArtifactComment,
  listArtifactComments,
  setArtifactCommentResolved,
  type ArtifactComment,
} from '~/api/collab';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { useFocusTrap } from '~/hooks/useFocusTrap';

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
  workspaceId = 'ws_default',
  workItemId,
  onClose,
}: {
  open: boolean;
  artifactId: string | null;
  title?: string;
  workspaceId?: string;
  workItemId?: string;
  onClose: () => void;
}) {
  const [url, setUrl] = useState<string | null>(null);
  const [expiresAt, setExpiresAt] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [showComments, setShowComments] = useState(false);
  const [comments, setComments] = useState<ArtifactComment[]>([]);
  const [quote, setQuote] = useState('');
  const [commentBody, setCommentBody] = useState('');
  const [savingComment, setSavingComment] = useState(false);

  async function loadComments(id: string) {
    try {
      const res = await listArtifactComments(id);
      setComments(res.comments ?? []);
    } catch {
      setComments([]);
    }
  }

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
      setComments([]);
      return;
    }
    void refresh(artifactId);
    void loadComments(artifactId);
  }, [open, artifactId]);

  const trapRef = useFocusTrap<HTMLDivElement>(open && Boolean(artifactId), onClose);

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
        ref={trapRef}
        tabIndex={-1}
        className="w-full max-w-5xl h-[80vh] rounded-xl border border-border bg-card text-card-foreground flex flex-col overflow-hidden shadow-xl focus:outline-none"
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
            <Button
              size="sm"
              variant={showComments ? 'default' : 'outline'}
              onClick={() => setShowComments((v) => !v)}
            >
              Comments ({comments.filter((c) => !c.resolved).length})
            </Button>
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
        <div className="flex-1 flex min-h-0">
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
          {showComments ? (
            <div className="w-80 border-l border-border bg-background p-3 flex flex-col gap-3 overflow-y-auto" data-testid="artifact-comments-pane">
              <div className="text-xs font-semibold">Passage Annotations</div>
              <form
                className="space-y-2"
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (!quote.trim() || !commentBody.trim()) return;
                  setSavingComment(true);
                  try {
                    const res = await createArtifactComment(artifactId, {
                      workspace_id: workspaceId,
                      work_item_id: workItemId,
                      anchor_quote: quote.trim(),
                      body: commentBody.trim(),
                    });
                    setComments((prev) => [...prev, res.comment]);
                    setQuote('');
                    setCommentBody('');
                  } finally {
                    setSavingComment(false);
                  }
                }}
              >
                <Input
                  className="h-8 text-xs"
                  placeholder="Trích đoạn cần góp ý…"
                  value={quote}
                  onChange={(e) => setQuote(e.target.value)}
                />
                <textarea
                  rows={2}
                  className="w-full rounded-md border border-input bg-background px-3 py-2 text-xs"
                  placeholder="Nội dung nhận xét (sẽ tự chèn vào vòng review tiếp theo)…"
                  value={commentBody}
                  onChange={(e) => setCommentBody(e.target.value)}
                />
                <Button type="submit" size="sm" disabled={savingComment || !quote.trim() || !commentBody.trim()}>
                  Thêm nhận xét
                </Button>
              </form>
              <div className="space-y-2">
                {comments.length === 0 ? (
                  <p className="text-xs text-muted-foreground">Chưa có nhận xét nào.</p>
                ) : (
                  comments.map((cm) => (
                    <div key={cm.id} className="rounded border border-border p-2 space-y-1 text-xs">
                      <div className="font-mono text-xs bg-muted/50 px-1.5 py-0.5 rounded truncate">
                        “{cm.anchor_quote}”
                      </div>
                      <div>{cm.body}</div>
                      <div className="flex items-center justify-between pt-1">
                        <Badge variant={cm.resolved ? 'outline' : 'secondary'}>
                          {cm.resolved ? 'Resolved' : 'Open'}
                        </Badge>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="h-6 text-xs"
                          onClick={async () => {
                            const res = await setArtifactCommentResolved(artifactId, cm.id, !cm.resolved);
                            setComments((prev) => prev.map((x) => (x.id === cm.id ? res.comment : x)));
                          }}
                        >
                          {cm.resolved ? 'Reopen' : 'Resolve'}
                        </Button>
                      </div>
                    </div>
                  ))
                )}
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}
