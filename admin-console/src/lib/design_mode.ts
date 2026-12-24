// admin-console/src/lib/design_mode.ts — F21+ #93:
// Format picked preview DOM element into a concise agent prompt snippet.

export interface PickedElement {
  selector: string;
  tag: string;
  html: string;
}

export function formatPickedElementPrompt(el: PickedElement): string {
  const snippet = el.html.length > 500 ? el.html.slice(0, 497) + '…' : el.html;
  return `Target element: \`${el.selector}\` (<${el.tag}>)\n\`\`\`html\n${snippet}\n\`\`\``;
}
