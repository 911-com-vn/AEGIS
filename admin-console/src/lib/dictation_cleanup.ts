// admin-console/src/lib/dictation_cleanup.ts — F21+ #97:
// Clean raw speech-to-text transcripts before inserting into run prompts.

export function cleanupDictationText(raw: string): string {
  return raw
    .replace(/\b(um+|uh+)\b[,\s]*/gi, '')
    .replace(/\s+/g, ' ')
    .trim();
}
