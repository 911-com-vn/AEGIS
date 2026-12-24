// admin-console/src/lib/diff_annotations.ts — F17-Δ8 #92:
// Format inline diff line review comments into a focused steer/follow-up prompt.

export interface DiffAnnotation {
  file: string;
  line: number;
  comment: string;
}

export function formatDiffAnnotationsPrompt(items: DiffAnnotation[]): string {
  const clean = items.filter((i) => i.file.trim() && i.comment.trim());
  if (clean.length === 0) return '';
  return [
    'Please address these diff review notes:',
    ...clean.map((i) => `- ${i.file}:${i.line} — ${i.comment.trim()}`),
  ].join('\n');
}
