const SUFFIX = (dossier) => `\n\n<aegis-context>${dossier}</aegis-context>`;

function copyMessages(messages) {
  if (!Array.isArray(messages)) return [];
  return messages.map((m) => {
    if (!m || typeof m !== 'object') return m;
    const out = { ...m };
    if (Array.isArray(m.content)) {
      out.content = m.content.map((p) => (p && typeof p === 'object' ? { ...p } : p));
    }
    return out;
  });
}

function appendToUserContent(content, dossier) {
  const suffix = SUFFIX(dossier);
  if (typeof content === 'string') return { content: content + suffix, ok: true };
  if (!Array.isArray(content)) return { content, ok: false };
  const parts = content.map((p) => (p && typeof p === 'object' ? { ...p } : p));
  for (let i = parts.length - 1; i >= 0; i--) {
    if (parts[i] && parts[i].type === 'text' && typeof parts[i].text === 'string') {
      parts[i].text = parts[i].text + suffix;
      return { content: parts, ok: true };
    }
  }
  parts.push({ type: 'text', text: suffix.trimStart() });
  return { content: parts, ok: true };
}

export function appendContext(messages, dossier) {
  const copy = copyMessages(messages);
  let lastUser = -1;
  for (let i = copy.length - 1; i >= 0; i--) {
    if (copy[i] && copy[i].role === 'user') {
      lastUser = i;
      break;
    }
  }
  if (lastUser < 0) return { messages: copy, injected: false };
  const { content, ok } = appendToUserContent(copy[lastUser].content, dossier);
  if (!ok) return { messages: copy, injected: false };
  copy[lastUser] = { ...copy[lastUser], content };
  return { messages: copy, injected: true };
}
