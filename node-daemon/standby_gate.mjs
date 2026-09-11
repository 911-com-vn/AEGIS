/** F9.1 daemon second gate: parse per-node standby messages. */

export function standbySubject(nodeId) {
  return `aegis.v1.cluster.node.${nodeId}.standby`;
}

export function parseStandbyPayload(bytes) {
  try {
    const text = typeof bytes === 'string' ? bytes : Buffer.from(bytes).toString();
    const obj = JSON.parse(text);
    if (typeof obj?.active !== 'boolean') {
      return null;
    }
    return { active: obj.active };
  } catch {
    return null;
  }
}

export function shouldSpawn(active) {
  return active !== false;
}
