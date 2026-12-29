import type { ReactNode } from 'react';

const INLINE = /(`[^`\n]+`)|\*\*([^*\n]+)\*\*|\*([^*\s][^*\n]*)\*|\[([^\]\n]+)\]\(([^)\s]+)\)/g;

function inline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of text.matchAll(INLINE)) {
    out.push(text.slice(last, m.index));
    last = m.index + m[0].length;
    const [all, code, bold, italic, label, url] = m;
    const key = m.index;
    if (code) out.push(<code key={key} className="rounded bg-muted px-1 font-mono text-xs">{code.slice(1, -1)}</code>);
    else if (bold) out.push(<strong key={key}>{bold}</strong>);
    else if (italic) out.push(<em key={key}>{italic}</em>);
    else if (label && /^https?:\/\//i.test(url ?? ''))
      out.push(<a key={key} href={url} target="_blank" rel="noopener noreferrer" className="text-primary underline">{label}</a>);
    else out.push(all);
  }
  out.push(text.slice(last));
  return out;
}

const HEADING = ['text-lg font-semibold', 'text-base font-semibold', 'text-sm font-semibold'];

/**
 * Shows the common part of Markdown as React elements. HTML in the text is
 * shown as text, and only http(s) links can be followed. There is no way to
 * inject markup, so there is nothing to sanitize.
 */
export function Markdown({ text }: { text: string }) {
  const lines = text.split(/\r?\n/);
  const out: ReactNode[] = [];
  const isBlock = (l: string) => /^(#{1,6}\s|```|>|\s*([-*+]|\d+[.)])\s|(-{3,}|\*{3,})\s*$)/.test(l);
  for (let i = 0; i < lines.length; ) {
    const line = lines[i]!;
    const key = i;
    const take = (test: (l: string) => boolean) => {
      const start = i;
      while (i < lines.length && test(lines[i]!)) i++;
      return lines.slice(start, i);
    };
    const heading = /^(#{1,6})\s+(.*)$/.exec(line);
    if (!line.trim()) {
      i++;
    } else if (line.startsWith('```')) {
      i++;
      const code = take((l) => !l.startsWith('```'));
      i++;
      out.push(<pre key={key} className="overflow-x-auto rounded bg-muted p-3 font-mono text-xs">{code.join('\n')}</pre>);
    } else if (heading) {
      i++;
      const level = heading[1]!.length;
      out.push(<div key={key} role="heading" aria-level={level} className={HEADING[Math.min(level, 3) - 1]}>{inline(heading[2]!)}</div>);
    } else if (/^(-{3,}|\*{3,})\s*$/.test(line)) {
      i++;
      out.push(<hr key={key} className="border-border" />);
    } else if (line.startsWith('>')) {
      const quote = take((l) => l.startsWith('>')).map((l) => l.replace(/^>\s?/, ''));
      out.push(<blockquote key={key} className="border-l-2 border-border pl-3 text-muted-foreground">{inline(quote.join(' '))}</blockquote>);
    } else if (/^\s*([-*+]|\d+[.)])\s/.test(line)) {
      const items = take((l) => /^\s*([-*+]|\d+[.)])\s/.test(l) || /^\s+\S/.test(l));
      const List = /^\s*\d/.test(line) ? 'ol' : 'ul';
      out.push(
        <List key={key} className={`${List === 'ol' ? 'list-decimal' : 'list-disc'} space-y-1 pl-5`}>
          {items.map((l, n) => {
            const depth = /^\s*/.exec(l)![0].length;
            const marked = /^\s*(?:[-*+]|\d+[.)])\s+(.*)$/.exec(l);
            return (
              <li key={n} style={{ marginLeft: `${Math.min(depth, 12) / 2}rem` }} className={marked ? undefined : 'list-none'}>
                {inline(marked ? marked[1]! : l.trim())}
              </li>
            );
          })}
        </List>,
      );
    } else {
      i++;
      const more = take((l) => l.trim() !== '' && !isBlock(l));
      out.push(<p key={key} className="whitespace-pre-line">{inline([line, ...more].join('\n'))}</p>);
    }
  }
  return <div className="space-y-3 break-words text-sm text-foreground">{out}</div>;
}
