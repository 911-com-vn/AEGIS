import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { api, apiFetch } from '~/api/client';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

interface MemoryReviewResponse {
  should_trigger: boolean;
  reason: string;
  facts?: Array<Record<string, unknown>>;
  kept_count?: number;
  archived?: Array<Record<string, unknown>>;
}

export function MemoryReviewPanel() {
  const [turns, setTurns] = useState('12');
  const [idleSec, setIdleSec] = useState('300');
  const [maxActive, setMaxActive] = useState('50');
  const [markdown, setMarkdown] = useState('- Prefer Go table-driven tests\n- Avoid editing shipped SQL migrations');
  const [result, setResult] = useState<MemoryReviewResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  const reviewMut = useMutation({
    mutationFn: () =>
      apiFetch<MemoryReviewResponse>(api('/knowledge/memory/review'), {
        method: 'POST',
        body: JSON.stringify({
          turns_since_review: Number(turns) || 0,
          idle_seconds: Number(idleSec) || 0,
          markdown,
          records: [],
          max_active: Number(maxActive) || 50,
        }),
      }),
    onSuccess: (res) => {
      setError(null);
      setResult(res);
    },
    onError: (e: unknown) => {
      setResult(null);
      setError(e instanceof Error ? e.message : String(e));
    },
  });

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div>
        <h3 className="text-[15px] font-semibold">Knowledge &amp; Memory Review (F10)</h3>
        <p className="text-xs text-muted-foreground">
          Evaluate memory review triggers and parse fact lines (/api/v1/knowledge/memory/review).
        </p>
      </div>
      <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
        <Input
          aria-label="Turns since review"
          type="number"
          min="0"
          value={turns}
          onChange={(e) => setTurns(e.target.value)}
          placeholder="Turns"
          className="h-8 text-xs"
        />
        <Input
          aria-label="Idle seconds"
          type="number"
          min="0"
          value={idleSec}
          onChange={(e) => setIdleSec(e.target.value)}
          placeholder="Idle seconds"
          className="h-8 text-xs"
        />
        <Input
          aria-label="Max active memories"
          type="number"
          min="1"
          value={maxActive}
          onChange={(e) => setMaxActive(e.target.value)}
          placeholder="Max active"
          className="h-8 text-xs"
        />
      </div>
      <textarea
        aria-label="Memory markdown"
        rows={3}
        value={markdown}
        onChange={(e) => setMarkdown(e.target.value)}
        className="w-full rounded-md border border-border bg-background p-2 text-xs font-mono"
      />
      <div className="flex justify-end">
        <Button size="sm" variant="outline" disabled={reviewMut.isPending} onClick={() => reviewMut.mutate()}>
          {reviewMut.isPending ? 'Evaluating…' : 'Evaluate memory review'}
        </Button>
      </div>
      {error ? (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      ) : null}
      {result ? (
        <div className="rounded-md border border-border bg-muted/20 p-3 text-xs space-y-1.5">
          <div className="flex items-center gap-2 flex-wrap">
            <Badge variant={result.should_trigger ? 'warning' : 'success'}>
              trigger: {result.should_trigger ? 'yes' : 'no'}
            </Badge>
            <span className="text-muted-foreground">{result.reason || '—'}</span>
          </div>
          <div>
            Parsed facts: <strong>{result.facts?.length ?? 0}</strong> · Kept:{' '}
            <strong>{result.kept_count ?? 0}</strong> · Archived:{' '}
            <strong>{result.archived?.length ?? 0}</strong>
          </div>
        </div>
      ) : null}
    </section>
  );
}
