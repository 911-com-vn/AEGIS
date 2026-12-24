import type { ReactNode } from 'react';
import { cn } from '~/lib/cn';

/**
 * F17-Δ11 #121, #123, #124, #126: OpenBot UiBlockCard anatomy.
 * - 20px icon column + 8px gap + content column
 * - vertical-stack action layout when >2 buttons (never wraps to 2 rows)
 * - 1-line compact closed state without disabled buttons
 */
export function UiBlockCard({
  icon,
  title,
  stepLabel,
  detail,
  children,
  className,
}: {
  icon?: ReactNode;
  title: string;
  stepLabel?: string;
  detail?: string;
  children?: ReactNode;
  className?: string;
}) {
  return (
    <div
      data-slot="ui-block-card"
      className={cn('max-w-[440px] rounded-[20px] bg-muted px-4 py-3 text-sm', className)}
    >
      <div className="grid grid-cols-[20px_1fr] gap-x-2 items-start">
        <div className="w-5 h-5 flex items-center justify-center text-muted-foreground">{icon}</div>
        <div className="min-w-0 space-y-1">
          <div className="flex items-baseline gap-2">
            <span className="font-semibold">{title}</span>
            {stepLabel ? <span className="text-xs text-muted-foreground">{stepLabel}</span> : null}
          </div>
          {detail ? <p className="text-xs text-muted-foreground">{detail}</p> : null}
          {children}
        </div>
      </div>
    </div>
  );
}

export function UiBlockActions({ stack, children }: { stack?: boolean; children: ReactNode }) {
  return (
    <div
      data-slot="ui-block-actions"
      className={cn('pt-2 flex gap-2', stack ? 'flex-col items-stretch' : 'flex-row justify-end')}
    >
      {children}
    </div>
  );
}

export function UiBlockClosedRow({
  icon,
  title,
  answer,
  onExpand,
}: {
  icon?: ReactNode;
  title: string;
  answer: string;
  onExpand?: () => void;
}) {
  return (
    <button
      type="button"
      data-slot="ui-block-closed"
      onClick={onExpand}
      className="inline-flex items-center gap-2 rounded-full bg-muted px-3 py-1 text-xs text-muted-foreground hover:bg-accent"
    >
      {icon}
      <span>{title}</span>
      <span className="text-foreground font-medium">{answer}</span>
    </button>
  );
}
