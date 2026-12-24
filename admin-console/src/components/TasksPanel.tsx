/**
 * F17-Δ22 #473: Compact live progress checklist panel for RunDetail.
 */
export interface TaskStep {
  title: string;
  status: 'pending' | 'in_progress' | 'done' | 'failed';
}

export function TasksPanel({ steps }: { steps: TaskStep[] }) {
  if (steps.length === 0) return null;
  return (
    <section
      data-slot="tasks-panel"
      className="rounded-md border border-border bg-card p-3 space-y-1.5"
    >
      <div className="text-xs font-semibold text-muted-foreground">
        Tasks ({steps.filter((s) => s.status === 'done').length}/{steps.length})
      </div>
      <ul className="space-y-1 text-xs">
        {steps.map((s, i) => (
          <li key={`${s.title}-${i}`} className="flex items-center gap-2">
            <span className="font-mono text-muted-foreground">
              {s.status === 'done' ? '[x]' : s.status === 'in_progress' ? '[>]' : s.status === 'failed' ? '[!]' : '[ ]'}
            </span>
            <span className={s.status === 'done' ? 'line-through text-muted-foreground' : ''}>
              {s.title}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
