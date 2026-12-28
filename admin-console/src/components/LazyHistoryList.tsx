import { useState, type ReactNode } from 'react';
import { Button } from '~/components/ui/button';

/**
 * Paperclip Wave 9 #16: Cold-open lazy history list.
 * Renders only the latest `initialCount` (default 20) entries immediately so
 * long-running transcripts open instantaneously without blocking first paint.
 */
export function LazyHistoryList<T>({
  items,
  initialCount = 20,
  step = 20,
  renderItem,
  keyExtractor,
}: {
  items: T[];
  initialCount?: number;
  step?: number;
  renderItem: (item: T) => ReactNode;
  keyExtractor: (item: T) => string;
}) {
  const [visibleCount, setVisibleCount] = useState(initialCount);
  const hiddenCount = Math.max(0, items.length - visibleCount);
  const shown = hiddenCount > 0 ? items.slice(items.length - visibleCount) : items;

  return (
    <div className="space-y-2" data-testid="lazy-history-list">
      {hiddenCount > 0 ? (
        <div className="flex justify-center">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setVisibleCount((n) => n + step)}
          >
            Tải thêm lịch sử cũ hơn ({hiddenCount} mục)
          </Button>
        </div>
      ) : null}
      {shown.map((it) => (
        <div key={keyExtractor(it)}>{renderItem(it)}</div>
      ))}
    </div>
  );
}
