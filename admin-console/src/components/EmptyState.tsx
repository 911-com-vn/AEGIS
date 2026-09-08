interface EmptyStateProps {
  message: string;
  hint?: string;
}

export function EmptyState({ message, hint }: EmptyStateProps) {
  return (
    <div className="grid place-items-center py-16 text-center">
      <p className="text-muted-foreground">{message}</p>
      {hint ? <p className="mt-2 text-sm text-muted-foreground/70">{hint}</p> : null}
    </div>
  );
}
